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
// The host must provide a caching.ICache implementation. AddSession registers an
// internal session factory and the default Options, and UseSession appends the
// internal middleware to an HTTP pipeline. AddSession does not register the
// public ISessionFactory from the abs/http/session package, so applications
// cannot replace session creation through dependency injection; shared caching,
// persistence and storage extensions belong in caching.ICache and Options:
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
// A new session is not written to the cache when it is created. Application code
// establishes it by writing a value; the payload is committed before the response
// starts and the cookie is added only after that commit succeeds. A new session
// that is never modified neither persists nor issues a cookie. Existing
// sessions are loaded and validated before the request handler runs, with cache
// waits bounded by IOTimeout. When the request finishes, an existing session
// commits its changes or refreshes its sliding idle lifetime through Refresh.
// Whether a cache Get operation also refreshes an entry is implementation-
// specific; core/caching.MemoryCache does refresh sliding expiration.
// Middleware commits the current session held by ISessionFeature when the
// request finishes. Replacing that session with nil before the response starts
// revokes a pending new-session cookie and skips the commit, without removing an
// existing server-side session. A non-nil replacement must preserve the original
// server-side identity (for example, by decorating the original session), because
// ISession does not expose its storage key. When the replacement supports
// SetRotationHandler, middleware binds cookie rotation to it. Replacing the
// session after the response starts cannot change a cookie already issued.
//
// The serialized server payload uses format version 3 and includes a server-
// generated identifier and creation time. A missing or empty cache value, or a
// payload that fails validation, is treated as an invalid session. When the old
// key is known, middleware removes its cache entry and establishes a new session
// key; a new cookie is still issued only after that new session is modified and
// committed. If ICache.Get panics, middleware recovers and treats it as a cache
// failure, preserving the existing browser cookie for that request. Because
// ICache has no error result, an implementation that swallows a backend failure
// and returns nil is indistinguishable from a miss and causes the same key
// rotation as an invalid session.
//
// The default cookie is named .GoNetCore.Session, uses Path=/, HttpOnly,
// IsEssential, SameSite=Lax and SecurePolicy=Always (always emitting Secure).
// The cookie has no MaxAge or Expires attribute; IdleTimeout and AbsoluteTimeout
// control server-side validity rather than browser cookie retention. MaxAge only
// changes how long a browser retains the cookie and must not be used as a
// substitute for either server-side timeout.
//
// # Lifecycle and expiry
//
// IdleTimeout is passed to cache entries as sliding expiration and is refreshed
// by every successful commit, including Refresh for unmodified existing
// sessions. AbsoluteTimeout is checked against the creation time stored in the
// server payload. An expired session is not reusable, and middleware rotates the
// key when it is safe to do so. A commit that reaches absolute expiry removes the
// cache entry and completes with an error; middleware treats that as expected
// expiration and issues no cookie. Rotate should be called after successful
// authentication or a privilege change. Changes made after the response has
// started cannot establish a new session or rotate its key; writing to a new
// session that has not yet been established panics. An existing session, or a
// new session established before the response starts, may still be modified
// after the response starts; those changes are committed when the request
// finishes, so streaming handlers must not rely on persistence timing in the
// middle of a response.
//
// IOTimeout bounds how long a request worker waits for each underlying cache
// load, write, refresh or removal call; it must be positive and no greater than
// two seconds. The default is one second. The cache interface is synchronous and
// has no context, so a timed-out call can continue in the background when the
// cache implementation does not return. It also does not cancel the underlying
// cache work.
//
// # Security
//
// Session keys contain 32 cryptographically random bytes encoded as unpadded
// base64url. Server-side session identifiers contain 16 random bytes. Multiple
// valid cookies with the same name are rejected, and responses for existing
// sessions disable caching. Keep SecurePolicy set to Always outside local
// plain-HTTP development, serve the cookie over HTTPS, and use a shared,
// thread-safe cache for multiple instances.
// This package provides session transport, not authentication or authorization.
//
// # Concurrency
//
// Configure Options before the pipeline starts receiving requests and treat the
// resolved value as read-only. An ISession belongs to one request and must not be
// shared across requests. Individual state accesses are synchronized internally,
// but multi-step rotation and commit operations are not thread-safe. Rotate must
// not run concurrently with another Rotate call or a session commit on the same
// session instance; callers must serialize these operations within the request.
// Session replacement should be serialized with commit and rotation and occur
// before the response starts. Feature replacement and cookie establishment remain
// request-scoped. The selected cache must support concurrent access.
//
// # Current limitations
//
// A synchronous ICache operation cannot be forcibly interrupted when IOTimeout
// expires. Writes use last-writer-wins semantics, and this module provides no
// distributed lock, metrics hook or multi-version payload migration. Version 3
// payloads are not readable by older binaries, so rolling deployments that share
// a cache must use a compatible release or drain old sessions. Idle expiration
// depends on the selected ICache implementation honoring SlidingExpiration and
// Refresh. Session keys are limited to 65,535 bytes, values to 16 MiB, entries
// to 65,535 and encoded payloads to 32 MiB. The bundled in-memory cache is not
// suitable for a multi-instance deployment. ISession does not expose the storage
// key, so replacing it with an implementation that uses a different key or store
// requires that implementation to manage its own persistence identity.
//
// # Core Objects
//
// AddSession, UseSession, Rotate, Options and ISession.
package session
