// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by Apache-style license that can
// be found in the LICENSE file.

// Package session implements the session middleware.
//
// A Session extension of the HTTP application, internal storage relies on
// the implementation of the cache.ICache component, provide necessary support
// by registering the ICache service to the DI container.
//
// The '/go-netcore/ext/cache' package provides a default memory cache
// implementation, using cache.AddMemoryCache to register the default
// cache service or custom implementation cache service of cache.ICache
// and register to the DI container.
//
// # The ICache type service must be registered when use the session.
//
// For session caching, the session component depends on an ICache implementation,
// which must be available in the dependency injection container.
//
// # Core Object
//
// ISession,
// Options,
// AddSession,
// UseSession
package session
// @ Create by 18lii 2025-4-16