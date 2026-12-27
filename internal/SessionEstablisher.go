// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"errors"
	"fmt"
	"sync"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/core/threading"
)

// Establisher 管理新会话 Cookie 的登记、响应启动前提交、轮换及失败回滚。
type Establisher struct {
	_mu                   sync.Mutex
	_context              http.IHttpContext
	_cookie               string
	_options              Options
	_commit               func() error
	_check                func() bool
	_isNew                bool
	_ses                  bool
	_sealed               bool
	_startCommitAttempted bool
	_startCommitErr       error
	_rotationPrevCookie   string
	_rotationPrevSes      bool
	_rotationApplied      bool
}

func (t *Establisher) Ctor() {}

func (t *Establisher) Ctor_(context http.IHttpContext, cookie string, options Options) {
	if context == nil {
		panic("http context cannot be nil")
	}
	t._context = context
	t._cookie = cookie
	t._options = options
	context.Response().OnStarting(t.callback, t)
}

// setCommit 登记响应启动前用于持久化新会话的提交函数。
func (t *Establisher) setCommit(commit func() error, isNew bool) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._commit = commit
	t._isNew = isNew
}

// setSessionCheck 登记响应启动前的会话可用性检查，用于拦截已清空或绝对过期的会话。
func (t *Establisher) setSessionCheck(check func() bool) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._check = check
}

// startCommitResult 返回响应启动回调是否尝试提交以及提交错误。
func (t *Establisher) startCommitResult() (bool, error) {
	t._mu.Lock()
	defer t._mu.Unlock()
	return t._startCommitAttempted, t._startCommitErr
}

// callback 在响应启动时提交已经登记的新会话，提交成功后才写入 Cookie。
func (t *Establisher) callback(state any) threading.Task {
	establish, ok := state.(*Establisher)
	if !ok || establish == nil {
		panic("invalid session establishment callback state")
	}
	establish._mu.Lock()
	shouldSet := establish._ses
	commit := establish._commit
	check := establish._check
	isNew := establish._isNew
	establish._sealed = true
	establish._mu.Unlock()

	if shouldSet && check != nil && !check() {
		establish._mu.Lock()
		establish._ses = false
		establish._mu.Unlock()
		shouldSet = false
	}
	if shouldSet && isNew && commit != nil {
		establish._mu.Lock()
		establish._startCommitAttempted = true
		establish._mu.Unlock()
		err := runCommit(commit)
		establish._mu.Lock()
		if err != nil {
			establish._ses = false
			if !errors.Is(err, errSessionAbsoluteExpired) && !errors.Is(err, errSessionCleared) {
				establish._startCommitErr = err
			}
		}
		shouldSet = establish._ses
		establish._mu.Unlock()
	}
	if shouldSet && check != nil && !check() {
		establish._mu.Lock()
		establish._ses = false
		establish._mu.Unlock()
		shouldSet = false
	}
	if shouldSet {
		t.set()
	}
	return threading.CompletedTask()
}

// runCommit 执行提交函数，并将 panic 转换为错误。
func runCommit(commit func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("session commit panicked: %v", recovered)
		}
	}()
	return commit()
}

// set 将当前登记的新会话或轮换 Cookie 写入响应，并设置禁止缓存响应头。
func (t *Establisher) set() {
	options := t._options.Cookies().Get()
	t._context.Response().Cookies().AppendWithOptions(
		options.Name().Get(),
		t._cookie,
		options.Build(),
		t._context.Request().IsHttps().Get(),
	)
	setNoStoreHeaders(t._context.Response())
}

// Try 在允许登记新会话时返回 true；响应启动后尚未登记的新会话会被拒绝，
// 已经登记的会话仍返回 true。
func (t *Establisher) Try() bool {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._sealed && !t._ses && !t._context.Response().HasStarted() {
		t._ses = true
	}
	return t._ses
}

// Revoke 撤销尚未发送的新会话 Cookie。提交失败时调用，避免浏览器收到
// 一个没有对应服务端载荷的会话 key。
func (t *Establisher) Revoke() {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._sealed {
		t._ses = false
	}
}

// TakeRotation 为会话轮换登记新的 Cookie 值。响应已经开始时不能轮换，
// 否则浏览器会继续持有已经失效的旧 key。
func (t *Establisher) TakeRotation(value string) bool {
	if value == "" {
		return false
	}
	t._mu.Lock()
	defer t._mu.Unlock()
	if t._sealed || t._context.Response().HasStarted() {
		return false
	}
	t._rotationPrevCookie = t._cookie
	t._rotationPrevSes = t._ses
	t._rotationApplied = true
	t._cookie = value
	t._ses = true
	return true
}

// RollbackRotation 恢复失败轮换前的 Cookie 状态。响应已经开始时 Cookie
// 可能已经写出，此时返回 false 表示无法回滚。
func (t *Establisher) RollbackRotation() bool {
	t._mu.Lock()
	defer t._mu.Unlock()
	if !t._rotationApplied {
		return true
	}
	if t._sealed || t._context.Response().HasStarted() {
		return false
	}
	t._cookie = t._rotationPrevCookie
	t._ses = t._rotationPrevSes
	t._rotationApplied = false
	return true
}
