// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

package session

import (
	_ "unsafe"

	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/ginject"
	"github.com/go-netcore/options"
	"github.com/go-netcore/session/internal"
)

// Options configures session cookie attributes, idle and absolute lifetimes,
// and the cache I/O timeout.
type Options = internal.Options

// ISession is the server-side session contract for one request.
type ISession = session.ISession

// AddSession registers the session factory and default Options in services.
//
// The host must provide a caching.ICache implementation to the dependency
// injection container. AddSession panics when configure or services is nil.
func AddSession(configure func(options *Options), services ginject.IServiceCollection) ginject.IServiceCollection {
	if configure == nil {
		panic("session configure delegate cannot be nil")
	}
	if services == nil {
		panic("session service collection cannot be nil")
	}
	ginject.AddTransient[*internal.SessionFactory, *internal.SessionFactory](services)
	options.Configure(configure, services)
	return services
}

// UseSession appends the session middleware to app and returns app.
//
// AddSession must register the required services before the pipeline is used.
// UseSession panics when app is nil.
func UseSession(app http.IApplicationBuilder) http.IApplicationBuilder {
	if app == nil {
		panic("session application builder cannot be nil")
	}
	app.UseMiddleware(&internal.SessionMiddleware{})
	return app
}

// Rotate replaces the current request session's server-side key and response
// cookie.
//
// Call Rotate after successful authentication, a privilege change, or before a
// sensitive operation to reduce session-fixation risk. Session values are
// preserved while the server-side session identifier is regenerated. Rotate
// returns an error when the request is already canceled when Rotate is called,
// the response has already started, the session is expired or unavailable, the
// session implementation does not support rotation, or a cache operation fails.
// It panics when context is nil.
//
// Rotate is not safe to call concurrently on the same session instance. Callers
// must serialize Rotate with other Rotate calls and with session commits for the
// request; concurrent calls can leave the response cookie and server-side key
// inconsistent.
//
//go:linkname Rotate github.com/go-netcore/session/internal.__session_rotate
func Rotate(context http.IHttpContext) error
