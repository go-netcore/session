// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"sync"

	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
)

// SessionFeature 为单次请求承载可变会话引用。
type SessionFeature struct {
	_p SessionProperty
}

func (t *SessionFeature) Ctor() {}

func (t *SessionFeature) CtorSession(s session.ISession) {
	t._p.Set(s)
}

// NewSessionFeature 创建包含指定会话的 SessionFeature。
func NewSessionFeature(s session.ISession) *SessionFeature {
	r := &SessionFeature{}
	r.CtorSession(s)
	return r
}

// Session 返回可并发读写的会话属性。
func (t *SessionFeature) Session() core.Property[session.ISession] {
	return &t._p
}

// setSessionChanged 登记会话引用变更回调。回调接收新会话和递增后的版本号；
// 回调在 SessionProperty 的写锁内执行，以保证同一个实例上的处理器安装顺序。
func (t *SessionFeature) setSessionChanged(handler func(session.ISession, uint64)) {
	t._p.setChangeHandler(handler)
}

// sessionVersion 返回当前会话引用的版本号，用于识别已被替换的旧会话。
func (t *SessionFeature) sessionVersion() uint64 {
	return t._p.version()
}

// SessionProperty 为请求内的会话引用提供并发安全读写。
type SessionProperty struct {
	_mu      sync.RWMutex
	_session session.ISession
	_version uint64
	_onSet   func(session.ISession, uint64)
}

// Get 返回当前会话引用。
func (t *SessionProperty) Get() session.ISession {
	t._mu.RLock()
	defer t._mu.RUnlock()
	return t._session
}

// Set 替换当前会话引用。
func (t *SessionProperty) Set(value session.ISession) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._session = value
	t._version++
	if t._onSet != nil {
		t._onSet(value, t._version)
	}
}

// setChangeHandler 设置会话引用变化回调，供中间件重新绑定轮换处理器。
func (t *SessionProperty) setChangeHandler(handler func(session.ISession, uint64)) {
	t._mu.Lock()
	defer t._mu.Unlock()
	t._onSet = handler
}

// version 返回会话引用版本号。
func (t *SessionProperty) version() uint64 {
	t._mu.RLock()
	defer t._mu.RUnlock()
	return t._version
}
