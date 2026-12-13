// Copyright (c) 2025 18lii. All rights reserved. Use of this
// source code is governed by the Apache License 2.0, which can
// be found in the LICENSE file.

// Package session implements server-side session middleware.
//
// The browser receives a cryptographically random session key in a cookie,
// while session values and the creation timestamp remain on the server in a
// caching.ICache implementation. Sessions use a sliding idle timeout and an
// absolute timeout that cannot be extended by later requests.
//
// Register a caching.ICache before calling AddSession. AddSession registers the
// session factory and default Options, and UseSession appends the middleware to
// an HTTP pipeline:
//
//	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
//		return core.New[*caching.MemoryCache](10_000)
//	}, services)
//
//	session.AddSession(func(options *session.Options) {
//		options.IOTimeout().Set(time.Second)
//		options.IdleTimeout().Set(20 * time.Minute)
//		options.AbsoluteTimeout().Set(8 * time.Hour)
//	}, services)
//	session.UseSession(app)
//
// # Session model
//
// A new session is persisted from middleware state, not during the first read.
// A new-session payload is committed before its cookie is written; existing
// sessions are loaded with a bounded I/O wait, refreshed on access and committed
// after the request handler completes. The serialized server payload
// uses format version 3 and includes a server-generated identifier and creation
// time. Malformed or unknown formats are rejected safely.
//
// The default cookie is named .GoNetCore.Session, uses Path=/, HttpOnly,
// SameSite=Lax and Secure=true. The cookie has no MaxAge or Expires attribute;
// IdleTimeout and AbsoluteTimeout control server-side validity rather than
// browser cookie retention. MaxAge only changes how long a browser retains the
// cookie and must not be used as a substitute for either server-side timeout.
//
// # Lifecycle and expiry
//
// IdleTimeout is mapped to cache sliding expiration. AbsoluteTimeout is checked
// against the creation time stored in the server payload. An expired session is
// not reusable, and middleware rotates the key when it is safe to do so.
// Rotate should be called after successful authentication or a privilege change.
// Changes made after the response has started cannot establish a new session or
// rotate its key. An existing session may still be modified after the response
// starts; those changes are committed when the request finishes, so streaming
// handlers must not rely on persistence timing in the middle of a response.
//
// IOTimeout bounds how long a request worker waits for one cache load or commit;
// it must be positive and no greater than two seconds. The default is one
// second. The cache interface is synchronous and has no context, so a timed-out
// call can continue in the background when the cache implementation does not
// return. It also does not cancel the underlying cache work.
//
// # Security
//
// Session keys contain 32 cryptographically random bytes encoded as unpadded
// base64url. Server-side session identifiers contain 16 random bytes. Duplicate
// same-name cookies are rejected, and responses for existing sessions disable
// caching. Keep Secure enabled outside local plain-HTTP development, serve the
// cookie over HTTPS, and use a shared, thread-safe cache for multiple instances.
// This package provides session transport, not authentication or authorization.
//
// # Concurrency
//
// Configure Options before the pipeline starts receiving requests and treat the
// resolved value as read-only. An ISession belongs to one request and must not be
// shared across requests. Its methods are synchronized internally, but feature
// replacement and cookie establishment remain request-scoped. The selected cache
// must support concurrent access.
//
// # Current limitations
//
// A synchronous ICache operation cannot be forcibly interrupted when IOTimeout
// expires. Writes use last-writer-wins semantics, and this module provides no
// distributed lock, metrics hook or multi-version payload migration. Version 3
// payloads are not readable by older binaries, so rolling deployments that share
// a cache must use a compatible release or drain old sessions. The bundled
// in-memory cache is not suitable for a multi-instance deployment.
//
// # Core Objects
//
// AddSession, UseSession, Rotate, Options, ISession and ISessionFactory.
package session
