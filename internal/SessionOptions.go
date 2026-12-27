// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package internal

import (
	"time"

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

// Options configures session cookie attributes and server-side timeouts.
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
	t._b.SecurePolicy().Set(cookie.Always)
	t._b.SameSiteMode().Set(defaultCookieSameSite)
	t._b.HttpOnly().Set(true)
	t._b.IsEssential().Set(true)
	t._idle = defaultIdleTimeout
	t._io = defaultIOTimeout
	t._ab = defaultAbsoluteTimeout
}

// Cookies returns a property that gets or sets the cookie builder used for
// session cookies. Assigning nil panics. The default builder uses
// session.CookieName, Path=/, HttpOnly=true, IsEssential=true, SameSite=Lax and
// SecurePolicy=Always.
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

// IdleTimeout returns a property that gets or sets the sliding idle timeout.
// The default is 20 minutes; assigning a non-positive duration panics.
func (t *Options) IdleTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._idle }, func(d time.Duration) {
		if d <= 0 {
			panic("session idle timeout must be greater than zero")
		}
		t._idle = d
	})
}

// IOTimeout returns a property that gets or sets the cache I/O wait timeout.
// The default is one second; values must be greater than zero and no greater
// than two seconds, otherwise assignment panics.
func (t *Options) IOTimeout() core.Property[time.Duration] {
	return core.PropertyFactory(func() time.Duration { return t._io }, func(d time.Duration) {
		if d <= 0 {
			panic("session I/O timeout must be greater than zero")
		}
		if d > 2*time.Second {
			panic("session I/O timeout must be less than or equal to 2 seconds")
		}
		t._io = d
	})
}

// AbsoluteTimeout returns a property that gets or sets the non-renewable
// absolute session lifetime. The default is 12 hours; assigning a non-positive
// duration panics.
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

// Expiration 禁止为会话 Cookie 设置浏览器过期时间；会话有效期由服务端
// IdleTimeout 和 AbsoluteTimeout 控制，赋值时直接 panic。
func (t *builder) Expiration() core.Property[time.Time] {
	return core.PropertyFactory(func() time.Time { return time.Time{} }, func(s time.Time) { panic("cannot set expiration for [session.SessionOptions]") })
}
