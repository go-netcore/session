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

const (
	defaultIdleTimeout     = 20 * time.Minute
	defaultIOTimeout       = 1 * time.Second
	defaultAbsoluteTimeout = 12 * time.Hour
	defaultCookieSameSite  = cookie.Lax
)

type Options struct {
	_b    cookie.ICookieBuilder
	_idle time.Duration
	_io   time.Duration
	_ab   time.Duration
}

func (t *Options) Ctor() {
	t._b = &builder{}
	t._b.Name().Set(session.CookieName)
	t._b.Path().Set(session.CookiePath)
	// 生产默认必须通过 HTTPS 发送会话 Cookie。纯 HTTP 的本地示例应在
	// 配置中显式关闭 Secure，生产环境不得关闭。
	t._b.Secure().Set(true)
	t._b.SameSiteMode().Set(defaultCookieSameSite)
	t._b.HttpOnly().Set(true)
	t._b.IsEssential().Set(true)
	t._idle = defaultIdleTimeout
	t._io = defaultIOTimeout
	t._ab = defaultAbsoluteTimeout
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
	return core.PropertyFactory(func() time.Duration { return t._idle }, func(d time.Duration) {
		if d <= 0 {
			panic("session idle timeout must be greater than zero")
		}
		t._idle = d
	})
}
func (t *Options) IOTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._io }, func(d time.Duration) {
		if d <= 0 {
			panic("session I/O timeout must be greater than zero")
		}
		if d > 2*time.Second {
			panic("session I/O timeout must be less than 2 seconds")
		}
		t._io = d
	})
}
func (t *Options) AbsoluteTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._ab }, func(d time.Duration) {
		if d <= 0 {
			panic("session absolute timeout must be greater than zero")
		}
		t._ab = d
	})
}

type builder struct {
	cookie.Builder
}

func (t *builder) Expiration() core.Property[time.Time] {
	return core.PropertyFactory(func() time.Time { return time.Time{} }, func(s time.Time) { panic("cannot set expiration for [session.SessionOptions]") })
}
