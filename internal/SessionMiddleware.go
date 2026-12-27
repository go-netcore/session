// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"errors"
	"fmt"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/header"
	"github.com/go-netcore/abs/http/lex"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/threading"
	"github.com/go-netcore/logging"
	"github.com/go-netcore/options"
)

// SessionMiddleware 负责请求级会话加载、Cookie 建立、Feature 安装、提交和轮换。
type SessionMiddleware struct {
	_logger     logging.ILogger[SessionMiddleware]
	_factory    *SessionFactory
	_options    Options
	_cookieName string
}

func (t *SessionMiddleware) Ctor() {}

func (t *SessionMiddleware) CtorFactoryWithOptions(logger *logging.Logger[SessionMiddleware], factory *SessionFactory, configured options.IOptions[*Options]) {
	if logger == nil {
		logger = core.New[*logging.Logger[SessionMiddleware]]()
	}
	t._logger = logger
	if factory == nil {
		panic("session factory cannot be nil")
	}
	t._factory = factory
	t._options = *core.New[*Options]()
	if configured != nil {
		if resolved := configured.Value(); resolved != nil {
			t._options = *resolved
		}
	}
	t.setCookieName(t._options.Cookies().Get().Name().Get())
}

// setCookieName 校验并保存会话 Cookie 名称。
func (t *SessionMiddleware) setCookieName(name string) {
	if !lex.IsToken(name) {
		panic("session cookie name must be a valid HTTP token")
	}
	t._cookieName = name
}

// InvokeAsync 从请求 Cookie 解析或建立会话、安装 ISessionFeature，并在处理器
// 完成后恢复原 Feature 和提交会话。已有会话在进入处理器前完成加载验证；新会话
// Cookie 仅在会话被修改且响应启动前的载荷提交成功后写出。
func (t *SessionMiddleware) InvokeAsync(context http.IHttpContext, next http.RequestHandler) threading.Task {
	if context == nil {
		panic("http context cannot be nil")
	}
	if next == nil {
		panic("next request handler cannot be nil")
	}
	if t._logger == nil || t._factory == nil {
		panic("session SessionMiddleware is not initialized")
	}

	key := ""
	cookieValue := ""
	isNew := false
	if raw, ok, err := requestCookie(context.Request().Headers(), t._cookieName); err != nil {
		t.log(logging.WARNING, "invalid session cookie; a new session will be created: %s", err.Error())
	} else if ok {
		decoded, err := decodeSessionCookie(raw)
		if err != nil {
			t.log(logging.WARNING, "invalid session cookie; a new session will be created: %s", err.Error())
		} else {
			key = decoded
		}
	}
	var existing *DefaultSession
	if key != "" {
		existing = t.createSession(key, func() bool { return true }, false)
		renew := !existing.IsAvailable()
		if message := existing.Error(); message != "" {
			preserve := existing.PreserveCookieOnLoadFailure()
			if preserve {
				t.log(logging.ERROR, "loading the session failed; the existing cookie will be preserved: %s", message)
				renew = false
			} else {
				t.log(logging.WARNING, "the session payload is invalid; rotating the session key: %s", message)
			}
		}
		if renew {
			if err := t.removeSession(key); err != nil {
				t.log(logging.WARNING, "removing the invalid session failed: %s", err.Error())
			}
			t.log(logging.WARNING, "session is no longer valid; rotating the session key")
			key = ""
			existing = nil
		}
	}
	tryEstablish := func() bool { return true }
	establish := &Establisher{}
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
	feature := &SessionFeature{}
	feature.setSessionChanged(func(value session.ISession, version uint64) {
		configureSessionRotation(feature, establish, value, version)
	})
	feature.CtorSession(created)
	establish.setCommit(func() error { return t.commitSessionForRequest(feature, created) }, isNew)
	establish.setSessionCheck(func() bool { return t.sessionStateValid(feature, created) })
	featureType := core.TypeOf[session.ISessionFeature]()
	previous := context.Features().Get(featureType)
	context.Features().Set(featureType, feature)

	var cancellationToken *threading.CancellationToken
	if aborted := context.RequestAborted().Get(); aborted != nil {
		cancellationToken = aborted
	}
	if cancellationToken != nil && cancellationToken.IsCancel() {
		if err := t.finishSafely(context, feature, featureType, previous, establish, false, created); err != nil {
			t.log(logging.ERROR, "finishing the session failed: %s", err.Error())
			return threading.FromError(err)
		}
		return canceledTask(cancellationToken)
	}

	requestTask, err := t.invokeNext(context, next)
	if err != nil {
		if finishErr := t.finishSafely(context, feature, featureType, previous, establish, true, created); finishErr != nil {
			t.log(logging.ERROR, "finishing the session failed: %s", finishErr.Error())
		}
		return threading.FromError(err)
	}
	if requestTask == nil {
		return t.completeRequest(context, feature, featureType, previous, establish, cancellationToken, created)
	}
	state := threading.TaskStateOf(requestTask)
	if t.isTerminalTaskState(state) {
		t.reportRequestTask(requestTask, state)
		return t.completeRequest(context, feature, featureType, previous, establish, cancellationToken, created)
	}
	return threading.ContinueWithTask(requestTask, func(error) threading.Task {
		t.reportRequestTask(requestTask, threading.TaskStateOf(requestTask))
		return t.completeRequest(context, feature, featureType, previous, establish, cancellationToken, created)
	})
}

// configureSessionRotation 为当前会话安装带版本校验的轮换处理器。旧会话在
// 被替换后继续调用 Rotate 时，apply 会因版本不匹配而被拒绝。
func configureSessionRotation(feature *SessionFeature, establish *Establisher, value session.ISession, version uint64) {
	if feature == nil || establish == nil || value == nil {
		return
	}
	configurer, ok := value.(interface {
		SetRotationHandler(func(string) bool, func() bool)
	})
	if !ok {
		return
	}
	configurer.SetRotationHandler(func(newKey string) bool {
		if feature.sessionVersion() != version {
			return false
		}
		return establish.TakeRotation(newKey)
	}, func() bool {
		return establish.RollbackRotation()
	})
}

// createSession 使用当前请求选项和建立回调创建会话实例。
func (t *SessionMiddleware) createSession(key string, establish func() bool, isNew bool) *DefaultSession {
	return t._factory.Create(
		key,
		t._options.IdleTimeout().Get(),
		t._options.IOTimeout().Get(),
		establish,
		isNew,
	)
}

// finish 恢复原 SessionFeature，并在正常请求收尾时提交会话；started 为 false
// 时撤销尚未发送的新会话 Cookie。响应启动回调提交失败时不再重试，成功时仍会
// 提交响应开始后产生的修改。
func (t *SessionMiddleware) finish(context http.IHttpContext, feature *SessionFeature, featureType core.Type, previous any, establish *Establisher, started bool, created *DefaultSession) {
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
				if !errors.Is(err, errSessionAbsoluteExpired) && !errors.Is(err, errSessionCleared) {
					t.log(logging.ERROR, "committing the session before the response started failed: %s", err.Error())
				}
				return
			}
		}
	}
	if establish == nil {
		sessionValue := feature.Session().Get()
		if sessionValue == nil {
			return
		}
		if err := t.commitSession(sessionValue); err != nil {
			t.log(logging.ERROR, "committing the session failed: %s", err.Error())
		}
		return
	}
	if err := t.commitSessionForRequest(feature, created); err != nil {
		establish.Revoke()
		if !errors.Is(err, errSessionAbsoluteExpired) && !errors.Is(err, errSessionCleared) {
			t.log(logging.ERROR, "committing the session failed: %s", err.Error())
		}
	}
}

// finishSafely 执行收尾并将收尾过程中的 panic 转换为错误。
func (t *SessionMiddleware) finishSafely(context http.IHttpContext, feature *SessionFeature, featureType core.Type, previous any, establish *Establisher, started bool, created *DefaultSession) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session SessionMiddleware finish panicked: %v", recovered)
		}
	}()
	t.finish(context, feature, featureType, previous, establish, started, created)
	return nil
}

// completeRequest 在处理器任务结束后安全收尾，并按原取消状态返回任务。
func (t *SessionMiddleware) completeRequest(context http.IHttpContext, feature *SessionFeature, featureType core.Type, previous any, establish *Establisher, cancellationToken *threading.CancellationToken, created *DefaultSession) threading.Task {
	canceled := cancellationToken != nil && cancellationToken.IsCancel()
	if err := t.finishSafely(context, feature, featureType, previous, establish, true, created); err != nil {
		t.log(logging.ERROR, "finishing the session failed: %s", err.Error())
		return threading.FromError(err)
	}
	if canceled {
		return canceledTask(cancellationToken)
	}
	return threading.CompletedTask()
}

// sessionStateValid 报告当前会话引用仍可建立并写入 Cookie。
func (t *SessionMiddleware) sessionStateValid(feature *SessionFeature, created *DefaultSession) bool {
	return feature.Session().Get() != nil && !created.AbsoluteExpired()
}

// commitSessionForRequest 提交当前会话引用，并在成功后再次确认会话没有绝对过期。
func (t *SessionMiddleware) commitSessionForRequest(feature *SessionFeature, created *DefaultSession) error {
	current := feature.Session().Get()
	if current == nil {
		return errSessionCleared
	}
	if err := t.commitSession(current); err != nil {
		return err
	}
	if created.AbsoluteExpired() {
		return errSessionAbsoluteExpired
	}
	return nil
}

// reportRequestTask 记录已终止请求任务在会话提交前出现的错误或取消状态。
func (t *SessionMiddleware) reportRequestTask(requestTask threading.Task, state threading.TaskState) {
	if err := threading.TaskErrorOf(requestTask); err != nil {
		t.log(logging.ERROR, "request pipeline failed before session commit: %s", err.Error())
		return
	}
	if requestTask.IsCanceled() || state == threading.TaskCanceled {
		t.log(logging.WARNING, "request pipeline task was canceled before session commit")
		return
	}
	if state == threading.TaskFaulted {
		t.log(logging.ERROR, "request pipeline failed before session commit")
	}
}

// invokeNext 调用后继处理器，并将同步 panic 转换为错误。
func (t *SessionMiddleware) invokeNext(context http.IHttpContext, next http.RequestHandler) (task threading.Task, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			task = nil
			err = fmt.Errorf("session SessionMiddleware: next handler panicked: %v", recovered)
		}
	}()
	return next(context), nil
}

// isTerminalTaskState 报告任务状态是否已经结束且无需继续等待。
func (t *SessionMiddleware) isTerminalTaskState(state threading.TaskState) bool {
	return state == threading.TaskSucceeded || state == threading.TaskCanceled || state == threading.TaskFaulted
}

// commitSession 提交会话，并最多等待 IOTimeout。
func (t *SessionMiddleware) commitSession(sessionValue session.ISession) error {
	if sessionValue == nil {
		return errors.New("session is nil")
	}
	timeout := t._options.IOTimeout().Get()
	commit := sessionValue.CommitAsync(nil)
	if commit == nil {
		return errors.New("session commit returned a nil task")
	}
	if !waitTaskWithin(commit, timeout) {
		err := fmt.Errorf("%w after %s", errSessionIOTimeout, timeout)
		if value, ok := sessionValue.(*DefaultSession); ok {
			value.setError(err)
		}
		return err
	}
	if err := threading.TaskErrorOf(commit); err != nil {
		return err
	}
	if commit.IsCanceled() {
		return errors.New("session commit was canceled")
	}
	return nil
}

// removeSession 在 IOTimeout 内删除缓存条目。
func (t *SessionMiddleware) removeSession(key string) error {
	timeout := t._options.IOTimeout().Get()
	return runBounded(timeout, func() error {
		return removeSessionData(t._factory.Cache(), key)
	})
}

// log 以 SessionMiddleware 类型标识输出中间件日志。
func (t *SessionMiddleware) log(level logging.LogLevel, format string, args ...any) {
	if t._logger == nil {
		return
	}
	t._logger.LogCore(core.TypeOf[SessionMiddleware](), level, format, args...)
}

// setNoStoreHeaders 禁止浏览器和中间缓存保存与会话相关的响应。
func setNoStoreHeaders(response http.IHttpResponse) {
	if response == nil {
		return
	}
	response.Headers().Set(header.CacheControl, "no-cache,no-store")
	response.Headers().Set(header.Pragma, "no-cache")
	response.Headers().Set(header.Expires, "-1")
}
