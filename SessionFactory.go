// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import "time"
import (
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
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
	if key == "" {
		panic("")
	}
	if !establish() {
		panic("")
	}
	return core.New[*defaultSession](t._c, key, idle, timeout, establish, isNew)
}