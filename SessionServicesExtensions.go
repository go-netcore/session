// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

package session

import (
	"github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/session"
	"github.com/go-netcore/ginject"
	"github.com/go-netcore/options"
)

// AddSession register necessary services for session.
//
// To enable session service, ICache must be implemented,
// and registered in the DI container. The core/caching package
// provides a default in-memory ICache implementation.
func AddSession(configure func(options *Options), services ginject.IServiceCollection) ginject.IServiceCollection {
	if configure == nil {
		panic("session configure delegate cannot be nil")
	}
	if services == nil {
		panic("session service collection cannot be nil")
	}
	ginject.AddTransient[session.ISessionFactory, *sessionFactory](services)
	options.Configure(configure, services)
	return services
}

// UseSession register session middleware to HTTP pipeline,
// use AddSession to register necessary services for dependencies.
func UseSession(app http.IApplicationBuilder) http.IApplicationBuilder {
	if app == nil {
		panic("session application builder cannot be nil")
	}
	app.UseMiddleware(&middleware{})
	return app
}
