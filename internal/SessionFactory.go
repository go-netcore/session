// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"time"

	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/options"
)

// SessionFactory 根据缓存和 Options 创建 DefaultSession。
type SessionFactory struct {
	_c caching.ICache
	_o Options
}

func (t *SessionFactory) Ctor() {
	t._o = *core.New[*Options]()
}

func (t *SessionFactory) CtorCache(c caching.ICache) {
	t.Ctor()
	t._c = c
}

func (t *SessionFactory) CtorCacheWithOptions(c caching.ICache, configured options.IOptions[*Options]) {
	t._c = c
	if configured != nil {
		if resolved := configured.Value(); resolved != nil {
			t._o = *resolved
			return
		}
	}
	t.Ctor()
}

// Create 使用工厂配置创建会话。idle 或 timeout 为负数时使用 Options 默认值；
// establish 仅在会话实际写入时调用，返回 false 时 panic；isNew 表示 key 是否对应新会话。
func (t *SessionFactory) Create(key string, idle time.Duration, timeout time.Duration, establish func() bool, isNew bool) *DefaultSession {
	if key == "" {
		panic("session key cannot be empty")
	}
	if t._c == nil {
		panic("session cache cannot be nil")
	}
	if establish == nil {
		panic("session establishment delegate cannot be nil")
	}
	if idle < 0 {
		idle = t._o.IdleTimeout().Get()
	}
	if idle <= 0 {
		panic("session idle timeout must be greater than zero")
	}
	if timeout < 0 {
		timeout = t._o.IOTimeout().Get()
	}
	if timeout <= 0 {
		panic("session I/O timeout must be greater than zero")
	}
	absolute := t._o.AbsoluteTimeout().Get()
	if absolute < 0 {
		panic("session absolute timeout cannot be negative")
	}
	session := &DefaultSession{}
	session.Ctor_(t._c, key, idle, timeout, absolute, establish, isNew)
	return session
}

func (t *SessionFactory) Cache() caching.ICache {
	return t._c
}
