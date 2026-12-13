package session

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	abshttp "github.com/go-netcore/abs/http"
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
	"github.com/go-netcore/session/internal"
)

func TestMiddlewareCommitsOnlyAfterAsyncHandlerCompletes(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	middleware := newMiddlewareForTest(t, cache)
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

	task := middleware.InvokeAsync(context, next)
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
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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

func TestMiddlewareCommitsExistingSessionChangesAfterResponseStarted(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("name", "existing")
	waitTask(t, seeded.CommitAsync(nil))

	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, key)
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		waitTask(t, ctx.Response().StartAsync(nil))
		ctx.Session().Get().SetString("late", "value")
		return threading.CompletedTask()
	}))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("existing session changes reissued the cookie: %v", values)
	}

	decoded, err := decodeSession(cache.Get(key))
	if err != nil {
		t.Fatalf("persisted session payload is invalid: %v", err)
	}
	nameKey := core.New[*internal.EncodeKey]("name")
	if value, ok := decoded.Store.TryGetValue(nameKey); !ok || string(value) != "existing" {
		t.Fatalf("existing value = %q, %v", value, ok)
	}
	lateKey := core.New[*internal.EncodeKey]("late")
	if value, ok := decoded.Store.TryGetValue(lateKey); !ok || string(value) != "value" {
		t.Fatalf("late value = %q, %v", value, ok)
	}
}

func TestMiddlewareRestoresPreviousFeature(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	previous := internal.NewSessionFeature(nil)
	featureType := core.TypeOf[absession.ISessionFeature]()
	context.Features().Set(featureType, previous)

	task := middleware.InvokeAsync(context, func(abshttp.IHttpContext) threading.Task {
		return threading.CompletedTask()
	})
	waitTask(t, task)
	if context.Features().Get(featureType) != previous {
		t.Fatal("middleware did not restore the previous session feature")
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
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	task := middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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
	middleware := newMiddlewareForTest(t, cache)
	first := testSessionKey(t)
	second := testSessionKey(t)
	context, _ := newSessionTestContext(t, "")
	context.Request().Headers().Add(header.Cookie, absession.CookieName+"="+first)
	context.Request().Headers().Add(header.Cookie, absession.CookieName+"="+second)

	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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

func TestMiddlewareRejectsMalformedCookieAndCreatesNewSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "not-base64")
	task := middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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

	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, cookieValue)
	var observed string
	task := middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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

	middleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
		options.AbsoluteTimeout().Set(time.Hour)
	})
	context, _ := newSessionTestContext(t, key)
	var observed string
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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
	store := internal.NewDefaultSessionStore()
	secret := core.New[*internal.EncodeKey]("secret")
	store.SetValue(secret, []byte("old-value"))
	payload, err := encodeSession(newSessionID(), time.Now().Add(-2*time.Hour), store)
	if err != nil {
		t.Fatal(err)
	}
	cache.Set(oldKey, payload, caching.Options{})

	middleware := newMiddlewareForTestWithOptions(t, cache, func(options *Options) {
		options.AbsoluteTimeout().Set(time.Hour)
	})
	context, _ := newSessionTestContext(t, oldKey)
	var observed string
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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
	decoded, err := decodeSession(cache.Get(newKey))
	if err != nil {
		t.Fatalf("new session payload is invalid: %v", err)
	}
	if _, ok := decoded.Store.TryGetValue(secret); ok {
		t.Fatal("new session contains data from the absolute-expired session")
	}
	key := core.New[*internal.EncodeKey]("new")
	if value, ok := decoded.Store.TryGetValue(key); !ok || string(value) != "value" {
		t.Fatalf("new session value = %q, %v", value, ok)
	}
}

func TestMiddlewareRotatesMissingCachedSession(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	oldKey := testSessionKey(t)
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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

	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, oldKey)
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		if value := ctx.Session().Get().GetString("user"); value != "alice" {
			t.Fatalf("session value before rotation = %q", value)
		}
		if err := Rotate(ctx); err != nil {
			t.Fatalf("session rotation failed: %v", err)
		}
		ctx.Session().Get().SetString("after", "rotation")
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
	decoded, err := decodeSession(cache.Get(newKey))
	if err != nil {
		t.Fatalf("rotated payload is invalid: %v", err)
	}
	userKey := core.New[*internal.EncodeKey]("user")
	if value, ok := decoded.Store.TryGetValue(userKey); !ok || string(value) != "alice" {
		t.Fatalf("rotated user value = %q, %v", value, ok)
	}
	afterKey := core.New[*internal.EncodeKey]("after")
	if value, ok := decoded.Store.TryGetValue(afterKey); !ok || string(value) != "rotation" {
		t.Fatalf("post-rotation value = %q, %v", value, ok)
	}
}

func TestSessionRotateRejectsStartedResponse(t *testing.T) {
	cache := core.New[*caching.MemoryCache](16)
	key := testSessionKey(t)
	seeded := newTestSession(cache, key, time.Minute, time.Second, true)
	seeded.SetString("user", "alice")
	waitTask(t, seeded.CommitAsync(nil))

	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, key)
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		waitTask(t, ctx.Response().StartAsync(nil))
		if err := Rotate(ctx); err == nil {
			t.Fatal("session rotation succeeded after the response started")
		}
		return threading.CompletedTask()
	}))
	if cache.Get(key) == nil {
		t.Fatal("rejected rotation removed the existing session")
	}
}

func TestMiddlewarePreservesCookieWhenCacheLoadFails(t *testing.T) {
	key := testSessionKey(t)
	middleware := newMiddlewareForTest(t, &failingCache{getPanic: true})
	context, _ := newSessionTestContext(t, key)
	waitTask(t, middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		ctx.Session().Get().SetString("name", "value")
		return threading.CompletedTask()
	}))
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("cache load failure rotated the session cookie: %v", values)
	}
	logger := middleware._logger.(*recordingLogger)
	logger._mu.Lock()
	entries := append([]string(nil), logger._entries...)
	logger._mu.Unlock()
	found := false
	for _, entry := range entries {
		if strings.Contains(entry, "loading the session failed") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("cache load failure was not logged: %v", entries)
	}
}

func TestEstablisherRejectsSetAfterResponseStart(t *testing.T) {
	context, _ := newSessionTestContext(t, "")
	options := core.New[*Options]()
	establish := core.New[*establisher](context, "cookie", *options)
	waitTask(t, context.Response().StartAsync(nil))
	if establish.Try() {
		t.Fatal("establishment remained allowed after the response started")
	}
}

func TestMiddlewareCommitFailureRestoresFeatureAndLogs(t *testing.T) {
	logger := &recordingLogger{}
	factory := core.New[*sessionFactory](&failingCache{setPanic: true})
	options := core.New[*Options]()
	middleware := core.New[*middleware](logger, factory, staticSessionOptions{value: options})
	context, _ := newSessionTestContext(t, "")
	previous := internal.NewSessionFeature(nil)
	featureType := core.TypeOf[absession.ISessionFeature]()
	context.Features().Set(featureType, previous)

	task := middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
		return threading.RunTask(func(states ...any) {
			ctx.Session().Get().SetString("name", "value")
		}, nil)
	})
	waitTask(t, task)
	if context.Features().Get(featureType) != previous {
		t.Fatal("session feature was not restored after a commit failure")
	}
	logger._mu.Lock()
	entries := append([]string(nil), logger._entries...)
	logger._mu.Unlock()
	found := false
	for _, entry := range entries {
		if strings.Contains(entry, "committing the session failed") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("commit failure was not logged: %v", entries)
	}
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("commit failure issued an unpersisted session cookie: %v", values)
	}
}

func TestMiddlewareDoesNotIssueCookieWhenCommitFailsDuringResponseStart(t *testing.T) {
	cache := &failingCache{setPanic: true}
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")

	task := middleware.InvokeAsync(context, func(ctx abshttp.IHttpContext) threading.Task {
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
	middleware := newMiddlewareForTest(t, cache)
	context, _ := newSessionTestContext(t, "")
	establish := core.New[*establisher](context, testSessionKey(t), middleware._options)
	feature := internal.NewSessionFeature(newTestSession(cache, testSessionKey(t), time.Minute, time.Second, true))
	featureType := core.TypeOf[absession.ISessionFeature]()
	previous := internal.NewSessionFeature(nil)
	context.Features().Set(featureType, previous)

	middleware.finish(context, feature, featureType, previous, establish, false)
	if context.Features().Get(featureType) != previous {
		t.Fatal("session feature was not restored when the handler never started")
	}
	waitTask(t, context.Response().StartAsync(nil))
	if values := context.Response().Headers().Values(header.SetCookie); len(values) != 0 {
		t.Fatalf("handler start failure issued a session cookie: %v", values)
	}
}

func TestMiddlewareRequiresAbsoluteSessionFactory(t *testing.T) {
	options := core.New[*Options]()
	value := &middleware{}
	assertPanics(t, func() {
		value.Ctor__(&recordingLogger{}, &factoryWithoutAbsolute{}, staticSessionOptions{value: options})
	})
}

func TestMiddlewareConstructorsAndCookieHelperValidation(t *testing.T) {
	assertPanics(t, func() { (&middleware{}).Ctor_(nil, nil) })
	factory := core.New[*sessionFactory](core.New[*caching.MemoryCache](1))
	value := &middleware{}
	value.Ctor__(&recordingLogger{}, factory, nil)
	if value._options.IdleTimeout().Get() <= 0 {
		t.Fatal("nil options did not produce default session options")
	}
	if _, ok, err := requestCookie(nil, absession.CookieName); ok || err != nil {
		t.Fatal("nil headers returned a cookie")
	}
	setNoStoreHeaders(nil)
	value._logger = nil
	value.log(logging.WARNING, "ignored")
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
	key, err := newSessionKey()
	if err != nil {
		t.Fatalf("new session key failed: %v", err)
	}
	return key
}

func newMiddlewareForTest(t *testing.T, cache caching.ICache) *middleware {
	return newMiddlewareForTestWithOptions(t, cache, nil)
}

func newMiddlewareForTestWithOptions(t *testing.T, cache caching.ICache, configure func(*Options)) *middleware {
	t.Helper()
	factory := core.New[*sessionFactory](cache)
	options := core.New[*Options]()
	if configure != nil {
		configure(options)
	}
	value := core.New[*middleware](&recordingLogger{}, factory, staticSessionOptions{value: options})
	return value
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

type recordingLogger struct {
	_mu      sync.Mutex
	_entries []string
}

type factoryWithoutAbsolute struct{}

func (*factoryWithoutAbsolute) Create(string, time.Duration, time.Duration, func() bool, bool) absession.ISession {
	return nil
}

func (t *recordingLogger) IsEnabled(logging.LogLevel) bool { return true }
func (t *recordingLogger) Log(level logging.LogLevel, format string, args ...any) {
	t.record(level, format, args...)
}
func (t *recordingLogger) Information(format string, args ...any) {
	t.record(logging.INFORMATION, format, args...)
}
func (t *recordingLogger) Warning(format string, args ...any) {
	t.record(logging.WARNING, format, args...)
}
func (t *recordingLogger) Debug(format string, args ...any) { t.record(logging.DEBUG, format, args...) }
func (t *recordingLogger) Error(format string, args ...any) { t.record(logging.ERROR, format, args...) }
func (t *recordingLogger) LogCore(_ core.Type, level logging.LogLevel, format string, args ...any) {
	t.record(level, format, args...)
}
func (t *recordingLogger) record(level logging.LogLevel, format string, args ...any) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._entries = append(t._entries, fmt.Sprintf("%s:%s", level, fmt.Sprintf(format, args...)))
}

type testRequestFeature struct {
	headers header.IHeader
	url     *url.URL
	method  methods.HttpMethod
}

func newTestRequestFeature() *testRequestFeature {
	value, _ := url.Parse("http://example.test/")
	return &testRequestFeature{headers: header.NewDefaultHeader(), url: value, method: methods.Get()}
}

func (t *testRequestFeature) Url() core.Property[*url.URL] {
	return core.PropertyFactory(func() *url.URL { return t.url }, func(value *url.URL) { t.url = value })
}
func (t *testRequestFeature) Method() core.Property[methods.HttpMethod] {
	return core.PropertyFactory(func() methods.HttpMethod { return t.method }, func(value methods.HttpMethod) { t.method = value })
}
func (t *testRequestFeature) Scheme() core.Property[string] {
	return core.PropertyFactory(func() string { return "http" }, func(string) {})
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
