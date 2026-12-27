package internal

import (
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/cookie"
	"github.com/go-netcore/abs/http/features"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/methods"
	absession "github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/IO"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
	nethttp "github.com/go-netcore/http"
	typelogging "github.com/go-netcore/logging"
)

func TestMiddlewareCommitsOnlyAfterAsyncHandlerCompletes(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	started := make(chan struct{})
	release := make(chan struct{})
	next := func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			close(started)
			<-release
			ctx.Session().Get().SetString("name", "value")
		}, nil)
	}

	task := SessionMiddleware.InvokeAsync(context, next)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	if context.Session().Get() == nil {
		t.Fatal("session feature was removed before the handler completed")
	}
	close(release)
	waitTask(t, task)
	if context.Features().Get(core.TypeOf[absession.ISessionFeature]()) != nil {
		t.Fatal("session feature was not restored after the request completed")
	}

	waitTask(t, context.Response().StartAsync(nil))
	key := sessionKeyFromResponse(t, context)
	loaded := newTestSession(cache, key, time.Minute, time.Second, false)
	if value := loaded.GetString("name"); value != "value" {
		t.Fatalf("persisted value = %q, want value", value)
	}
}

func TestMiddlewareDefersNewSessionCookieUntilStartCommitSucceeds(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("new session cookie was issued before the response started: %v", values)
	}

	waitTask(t, context.Response().StartAsync(nil))
	cookieHeader := responseCookieHeader(t, context, absession.CookieName)
	if strings.Contains(cookieHeader, "Max-Age=") || strings.Contains(cookieHeader, "Expires=") {
		t.Fatalf("default session cookie carries browser expiry: %q", cookieHeader)
	}
	key := sessionKeyFromResponse(t, context)
	if cache.Get(key) == nil {
		t.Fatal("session cookie was issued without a committed payload")
	}
}

func TestMiddlewareUnmodifiedNewSessionDoesNotIssueCookieOrPersist(t *testing.T) {
	cache := &setCountingCache{ICache: core.New[*caching.MemoryCache](16)}
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	waitTask(t, SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("unmodified new session issued a cookie: %v", values)
	}
	if cache.sets != 0 {
		t.Fatalf("unmodified new session persisted %d cache writes", cache.sets)
	}
}

func TestMiddlewareDoesNotIssueCookieWhenNewSessionExpires(t *testing.T) {
	for _, startBeforeFinish := range []bool{false, true} {
		name := "start after handler"
		if startBeforeFinish {
			name = "start before handler finishes"
		}
		t.Run(name, func(t *testing.T) {
			cache := &setCountingCache{ICache: core.New[*caching.MemoryCache](16)}
			middleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
				options.AbsoluteTimeout().Set(time.Nanosecond)
			})
			context, _ := newSessionTestContext(t, "")

			waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
				return threading.RunTask(func(states ...any) {
					ctx.Session().Get().SetString("name", "value")
					time.Sleep(time.Millisecond)
					if startBeforeFinish {
						ctx.Response().StartAsync(nil).Wait()
					}
				}, nil)
			}))
			if !startBeforeFinish {
				waitTask(t, context.Response().StartAsync(nil))
			}

			if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
				t.Fatalf("absolute-expired new session issued a cookie: %v", values)
			}
			if cache.sets != 0 {
				t.Fatalf("absolute-expired new session persisted %d payloads", cache.sets)
			}
		})
	}
}

func TestMiddlewareReplacingSessionWithNilSuppressesEstablishment(t *testing.T) {
	t.Run("new session", func(t *testing.T) {
		cache := &setCountingCache{ICache: core.New[*caching.MemoryCache](16)}
		middleware := newMiddlewareForTest(t, cache)
		context, _ := newSessionTestContext(t, "")

		waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
			ctx.Session().Get().SetString("name", "value")
			ctx.Session().Set(nil)
			return threading.CompletedTask()
		}))
		waitTask(t, context.Response().StartAsync(nil))

		if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
			t.Fatalf("cleared new session issued a cookie: %v", values)
		}
		if cache.sets != 0 {
			t.Fatalf("cleared new session persisted %d payloads", cache.sets)
		}
	})

	t.Run("existing session", func(t *testing.T) {
		cache := core.New[*caching.MemoryCache](16)
		key := testSessionKey(t)
		seeded := newTestSession(cache, key, time.Minute, time.Second, true)
		seeded.SetString("name", "original")
		waitTask(t, seeded.CommitAsync(nil))
		middleware := newMiddlewareForTest(t, cache)
		context, _ := newSessionTestContext(t, key)

		waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
			ctx.Session().Get().SetString("name", "changed")
			ctx.Session().Set(nil)
			return threading.CompletedTask()
		}))
		waitTask(t, context.Response().StartAsync(nil))

		if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
			t.Fatalf("cleared existing session issued a cookie: %v", values)
		}
		loaded := newTestSession(cache, key, time.Minute, time.Second, false)
		if got := loaded.GetString("name"); got != "original" {
			t.Fatalf("cleared existing session persisted %q, want original", got)
		}
	})
}

func TestMiddlewareCommitsReplacementSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	var replacement *recordingSession

	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		replacement = &recordingSession{ISession: ctx.Session().Get()}
		ctx.Session().Set(replacement)
		replacement.SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	if replacement.commits() == 0 {
		t.Fatal("replacement session was not committed")
	}
	key := sessionKeyFromResponse(t, context)
	decoded, err := DecodeSession(cache.Get(key))
	if err != nil {
		t.Fatalf("replacement payload is invalid: %v", err)
	}
	if got, ok := decoded.Store.TryGetString("name"); !ok || got != "value" {
		t.Fatalf("replacement value = %q, %v; want value", got, ok)
	}
}

func TestMiddlewareReplacementSessionSupportsRotation(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	seeded := newTestSession(cache, oldKey, time.Minute, time.Second, true)
	seeded.SetString("user", "alice")
	waitTask(t, seeded.CommitAsync(nil))
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)

	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		replacement := newTestSession(cache, oldKey, time.Minute, time.Second, false)
		ctx.Session().Set(replacement)
		if err := __session_rotate(ctx); err != nil {
			t.Fatalf("replacement session rotation failed: %v", err)
		}
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	newKey := sessionKeyFromResponse(t, context)
	if newKey == oldKey {
		t.Fatal("replacement session reused the old key")
	}
	if cache.Get(oldKey) != nil {
		t.Fatal("replacement rotation left the old cache entry")
	}
	loaded := newTestSession(cache, newKey, time.Minute, time.Second, false)
	if got := loaded.GetString("user"); got != "alice" {
		t.Fatalf("replacement rotation lost session data: %q", got)
	}
}

func TestMiddlewareIgnoresStaleSessionRotationHandler(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	seeded := newTestSession(cache, oldKey, time.Minute, time.Second, true)
	seeded.SetString("user", "alice")
	waitTask(t, seeded.CommitAsync(nil))
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)
	var staleErr error

	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		stale := ctx.Session().Get()
		ctx.Session().Set(nil)
		rotator, ok := stale.(interface {
			Rotate(*threading.CancellationToken) (string, error)
		})
		if !ok {
			t.Fatal("default session does not expose rotation")
		}
		_, staleErr = rotator.Rotate(nil)
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	if staleErr == nil {
		t.Fatal("stale session rotation succeeded after replacement")
	}
	if cache.Get(oldKey) == nil {
		t.Fatal("stale session rotation removed the current server-side session")
	}
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("stale session rotation issued a cookie: %v", values)
	}
}

func TestMiddlewareCookieHonorsSecurePolicy(t *testing.T) {
	tests := []struct {
		name       string
		policy     cookie.SecurePolicy
		isHttps    bool
		wantSecure bool
	}{
		{name: "always on http", policy: cookie.Always, isHttps: false, wantSecure: true},
		{name: "same as request http", policy: cookie.SameAsRequest, isHttps: false, wantSecure: false},
		{name: "same as request https", policy: cookie.SameAsRequest, isHttps: true, wantSecure: true},
		{name: "none policy on https", policy: cookie.NonePolicy, isHttps: true, wantSecure: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := core.New[*caching.MemoryCache](16)
			SessionMiddleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
				options.Cookies().Get().SecurePolicy().Set(tt.policy)
			})
			context, _ := newSessionTestContext(t, "")
			context.Request().IsHttps().Set(tt.isHttps)
			waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
				ctx.Session().Get().SetString("name", "value")
				return threading.CompletedTask()
			}))
			waitTask(t, context.Response().StartAsync(nil))

			headerValue := responseCookieHeader(t, context, absession.CookieName)
			actualSecure := strings.Contains(headerValue, "; Secure")
			if actualSecure != tt.wantSecure {
				t.Fatalf("Set-Cookie = %q, Secure = %v, want %v", headerValue, actualSecure, tt.wantSecure)
			}
			if !strings.Contains(headerValue, "; SameSite=Lax") {
				t.Fatalf("Set-Cookie = %q, want SameSite=Lax", headerValue)
			}
		})
	}
}

func TestMiddlewareCommitsExistingSessionChangesAfterResponseStarted(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("name", "existing")
	waitTask(t, seeded.CommitAsync(nil))

	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, key)
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		waitTask(t, ctx.Response().StartAsync(nil))
		ctx.Session().Get().SetString("late", "value")
		return threading.CompletedTask()
	}))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("existing session changes reissued the cookie: %v", values)
	}

	decoded, err := DecodeSession(cache.Get(key))
	if err != nil {
		t.Fatalf("persisted session payload is invalid: %v", err)
	}
	if value, ok := decoded.Store.TryGetString("name"); !ok || value != "existing" {
		t.Fatalf("existing value = %q, %v", value, ok)
	}
	if value, ok := decoded.Store.TryGetString("late"); !ok || value != "value" {
		t.Fatalf("late value = %q, %v", value, ok)
	}
}

func TestMiddlewareCommitsNewSessionChangesAfterResponseStarted(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		sessionValue := ctx.Session().Get()
		sessionValue.SetString("before", "value")
		waitTask(t, ctx.Response().StartAsync(nil))
		sessionValue.SetString("after", "value")
		return threading.CompletedTask()
	}))

	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 1 {
		t.Fatalf("new session issued %d cookies, want 1: %v", len(values), values)
	}
	key := sessionKeyFromResponse(t, context)
	decoded, err := DecodeSession(cache.Get(key))
	if err != nil {
		t.Fatalf("persisted session payload is invalid: %v", err)
	}
	if value, ok := decoded.Store.TryGetString("before"); !ok || value != "value" {
		t.Fatalf("before value = %q, %v", value, ok)
	}
	if value, ok := decoded.Store.TryGetString("after"); !ok || value != "value" {
		t.Fatalf("after value = %q, %v", value, ok)
	}
}

func TestMiddlewareRestoresPreviousFeature(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	previous := NewSessionFeature(nil)
	featureType := core.TypeOf[absession.ISessionFeature]()
	context.Features().Set(featureType, previous)

	task := SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		return threading.CompletedTask()
	})
	waitTask(t, task)
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}
}

func TestMiddlewareCompletesSynchronouslyWhenNextReturnsNil(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	called := false
	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		called = true
		ctx.Session().Get().SetString("name", "value")
		return nil
	})
	if !called {
		t.Fatal("SessionMiddleware did not invoke the next handler synchronously")
	}
	if state := threading.TaskStateOf(task); state != threading.TaskSucceeded {
		t.Fatalf("task state = %s, want succeeded", state)
	}
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}

	waitTask(t, context.Response().StartAsync(nil))
	key := sessionKeyFromResponse(t, context)
	if cache.Get(key) == nil {
		t.Fatal("session cookie was issued without persisting the payload")
	}
}

func TestMiddlewareLogsTerminalRequestTaskWithoutPropagating(t *testing.T) {
	tests := []struct {
		name     string
		newTask  func() threading.Task
		wantText string
	}{
		{
			name:     "faulted",
			newTask:  func() threading.Task { return threading.FromError(fmt.Errorf("pipeline failed")) },
			wantText: "request pipeline failed before session commit: pipeline failed",
		},
		{
			name: "canceled",
			newTask: func() threading.Task {
				source := threading.NewCancellationTokenSource()
				source.Cancel()
				return threading.RunTask(func(...any) {}, source.Token())
			},
			wantText: "request pipeline task was canceled before session commit",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cache := core.New[*caching.MemoryCache](16)
			logger, writer := newTestSessionLogger(t)
			SessionMiddleware := newMiddlewareWithLogger(t, cache, nil, logger)
			context, _ := newSessionTestContext(t, "")
			featureType := core.TypeOf[absession.ISessionFeature]()
			previous := NewSessionFeature(nil)
			context.Features().Set(featureType, previous)

			task := SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
				return test.newTask()
			})
			if state := threading.TaskStateOf(task); state != threading.TaskSucceeded {
				t.Fatalf("task state = %s, want succeeded", state)
			}
			if context.Features().Get(featureType) != previous {
				t.Fatal("SessionMiddleware did not restore the previous session feature")
			}
			if !recordingLoggerContains(logger, writer, test.wantText) {
				t.Fatalf("expected log %q was not recorded", test.wantText)
			}
		})
	}
}

func TestMiddlewareRestoresFeatureWhenNextPanics(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	var task threading.Task
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("next handler panic escaped InvokeAsync: %v", recovered)
			}
		}()
		task = SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
			panic("next handler panic")
		})
	}()
	if state := threading.TaskStateOf(task); state != threading.TaskFaulted {
		t.Fatalf("task state = %s, want faulted", state)
	}
	if err := threading.TaskErrorOf(task); err == nil || !strings.Contains(err.Error(), "next handler panic") {
		t.Fatalf("task error = %v, want next handler panic", err)
	}
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}
}

func TestMiddlewareSkipsNextWhenRequestAlreadyCanceled(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	source := threading.NewCancellationTokenSource()
	source.Cancel()
	installRequestAborted(context, source.Token())
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	called := false
	task := SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		called = true
		return threading.CompletedTask()
	})
	if called {
		t.Fatal("SessionMiddleware invoked the next handler for an already canceled request")
	}
	if state := threading.TaskStateOf(task); state != threading.TaskCanceled {
		t.Fatalf("task state = %s, want canceled", state)
	}
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("already canceled request issued a session cookie: %v", values)
	}
}

func TestMiddlewareReturnsCanceledWhenRequestCanceledDuringAsyncNext(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	source := threading.NewCancellationTokenSource()
	installRequestAborted(context, source.Token())
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	started := make(chan struct{})
	release := make(chan struct{})
	task := SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			close(started)
			<-release
		}, nil)
	})
	<-started
	source.Cancel()
	close(release)
	task.Wait()

	if state := threading.TaskStateOf(task); state != threading.TaskCanceled {
		t.Fatalf("task state = %s, want canceled", state)
	}
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}
}

func TestMiddlewareLogsAsynchronousRequestFailureAndRestoresFeature(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	logger, writer := newTestSessionLogger(t)
	SessionMiddleware := newMiddlewareWithLogger(t, cache, nil, logger)
	context, _ := newSessionTestContext(t, "")
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	started := make(chan struct{})
	release := make(chan struct{})
	task := SessionMiddleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		return threading.RunTaskWithError(func(states ...any) error {
			close(started)
			<-release
			return fmt.Errorf("asynchronous pipeline failure")
		}, nil)
	})
	<-started
	close(release)
	waitTask(t, task)

	if state := threading.TaskStateOf(task); state != threading.TaskSucceeded {
		t.Fatalf("task state = %s, want succeeded", state)
	}
	if context.Features().Get(featureType) != previous {
		t.Fatal("SessionMiddleware did not restore the previous session feature")
	}
	if !recordingLoggerContains(logger, writer, "request pipeline failed before session commit") {
		t.Fatal("asynchronous request failure was not logged")
	}
}

func TestMiddlewareCommitCompletesWhileWorkerBusy(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	occupied := threading.RunTask(func(states ...any) {
		close(started)
		<-release
	}, nil)
	<-started
	defer func() {
		close(release)
		occupied.Wait()
	}()

	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	})
	waitTask(t, task)
	waitTask(t, context.Response().StartAsync(nil))

	key := sessionKeyFromResponse(t, context)
	if cache.Get(key) == nil {
		t.Fatal("session cookie was issued without persisting the payload")
	}
}

func TestMiddlewareRejectsDuplicateSessionCookies(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	first := testSessionKey(t)
	second := testSessionKey(t)
	context, _ := newSessionTestContext(t, "")
	context.Request().Headers().Add(header.Cookie, absession.CookieName+"="+first)
	context.Request().Headers().Add(header.Cookie, absession.CookieName+"="+second)

	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	issued := sessionKeyFromResponse(t, context)
	if issued == first || issued == second {
		t.Fatal("duplicate session cookies were accepted")
	}
	if cache.Get(issued) == nil {
		t.Fatal("replacement session was not persisted")
	}
}

func TestMiddlewareUsesConfiguredCookieName(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("name", "existing")
	waitTask(t, seeded.CommitAsync(nil))

	SessionMiddleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
		options.Cookies().Get().Name().Set("custom-session")
	})
	context, _ := newSessionTestContext(t, "")
	context.Request().Headers().Set(header.Cookie, "custom-session="+key)
	observed := ""
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		observed = ctx.Session().Get().GetString("name")
		return threading.CompletedTask()
	}))
	if observed != "existing" {
		t.Fatalf("observed value = %q, want existing", observed)
	}
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("existing session unexpectedly reissued the cookie: %v", values)
	}

	createdContext, _ := newSessionTestContext(t, "")
	waitTask(t, SessionMiddleware.InvokeAsync(createdContext, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, createdContext.Response().StartAsync(nil))
	issued := responseCookieValue(t, createdContext, "custom-session")
	issuedKey, err := decodeSessionCookie(issued)
	if err != nil {
		t.Fatalf("issued cookie is invalid: %v", err)
	}
	if cache.Get(issuedKey) == nil {
		t.Fatal("issued custom session cookie has no persisted payload")
	}
}

func TestMiddlewareRejectsMalformedCookieAndCreatesNewSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "not-base64")
	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			ctx.Session().Get().SetString("name", "value")
		}, nil)
	})
	waitTask(t, task)
	waitTask(t, context.Response().StartAsync(nil))

	cookieValue := responseCookieValue(t, context, absession.CookieName)
	if cookieValue == "not-base64" {
		t.Fatal("malformed cookie was reused")
	}
	key, err := decodeSessionCookie(cookieValue)
	if err != nil {
		t.Fatalf("new session cookie is invalid: %v", err)
	}
	if cache.Get(key) == nil {
		t.Fatal("new session was not persisted")
	}
}

func TestMiddlewareLoadsExistingSessionAndDisablesCaching(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("name", "existing")
	waitTask(t, seeded.CommitAsync(nil))
	cookieValue := key

	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, cookieValue)
	var observed string
	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			observed = ctx.Session().Get().GetString("name")
		}, nil)
	})
	waitTask(t, task)
	if observed != "existing" {
		t.Fatalf("observed value = %q, want existing", observed)
	}
	if value := context.Response().Headers().Get(header.CacheControl); value != "no-cache,no-store" {
		t.Fatalf("Cache-Control = %q", value)
	}
	if value := context.Response().Headers().Get(header.Pragma); value != "no-cache" {
		t.Fatalf("Pragma = %q", value)
	}
}

func TestMiddlewareKeepsValidSessionWithoutRotatingCookie(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("name", "existing")
	waitTask(t, seeded.CommitAsync(nil))

	SessionMiddleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
		options.AbsoluteTimeout().Set(time.Hour)
	})
	context, _ := newSessionTestContext(t, key)
	var observed string
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			observed = ctx.Session().Get().GetString("name")
		}, nil)
	}))
	waitTask(t, context.Response().StartAsync(nil))
	if observed != "existing" {
		t.Fatalf("observed value = %q, want existing", observed)
	}
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("valid session unexpectedly rotated the cookie: %v", values)
	}
}

func TestMiddlewareRotatesAbsoluteExpiredSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	store := NewDefaultSessionStore()
	store.SetString("secret", "old-value")
	payload, err := EncodeSession(newSessionID(), time.Now().Add(-2*time.Hour), store)
	if err != nil {
		t.Fatal(err)
	}
	cache.Set(oldKey, payload, caching.Options{})

	SessionMiddleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
		options.AbsoluteTimeout().Set(time.Hour)
	})
	context, _ := newSessionTestContext(t, oldKey)
	var observed string
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			sessionValue := ctx.Session().Get()
			observed = sessionValue.GetString("secret")
			sessionValue.SetString("new", "value")
		}, nil)
	}))
	waitTask(t, context.Response().StartAsync(nil))

	newKey := sessionKeyFromResponse(t, context)
	if newKey == oldKey {
		t.Fatal("absolute-expired session reused the old key")
	}
	if observed != "" {
		t.Fatalf("handler observed absolute-expired value %q", observed)
	}
	if cache.Get(oldKey) != nil {
		t.Fatal("absolute-expired cache entry was not removed")
	}
	decoded, err := DecodeSession(cache.Get(newKey))
	if err != nil {
		t.Fatalf("new session payload is invalid: %v", err)
	}
	if decoded.Store.Contains("secret") {
		t.Fatal("new session contains data from the absolute-expired session")
	}
	if value, ok := decoded.Store.TryGetString("new"); !ok || value != "value" {
		t.Fatalf("new session value = %q, %v", value, ok)
	}
}

func TestMiddlewareRotatesCorruptCachedSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	cache.Set(oldKey, []byte("not-a-session"), caching.Options{})
	logger, writer := newTestSessionLogger(t)
	SessionMiddleware := newMiddlewareWithLogger(t, cache, nil, logger)
	context, _ := newSessionTestContext(t, oldKey)
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	newKey := sessionKeyFromResponse(t, context)
	if newKey == oldKey {
		t.Fatal("corrupt cached session reused the old key")
	}
	if cache.Get(oldKey) != nil {
		t.Fatal("corrupt cache entry was not removed")
	}
	decoded, err := DecodeSession(cache.Get(newKey))
	if err != nil {
		t.Fatalf("new session payload is invalid: %v", err)
	}
	if value, ok := decoded.Store.TryGetString("name"); !ok || value != "value" {
		t.Fatalf("new session value = %q, %v", value, ok)
	}
	if !recordingLoggerContains(logger, writer, "session payload is invalid") {
		t.Fatalf("corrupt payload was not logged: %v", writer.snapshot())
	}
}

func TestMiddlewareRotatesMissingCachedSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			ctx.Session().Get().SetString("name", "value")
		}, nil)
	}))
	waitTask(t, context.Response().StartAsync(nil))

	if newKey := sessionKeyFromResponse(t, context); newKey == oldKey {
		t.Fatal("missing cached session reused the old key")
	}
}

func TestSessionRotateChangesKeyAndPreservesValues(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	seeded := newTestSession(cache, oldKey, time.Minute, time.Second, true)
	seeded.SetString("user", "alice")
	waitTask(t, seeded.CommitAsync(nil))

	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)
	afterID := ""
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		sessionValue := ctx.Session().Get()
		if value := sessionValue.GetString("user"); value != "alice" {
			t.Fatalf("session value before rotation = %q", value)
		}
		beforeID := sessionValue.Id()
		if err := __session_rotate(ctx); err != nil {
			t.Fatalf("session rotation failed: %v", err)
		}
		afterID = sessionValue.Id()
		if afterID == beforeID {
			t.Fatal("session rotation did not update the session identifier")
		}
		sessionValue.SetString("after", "rotation")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))

	newKey := sessionKeyFromResponse(t, context)
	if newKey == oldKey {
		t.Fatal("session rotation kept the old key")
	}
	if cache.Get(oldKey) != nil {
		t.Fatal("session rotation did not remove the old cache entry")
	}
	decoded, err := DecodeSession(cache.Get(newKey))
	if err != nil {
		t.Fatalf("rotated payload is invalid: %v", err)
	}
	if value, ok := decoded.Store.TryGetString("user"); !ok || value != "alice" {
		t.Fatalf("rotated user value = %q, %v", value, ok)
	}
	if value, ok := decoded.Store.TryGetString("after"); !ok || value != "rotation" {
		t.Fatalf("post-rotation value = %q, %v", value, ok)
	}
	if got := hex.EncodeToString(decoded.ID[:]); got != afterID {
		t.Fatalf("rotated payload identifier = %q, want %q", got, afterID)
	}
}

func TestSessionRotateRejectsStartedResponse(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("user", "alice")
	waitTask(t, seeded.CommitAsync(nil))

	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, key)
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		waitTask(t, ctx.Response().StartAsync(nil))
		if err := __session_rotate(ctx); err == nil {
			t.Fatal("session rotation succeeded after the response started")
		}
		return threading.CompletedTask()
	}))
	if cache.Get(key) == nil {
		t.Fatal("rejected rotation removed the existing session")
	}
}

func TestMiddlewareFailedNewSessionRotationRestoresOriginalCookie(t *testing.T) {
	base := core.New[*caching.MemoryCache](16)
	cache := &removeFailingCache{MemoryCache: base, failRemoves: 1}
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	var rotateErr error
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		sessionValue := ctx.Session().Get()
		sessionValue.SetString("name", "value")
		beforeID := sessionValue.Id()
		rotateErr = __session_rotate(ctx)
		if afterID := sessionValue.Id(); afterID != beforeID {
			t.Fatalf("failed rotation changed the session identifier from %q to %q", beforeID, afterID)
		}
		sessionValue.SetString("after", "rotation")
		return threading.CompletedTask()
	}))
	if rotateErr == nil {
		t.Fatal("session rotation succeeded despite the cache removal failure")
	}
	waitTask(t, context.Response().StartAsync(nil))

	key := sessionKeyFromResponse(t, context)
	payload := cache.Get(key)
	if payload == nil {
		t.Fatal("response cookie points to a missing session payload")
	}
	decoded, err := DecodeSession(payload)
	if err != nil {
		t.Fatalf("response session payload is invalid: %v", err)
	}
	if value, ok := decoded.Store.TryGetString("name"); !ok || value != "value" {
		t.Fatalf("persisted name = %q, %v", value, ok)
	}
	if value, ok := decoded.Store.TryGetString("after"); !ok || value != "rotation" {
		t.Fatalf("persisted after = %q, %v", value, ok)
	}
}

func TestMiddlewarePreservesCookieWhenCacheLoadFails(t *testing.T) {
	key := testSessionKey(t)
	logger, writer := newTestSessionLogger(t)
	SessionMiddleware := newMiddlewareWithLogger(t, &failingCache{getPanic: true}, nil, logger)
	context, _ := newSessionTestContext(t, key)
	waitTask(t, SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("cache load failure rotated the session cookie: %v", values)
	}
	if !recordingLoggerContains(logger, writer, "loading the session failed") {
		t.Fatalf("cache load failure was not logged: %v", writer.snapshot())
	}
}

func TestEstablisherRejectsSetAfterResponseStart(t *testing.T) {
	context, _ := newSessionTestContext(t, "")
	options := core.New[*Options]()
	establish := core.New[*Establisher](context, "cookie", *options)
	waitTask(t, context.Response().StartAsync(nil))
	if establish.Try() {
		t.Fatal("establishment remained allowed after the response started")
	}
}

func TestEstablisherRollbackRotationRestoresCookie(t *testing.T) {
	context, _ := newSessionTestContext(t, "")
	options := core.New[*Options]()
	establish := core.New[*Establisher](context, "original", *options)
	if !establish.Try() {
		t.Fatal("initial establishment was rejected")
	}
	if !establish.TakeRotation("rotated") {
		t.Fatal("rotation registration was rejected")
	}
	if !establish.RollbackRotation() {
		t.Fatal("rotation rollback was rejected")
	}
	waitTask(t, context.Response().StartAsync(nil))
	if value := responseCookieValue(t, context, absession.CookieName); value != "original" {
		t.Fatalf("cookie after rollback = %q, want original", value)
	}
}

func TestEstablisherRollbackRotationCannotUndoStartedResponse(t *testing.T) {
	context, _ := newSessionTestContext(t, "")
	options := core.New[*Options]()
	establish := core.New[*Establisher](context, "original", *options)
	if !establish.Try() {
		t.Fatal("initial establishment was rejected")
	}
	if !establish.TakeRotation("rotated") {
		t.Fatal("rotation registration was rejected")
	}
	waitTask(t, context.Response().StartAsync(nil))
	if establish.RollbackRotation() {
		t.Fatal("rotation rollback succeeded after the response started")
	}
	if value := responseCookieValue(t, context, absession.CookieName); value != "rotated" {
		t.Fatalf("cookie = %q, want rotated", value)
	}
}

func TestMiddlewareCommitFailureRestoresFeatureAndLogs(t *testing.T) {
	logger, writer := newTestSessionLogger(t)
	cache := &failingCache{setPanic: true}
	factory := core.New[*SessionFactory](cache)
	options := core.New[*Options]()
	SessionMiddleware := core.New[*SessionMiddleware](logger, factory, staticSessionOptions{value: options})
	context, _ := newSessionTestContext(t, "")
	previous := NewSessionFeature(nil)
	featureType := core.TypeOf[absession.ISessionFeature]()
	context.Features().Set(featureType, previous)

	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			ctx.Session().Get().SetString("name", "value")
		}, nil)
	})
	waitTask(t, task)
	if context.Features().Get(featureType) != previous {
		t.Fatal("session feature was not restored after a commit failure")
	}
	if !recordingLoggerContains(logger, writer, "committing the session failed") {
		t.Fatalf("commit failure was not logged: %v", writer.snapshot())
	}
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("commit failure issued an unpersisted session cookie: %v", values)
	}
}

func TestMiddlewareDoesNotIssueCookieWhenCommitFailsDuringResponseStart(t *testing.T) {
	cache := &failingCache{setPanic: true}
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	task := SessionMiddleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		ctx.Response().StartAsync(nil).Wait()
		return threading.CompletedTask()
	})
	waitTask(t, task)

	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("commit failure issued an unpersisted session cookie: %v", values)
	}
}

func TestMiddlewareFinishWithoutHandlerStartRestoresFeatureAndRevokesCookie(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	SessionMiddleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	establish := core.New[*Establisher](context, testSessionKey(t), SessionMiddleware._options)
	created := newTestSession(cache, testSessionKey(t), time.Minute, time.Second, true)
	feature := NewSessionFeature(created)
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	SessionMiddleware.finish(context, feature, featureType, previous, establish, false, created)
	if context.Features().Get(featureType) != previous {
		t.Fatal("session feature was not restored when the handler never started")
	}
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("handler start failure issued a session cookie: %v", values)
	}
}

func TestMiddlewareConstructorsAndCookieHelperValidation(t *testing.T) {
	cache := core.New[*caching.MemoryCache](1)
	factory := core.New[*SessionFactory](cache)
	logger, _ := newTestSessionLogger(t)
	value := &SessionMiddleware{}
	value.CtorFactoryWithOptions(logger, factory, nil)
	if value._options.IdleTimeout().Get() <= 0 {
		t.Fatal("nil options did not produce default session options")
	}
	if value._cookieName != absession.CookieName {
		t.Fatalf("cookie name = %q, want %q", value._cookieName, absession.CookieName)
	}
	if _, ok, err := requestCookie(nil, absession.CookieName); ok || err != nil {
		t.Fatal("nil headers returned a cookie")
	}
	setNoStoreHeaders(nil)
	value._logger = nil
	value.log(logging.WARNING, "ignored")
}

func TestMiddlewareRejectsInvalidCookieName(t *testing.T) {
	cache := core.New[*caching.MemoryCache](1)
	factory := core.New[*SessionFactory](cache)
	for _, name := range []string{"", "bad name", "bad;name", "bad\nname"} {
		name := name
		t.Run(name, func(t *testing.T) {
			options := core.New[*Options]()
			options.Cookies().Get().Name().Set(name)
			assertPanics(t, func() {
				value := &SessionMiddleware{}
				value.CtorFactoryWithOptions(nil, factory, staticSessionOptions{value: options})
			})
		})
	}
}

func TestDecodeSessionCookieValidation(t *testing.T) {
	key := testSessionKey(t)
	decoded, err := decodeSessionCookie(key)
	if err != nil || decoded != key {
		t.Fatalf("decode = %q, %v", decoded, err)
	}
	invalid := []string{
		"",
		"not-base64",
		key[:sessionKeyLength-1],
		key + "A",
		key + "=",
		strings.Repeat("!", sessionKeyLength),
	}
	for _, value := range invalid {
		if _, err := decodeSessionCookie(value); err == nil {
			t.Fatalf("invalid cookie %q was accepted", value)
		}
	}
}

func testSessionKey(t *testing.T) string {
	t.Helper()
	key, err := NewSessionKey()
	if err != nil {
		t.Fatalf("new session key failed: %v", err)
	}
	return key
}

type removeFailingCache struct {
	*caching.MemoryCache
	_mu         sync.Mutex
	failRemoves int
}

func (t *removeFailingCache) Remove(key string) {
	t._mu.Lock()
	if t.failRemoves > 0 {
		t.failRemoves--
		t._mu.Unlock()
		panic("remove")
	}
	t._mu.Unlock()
	t.MemoryCache.Remove(key)
}

type setCountingCache struct {
	caching.ICache
	sets int
}

func (t *setCountingCache) Set(key string, value []byte, options caching.Options) {
	t.sets++
	t.ICache.Set(key, value, options)
}

type recordingSession struct {
	absession.ISession
	_mu      sync.Mutex
	_commits int
}

func (t *recordingSession) CommitAsync(cancellationToken *threading.CancellationToken) threading.Task {
	t._mu.Lock()
	t._commits++
	t._mu.Unlock()
	return t.ISession.CommitAsync(cancellationToken)
}

func (t *recordingSession) commits() int {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._commits
}

func newMiddlewareForTest(t *testing.T, cache caching.ICache) *SessionMiddleware {
	return newMiddlewareForTestWithOptions(t, cache, nil)
}

func newMiddlewareForTestWithOptions(t *testing.T, cache caching.ICache, configure func(*Options)) *SessionMiddleware {
	t.Helper()
	logger, _ := newTestSessionLogger(t)
	return newMiddlewareWithLogger(t, cache, configure, logger)
}

func newMiddlewareWithLogger(t *testing.T, cache caching.ICache, configure func(*Options), logger *typelogging.Logger[SessionMiddleware]) *SessionMiddleware {
	t.Helper()
	options := core.New[*Options]()
	if configure != nil {
		configure(options)
	}
	factory := core.New[*SessionFactory](cache, staticSessionOptions{value: options})
	return core.New[*SessionMiddleware](logger, factory, staticSessionOptions{value: options})
}

type staticSessionOptions struct {
	value *Options
}

func (t staticSessionOptions) Value() *Options { return t.value }

func sessionKeyFromResponse(t *testing.T, context abshttp.IHttpContext) string {
	t.Helper()
	value := responseCookieValue(t, context, absession.CookieName)
	key, err := decodeSessionCookie(value)
	if err != nil {
		t.Fatalf("response cookie is invalid: %v", err)
	}
	return key
}

func responseCookieValue(t *testing.T, context abshttp.IHttpContext, name string) string {
	t.Helper()
	values := context.Response().Headers().Values(header.SetCookie)
	for _, value := range values {
		pair, _, _ := strings.Cut(value, ";")
		key, val, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && key == name {
			return val
		}
	}
	t.Fatalf("response has no %s cookie: %v", name, values)
	return ""
}

func responseCookieHeader(t *testing.T, context abshttp.IHttpContext, name string) string {
	t.Helper()
	values := context.Response().Headers().Values(header.SetCookie)
	for _, value := range values {
		pair, _, _ := strings.Cut(value, ";")
		key, _, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && key == name {
			return value
		}
	}
	t.Fatalf("response has no %s cookie: %v", name, values)
	return ""
}

type recordingWriter struct {
	_mu      sync.Mutex
	_entries []string
}

func (t *recordingWriter) Write(p []byte) (int, error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._entries = append(t._entries, string(p))
	return len(p), nil
}

func (t *recordingWriter) snapshot() []string {
	t._mu.Lock()
	defer t._mu.Unlock()
	return append([]string(nil), t._entries...)
}

func newSessionLogger() (*typelogging.Logger[SessionMiddleware], *recordingWriter) {
	writer := &recordingWriter{}
	options := core.New[*logging.Options]()
	options.SetColor(false)
	options.SetLevel(logging.DEBUG)
	options.SetWriter(writer)
	logger := core.New[*typelogging.Logger[SessionMiddleware]]()
	logger.CtorOptions(*options)
	return logger, writer
}

func newTestSessionLogger(t *testing.T) (*typelogging.Logger[SessionMiddleware], *recordingWriter) {
	t.Helper()
	logger, writer := newSessionLogger()
	t.Cleanup(func() { _ = logger.CloseWithTimeout(time.Second) })
	return logger, writer
}

func recordingLoggerContains(logger *typelogging.Logger[SessionMiddleware], writer *recordingWriter, wanted string) bool {
	_ = logger.Flush(time.Second)
	for _, entry := range writer.snapshot() {
		if strings.Contains(entry, wanted) {
			return true
		}
	}
	return false
}

type testLifetimeFeature struct {
	token *threading.CancellationToken
}

func (t *testLifetimeFeature) RequestAborted() core.Property[*threading.CancellationToken] {
	return core.PropertyFactory(func() *threading.CancellationToken { return t.token }, func(value *threading.CancellationToken) {
		t.token = value
	})
}

func (*testLifetimeFeature) Abort() {}

func installRequestAborted(context abshttp.IHttpContext, token *threading.CancellationToken) {
	feature := &testLifetimeFeature{token: token}
	context.Features().Set(core.TypeOf[features.IHttpRequestLifetimeFeature](), feature)
}

type testRequestFeature struct {
	headers header.IHeader
	url     *url.URL
	method  methods.HttpMethod
	scheme  string
}

func newTestRequestFeature() *testRequestFeature {
	value, _ := url.Parse("http://example.test/")
	return &testRequestFeature{headers: header.NewDefaultHeader(), url: value, method: methods.Get(), scheme: "http"}
}

func (t *testRequestFeature) Url() core.Property[*url.URL] {
	return core.PropertyFactory(func() *url.URL { return t.url }, func(value *url.URL) { t.url = value })
}
func (t *testRequestFeature) Method() core.Property[methods.HttpMethod] {
	return core.PropertyFactory(func() methods.HttpMethod { return t.method }, func(value methods.HttpMethod) { t.method = value })
}
func (t *testRequestFeature) Scheme() core.Property[string] {
	return core.PropertyFactory(func() string { return t.scheme }, func(value string) { t.scheme = value })
}
func (t *testRequestFeature) Host() core.Property[string] {
	return core.PropertyFactory(func() string { return "example.test" }, func(string) {})
}
func (t *testRequestFeature) PathBase() core.Property[string] {
	return core.PropertyFactory(func() string { return "" }, func(string) {})
}
func (t *testRequestFeature) Path() core.Property[string] {
	return core.PropertyFactory(func() string { return "/" }, func(string) {})
}
func (t *testRequestFeature) Query() core.Property[map[string][]string] {
	return core.PropertyFactory(func() map[string][]string { return map[string][]string{} }, func(map[string][]string) {})
}
func (t *testRequestFeature) QueryString() string { return "" }
func (t *testRequestFeature) Protocol() core.Property[string] {
	return core.PropertyFactory(func() string { return "HTTP/1.1" }, func(string) {})
}
func (t *testRequestFeature) ProtoMajor() core.Property[int] {
	return core.PropertyFactory(func() int { return 1 }, func(int) {})
}
func (t *testRequestFeature) ProtoMinor() core.Property[int] {
	return core.PropertyFactory(func() int { return 1 }, func(int) {})
}
func (t *testRequestFeature) Headers() core.Property[header.IHeader] {
	return core.PropertyFactory(func() header.IHeader { return t.headers }, func(value header.IHeader) { t.headers = value })
}
func (t *testRequestFeature) Stream() core.Property[IO.Stream] {
	return core.PropertyFactory(func() IO.Stream { return nil }, func(IO.Stream) {})
}
func (t *testRequestFeature) Body() core.Property[IO.Stream] {
	return core.PropertyFactory(func() IO.Stream { return nil }, func(IO.Stream) {})
}
func (t *testRequestFeature) Timestamp() core.Property[time.Time] {
	return core.PropertyFactory(func() time.Time { return time.Now() }, func(time.Time) {})
}
func (t *testRequestFeature) Chunked() core.Property[bool] {
	return core.PropertyFactory(func() bool { return false }, func(bool) {})
}

type testResponseFeature struct {
	status  int
	headers header.IHeader
	request features.IHttpRequestFeature
}

func (t *testResponseFeature) StatusCode() core.Property[int] {
	return core.PropertyFactory(func() int { return t.status }, func(value int) { t.status = value })
}
func (t *testResponseFeature) Headers() header.IHeader { return t.headers }
func (t *testResponseFeature) Body() core.Property[IO.Stream] {
	return core.PropertyFactory(func() IO.Stream { return nil }, func(IO.Stream) {})
}
func (t *testResponseFeature) RequestFeature() features.IHttpRequestFeature { return t.request }

type testResponseBodyFeature struct {
	_mu        sync.Mutex
	_started   bool
	_completed bool
}

func (t *testResponseBodyFeature) WriteBody(value []byte) (int, error) { return len(value), nil }
func (t *testResponseBodyFeature) HasStarted() bool {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._started
}
func (t *testResponseBodyFeature) StartAsync(*threading.CancellationToken) threading.Task {
	t._mu.Lock()
	t._started = true
	t._mu.Unlock()
	return threading.CompletedTask()
}
func (t *testResponseBodyFeature) SendFileAsync(string, int64, int64, *threading.CancellationToken) threading.Task {
	return threading.CompletedTask()
}
func (t *testResponseBodyFeature) CompleteAsync() threading.Task {
	t._mu.Lock()
	t._completed = true
	t._mu.Unlock()
	return threading.CompletedTask()
}
func (t *testResponseBodyFeature) TakeWriter() features.IHttpResponseBodyWriterFeature { return nil }

func newSessionTestContext(t *testing.T, cookieValue string) (*nethttp.DefaultHttpContext, *testResponseBodyFeature) {
	t.Helper()
	collection := core.New[*features.FeatureCollection]()
	request := newTestRequestFeature()
	if cookieValue != "" {
		request.headers.Set(header.Cookie, absession.CookieName+"="+cookieValue)
	}
	response := &testResponseFeature{status: 200, headers: header.NewDefaultHeader(), request: request}
	body := &testResponseBodyFeature{}
	collection.Set(core.TypeOf[features.IHttpRequestFeature](), request)
	collection.Set(core.TypeOf[features.IHttpResponseFeature](), response)
	collection.Set(core.TypeOf[features.IHttpResponseBodyFeature](), body)
	context := core.New[*nethttp.DefaultHttpContext](collection)
	return context, body
}
