// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import "time"
import (
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core/caching"
)

type ISessionFactory = session.ISessionFactory

type sessionFactory struct {
	_c caching.ICache
}

func (t *sessionFactory) Ctor() {}

func (t *sessionFactory) Ctor_(c caching.ICache) {
	t._c = c
}

func (t *sessionFactory) Create(key string, idle time.Duration, timeout time.Duration, establish func() bool, isNew bool) session.ISession {
	return t.CreateWithAbsolute(key, idle, timeout, 0, establish, isNew)
}

// CreateWithAbsolute creates a session with an optional absolute lifetime.
// A zero absolute timeout preserves the legacy behavior for custom callers.
func (t *sessionFactory) CreateWithAbsolute(key string, idle time.Duration, timeout time.Duration, absolute time.Duration, establish func() bool, isNew bool) session.ISession {
	if key == "" {
		panic("session key cannot be empty")
	}
	if t._c == nil {
		panic("session cache cannot be nil")
	}
	if establish == nil {
		panic("session establishment delegate cannot be nil")
	}
	if idle <= 0 {
		panic("session idle timeout must be greater than zero")
	}
	if timeout <= 0 {
		panic("session I/O timeout must be greater than zero")
	}
	if absolute < 0 {
		panic("session absolute timeout cannot be negative")
	}
	if !establish() {
		panic("the response has already started; session cannot be established")
	}
	session := &defaultSession{}
	session.Ctor_(t._c, key, idle, timeout, absolute, establish, isNew)
	return session
}
