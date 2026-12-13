// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"errors"
	"fmt"
	"sync"
	"time"
)
import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/cookie"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/options"
	"github.com/go-netcore/session/internal"
)

type absoluteSessionFactory interface {
	CreateWithAbsolute(string, time.Duration, time.Duration, time.Duration, func() bool, bool) session.ISession
}

type absoluteExpiredSession interface {
	AbsoluteExpired() bool
}

type discardableSession interface {
	Discard() error
}

type loadErrorReporter interface {
	LoadError() error
}

type inlineCommitter interface {
	CommitNow(*threading.CancellationToken) error
}

type middleware struct {
	_logger  logging.ILogger
	_factory ISessionFactory
	_options Options
}

func (t *middleware) Ctor() {}

func (t *middleware) Ctor_(logger logging.ILogger, factory ISessionFactory) {
	if factory == nil {
		panic("session factory cannot be nil")
	}
	if logger == nil {
		defaultLogger := core.New[*logging.Logger]()
		logger = defaultLogger
	}
	t._logger = logger
	t._factory = factory
}

func (t *middleware) Ctor__(logger logging.ILogger, factory ISessionFactory, configured options.IOptions[*Options]) {
	t.Ctor_(logger, factory)
	var resolved *Options
	if configured != nil {
		resolved = configured.Value()
	}
	if resolved == nil {
		resolved = core.New[*Options]()
	}
	if absolute := resolved.AbsoluteTimeout().Get(); absolute > 0 {
		if _, ok := factory.(absoluteSessionFactory); !ok {
			panic("session factory does not support absolute timeout")
		}
	}
	t._options = *resolved
}

func (t *middleware) InvokeAsync(context http.IHttpContext, next http.RequestHandler) threading.Task {
	if context == nil {
		panic("http context cannot be nil")
	}
	if next == nil {
		panic("next request handler cannot be nil")
	}
	if t._logger == nil || t._factory == nil {
		panic("session middleware is not initialized")
	}

	key := ""
	cookieValue := ""
	isNew := false
	if raw, ok, err := requestCookie(context.Request().Headers(), t._options.Cookies().Get().Name().Get()); err != nil {
		t.log(logging.WARNING, "invalid session cookie; a new session will be created: %s", err.Error())
	} else if ok {
		decoded, err := decodeSessionCookie(raw)
		if err != nil {
			t.log(logging.WARNING, "invalid session cookie; a new session will be created: %s", err.Error())
		} else {
			key = decoded
		}
	}
	var existing session.ISession
	if key != "" {
		existing = t.createSession(key, func() bool { return true }, false)
		renew := !existing.IsAvailable()
		if checker, ok := existing.(absoluteExpiredSession); ok {
			renew = renew || checker.AbsoluteExpired()
		}
		if reporter, ok := existing.(loadErrorReporter); ok {
			if err := reporter.LoadError(); err != nil {
				t.log(logging.ERROR, "loading the session failed; the existing cookie will be preserved: %s", err.Error())
				renew = false
			}
		}
		if renew {
			if discarder, ok := existing.(discardableSession); ok {
				if err := discarder.Discard(); err != nil {
					t.log(logging.ERROR, "discarding the expired session failed: %s", err.Error())
				}
			}
			t.log(logging.WARNING, "session is no longer valid; rotating the session key")
			key = ""
			existing = nil
		}
	}
	tryEstablish := func() bool { return true }
	establish := &establisher{}
	if key == "" {
		key = mustSessionKey()
		cookieValue = key
		tryEstablish = establish.Try
		isNew = true
	} else {
		setNoStoreHeaders(context.Response())
	}
	establish.Ctor_(context, cookieValue, t._options)

	created := existing
	if created == nil {
		created = t.createSession(key, tryEstablish, isNew)
	}
	if configurer, ok := created.(interface {
		SetRotationHandler(func(string) bool, func())
	}); ok {
		configurer.SetRotationHandler(establish.TakeRotation, establish.Revoke)
	}
	feature := internal.NewSessionFeature(created)
	establish.setCommit(func() error { return t.commitSession(created) }, isNew)
	featureType := core.TypeOf[session.ISessionFeature]()
	previous := context.Features().Get(featureType)
	context.Features().Set(featureType, feature)

	var cancellationToken *threading.CancellationToken
	if aborted := context.RequestAborted().Get(); aborted != nil {
		cancellationToken = aborted
	}
	started := false
	handler := threading.RunTask(func(states ...any) {
		started = true
		if requestTask := next(context); requestTask != nil {
			requestTask.Wait()
			if err := threading.TaskErrorOf(requestTask); err != nil {
				t.log(logging.ERROR, "request pipeline failed before session commit: %s", err.Error())
			} else if requestTask.IsCanceled() {
				t.log(logging.WARNING, "request pipeline task was canceled before session commit")
			}
		}
	}, cancellationToken)
	return handler.Finally(func(states ...any) {
		t.finish(context, feature, featureType, previous, establish, started)
	})
}

func (t *middleware) createSession(key string, establish func() bool, isNew bool) session.ISession {
	idle := t._options.IdleTimeout().Get()
	ioTimeout := t._options.IOTimeout().Get()
	absolute := t._options.AbsoluteTimeout().Get()
	if factory, ok := t._factory.(absoluteSessionFactory); ok {
		return factory.CreateWithAbsolute(key, idle, ioTimeout, absolute, establish, isNew)
	}
	if absolute > 0 {
		panic("session factory does not support absolute timeout")
	}
	return t._factory.Create(key, idle, ioTimeout, establish, isNew)
}

func requestCookie(headers header.IHeader, name string) (string, bool, error) {
	if headers == nil {
		return "", false, nil
	}
	_, cookies := cookie.Parse(headers.Values(header.Cookie))
	matches := make([]string, 0, 1)
	for _, item := range cookies {
		if item.Name().Get() == name {
			matches = append(matches, item.Value().Get())
		}
	}
	if len(matches) == 0 {
		return "", false, nil
	}
	if len(matches) > 1 {
		return "", true, fmt.Errorf("request contains %d cookies named %q", len(matches), name)
	}
	return matches[0], true, nil
}

func (t *middleware) finish(context http.IHttpContext, feature *internal.SessionFeature, featureType core.Type, previous any, establish *establisher, started bool) {
	defer context.Features().Set(featureType, previous)
	if !started {
		if establish != nil {
			establish.Revoke()
		}
		return
	}
	if establish != nil {
		if attempted, err := establish.startCommitResult(); attempted {
			if err != nil {
				t.log(logging.ERROR, "committing the session before the response started failed: %s", err.Error())
			}
			return
		}
	}
	sessionValue := feature.Session().Get()
	if sessionValue == nil {
		return
	}
	if err := t.commitSession(sessionValue); err != nil {
		if establish != nil {
			establish.Revoke()
		}
		t.log(logging.ERROR, "committing the session failed: %s", err.Error())
	}
}

func (t *middleware) commitSession(sessionValue session.ISession) error {
	if committer, ok := sessionValue.(inlineCommitter); ok {
		return committer.CommitNow(nil)
	}
	commit := sessionValue.CommitAsync(nil)
	err := runBounded(t._options.IOTimeout().Get(), func() error {
		commit.Wait()
		if commit.IsCanceled() {
			return errors.New("session commit was canceled")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if reporter, ok := sessionValue.(interface{ LastError() error }); ok {
		return reporter.LastError()
	}
	return nil
}

func (t *middleware) log(level logging.LogLevel, format string, args ...any) {
	if t._logger == nil {
		return
	}
	t._logger.LogCore(core.TypeOf[middleware](), level, format, args...)
}

func setNoStoreHeaders(response http.IHttpResponse) {
	if response == nil {
		return
	}
	response.Headers().Set(header.CacheControl, "no-cache,no-store")
	response.Headers().Set(header.Pragma, "no-cache")
	response.Headers().Set(header.Expires, "-1")
}

type establisher struct {
	_mu                   sync.Mutex
	_context              http.IHttpContext
	_cookie               string
	_options              Options
	_commit               func() error
	_isNew                bool
	_ses                  bool
	_sealed               bool
	_startCommitAttempted bool
	_startCommitErr       error
}

func (t *establisher) Ctor() {}

func (t *establisher) Ctor_(context http.IHttpContext, cookie string, options Options) {
	if context == nil {
		panic("http context cannot be nil")
	}
	t._context = context
	t._cookie = cookie
	t._options = options
	context.Response().OnStarting(t.callback, t)
}

func (t *establisher) setCommit(commit func() error, isNew bool) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._commit = commit
	t._isNew = isNew
}

func (t *establisher) startCommitResult() (bool, error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._startCommitAttempted, t._startCommitErr
}

func (t *establisher) callback(state any) threading.Task {
	establish, ok := state.(*establisher)
	if !ok || establish == nil {
		panic("invalid session establishment callback state")
	}
	establish._mu.Lock()
	shouldSet := establish._ses
	commit := establish._commit
	isNew := establish._isNew
	establish._sealed = true
	if shouldSet && establish._isNew && establish._commit != nil {
		establish._startCommitAttempted = true
	}
	establish._mu.Unlock()

	if shouldSet && isNew && commit != nil {
		err := runCommit(commit)
		establish._mu.Lock()
		if err != nil {
			establish._startCommitErr = err
			establish._ses = false
		}
		shouldSet = establish._ses
		establish._mu.Unlock()
	}
	if shouldSet {
		t.set()
	}
	return threading.CompletedTask()
}

func runCommit(commit func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session commit panicked: %v", recovered)
		}
	}()
	return commit()
}

func (t *establisher) set() {
	options := t._options.Cookies().Get()
	t._context.Response().Cookies().AppendWithOptions(options.Name().Get(), t._cookie, options.Build())
	setNoStoreHeaders(t._context.Response())
}

func (t *establisher) Try() bool {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._sealed && !t._ses && !t._context.Response().HasStarted() {
		t._ses = true
	}
	return t._ses
}

// Revoke 撤销尚未发送的新会话 Cookie。提交失败时调用，避免浏览器收到
// 一个没有对应服务端载荷的会话 key。
func (t *establisher) Revoke() {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._sealed {
		t._ses = false
	}
}

// TakeRotation 为会话轮换登记新的 Cookie 值。响应已经开始时不能轮换，
// 否则浏览器会继续持有已经失效的旧 key。
func (t *establisher) TakeRotation(value string) bool {
	if value == "" {
		return false
	}
	t._mu.Lock()
	defer t._mu.Unlock()
	if t._sealed || t._context.Response().HasStarted() {
		return false
	}
	t._cookie = value
	t._ses = true
	return true
}
