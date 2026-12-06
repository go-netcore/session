// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import "time"
import (
	"github.com/go-netcore/abs/http/cookie"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/core"
)

type Options struct {
	_b    cookie.ICookieBuilder
	_idle time.Duration
	_io   time.Duration
}

func (t *Options) Ctor() {
	t._b = &builder{}
	t._b.Name().Set(session.CookieName)
	t._b.Path().Set(session.CookiePath)
	t._b.Secure().Set(false)
	t._b.SameSiteMode().Set(cookie.Lax)
	t._b.HttpOnly().Set(true)
	t._b.IsEssential().Set(false)
}

func (t *Options) Cookies() core.Property[cookie.ICookieBuilder] {
	return core.PropertyFactory(func() cookie.ICookieBuilder {
		return t._b
	}, func(d cookie.ICookieBuilder) {
		if d == nil {
			panic("value cannot be nil")
		}
		t._b = d
	})
}
func (t *Options) IdleTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._idle }, func(d time.Duration) { t._idle = d })
}
func (t *Options) IOTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._io }, func(d time.Duration) { t._io = d })
}

type builder struct {
	cookie.Builder
}

func (t *builder) Expiration() core.Property[time.Time] {
	return core.PropertyFactory(func() time.Time { return time.Time{} }, func(s time.Time) { panic("cannot set expiration for [session.SessionOptions]") })
}
