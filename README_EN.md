# GO-NETCORE Server-Side Session Middleware

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/session.svg)](https://pkg.go.dev/github.com/go-netcore/session)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/session.svg?style=flat-square)](https://github.com/go-netcore/session/tags)

<div align="left">

[中文](README.md) | English

</div>

`session` provides server-side session middleware for the GO-NETCORE HTTP pipeline. The browser stores only a cryptographically random session key, while session values, a server-side identifier and the creation time remain in `caching.ICache`. The module supports sliding idle expiry, a non-renewable absolute expiry and session-key rotation after authentication.

This module handles session loading, establishment, commit, cookie issuance and rotation. It does not provide an HTTP server, protocol parsing, authentication or authorization. The host must register a session cache; the in-memory cache in `core/caching` is suitable only for a single instance.

The session factory and middleware are internal implementations. `AddSession` does not register the public `ISessionFactory` from `abs/http/session`, and applications cannot replace session creation through dependency injection. Shared caching, persistence and storage extensions belong in `caching.ICache` and `Options`.

## Requirements

- Go 1.21 or later.
- `github.com/go-netcore/abs v1.0.8` or a compatible version.
- `github.com/go-netcore/core v1.0.8` or a compatible version.
- `github.com/go-netcore/ginject v1.0.8` or a compatible version.
- `github.com/go-netcore/http v1.0.6` or a compatible version.
- `github.com/go-netcore/logging v1.0.6` or a compatible version.
- `github.com/go-netcore/options v1.0.9` or a compatible version.
- The dependency injection container must provide a `caching.ICache` implementation.
- The session middleware is an internal implementation that logs through a `github.com/go-netcore/logging` generic logger; ghost hosts register it automatically, and the middleware constructs a default logger when a standalone host does not provide one.

## Installation

```bash
go get github.com/go-netcore/session@latest
```

## Quick Start

The following program registers session services, appends the middleware to an HTTP pipeline and builds it. It does not listen on a socket:

```go
package main

import (
	"fmt"
	"time"

	abshttp "github.com/go-netcore/abs/http"
	"github.com/go-netcore/abs/http/cookie"
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/ginject"
	netcorehttp "github.com/go-netcore/http"
	"github.com/go-netcore/session"
)

func main() {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingleton[abshttp.IMiddlewareFactory, *abshttp.MiddlewareFactory](services)
	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
		return core.New[*caching.MemoryCache](10_000)
	}, services)

	session.AddSession(func(options *session.Options) {
		options.Cookies().Get().Name().Set("app-session")
		options.Cookies().Get().SecurePolicy().Set(cookie.Always)
		options.IOTimeout().Set(time.Second)
		options.IdleTimeout().Set(20 * time.Minute)
		options.AbsoluteTimeout().Set(8 * time.Hour)
	}, services)

	provider := services.BuildServiceProvider()
	app := core.New[*netcorehttp.ApplicationBuilder](provider)
	session.UseSession(app)

	fmt.Printf("session pipeline ready: %t\n", app.Build() != nil)
}
```

Output:

```text
session pipeline ready: true
```

This example uses the in-memory cache to demonstrate service registration. A multi-instance deployment must use a shared, thread-safe `ICache` implementation.

## Session Model

- The cookie contains only a 32-byte cryptographically random key encoded as unpadded base64url.
- The server payload uses format version 3 and contains a 16-byte random session identifier, the creation time and session entries.
- `IdleTimeout` is stored as the cache entry's sliding expiration and is refreshed by every successful commit; an unmodified existing session is refreshed through `Refresh`. Whether a read itself refreshes the entry is implementation-specific, and `core/caching.MemoryCache.Get` does refresh sliding expiration.
- `AbsoluteTimeout` is checked against the server-side creation time and cannot be extended by later requests.
- A modified new session commits its payload before the response starts and issues its cookie only after that commit succeeds; a new session that is never modified neither persists nor issues a cookie. Existing sessions do not reissue the cookie, and their responses disable caching.
- A commit that reaches absolute expiry returns an error; middleware treats it as expected expiration, issues no cookie and does not log an ERROR.
- An existing session, or a new session established before the response starts, may still be modified after the response starts; those changes are committed when the request finishes and do not reissue the cookie. Writing to a new session that has not yet been established after the response starts panics.
- Middleware commits the current session held by `ISessionFeature`. Replacing it with `nil` before the response starts revokes a pending new-session cookie and skips the commit, without deleting an existing server-side session. A non-nil replacement must preserve the original server-side key/storage identity, and middleware rebinds the rotation handler when the replacement supports `SetRotationHandler`. Replacing the session after the response starts cannot change a cookie already issued.
- Malformed cookies are rejected and establish a new session; multiple valid cookies with the same name are treated as invalid and rotate the session key.
- A nil or empty `ICache.Get` result, or a payload that fails decoding, is treated as an invalid session; when the old key is known, its cache entry is removed and a new session is established.
- A panic from `ICache.Get` is treated as a cache failure that preserves the existing browser cookie and records the load error. Because `ICache` has no error result, an implementation that swallows a backend failure and returns nil is indistinguishable from a miss and rotates the session like an invalid session.

## Configuration

The default cookie is named `.GoNetCore.Session` and uses `Path=/`, `HttpOnly=true`, `IsEssential=true`, `SameSite=Lax` and `SecurePolicy=Always` (always emitting `Secure`). It has no `MaxAge` or `Expires` attribute; browser cookie retention is independent of server-side idle and absolute expiry. `MaxAge` only changes how long a browser retains the cookie and must not be used as a substitute for `IdleTimeout` or `AbsoluteTimeout`.

- `Cookies()` controls the cookie name, path, domain, `IsEssential`, `MaxAge`, `SecurePolicy`, SameSite and HttpOnly attributes.
- `Secure()` is a compatibility view: `Set(true)` maps to `Always` and `Set(false)` maps to `NonePolicy`; use `SecurePolicy().Set(cookie.SameAsRequest)` to follow the request protocol.
- `IdleTimeout()` defaults to 20 minutes and controls server-side sliding idle expiry.
- `IOTimeout()` defaults to one second and must be greater than zero and no greater than two seconds.
- `AbsoluteTimeout()` defaults to 12 hours and controls non-renewable absolute expiry.
- The default cookie builder rejects `Expiration()` with a panic; server-side timeouts control session validity. If `Cookies().Set(...)` replaces the builder with a custom `ICookieBuilder`, that implementation determines `Expiration` behavior.

`IOTimeout` limits how long one underlying cache load, write, refresh or removal call may occupy a request worker. It does not forcibly stop a synchronous call already inside `ICache`. If a cache implementation blocks indefinitely, the request still returns on time, but the underlying call can continue running.

## Lifecycle

1. Register `caching.ICache` and other dependencies, then call `AddSession`.
2. Call `UseSession` before building the pipeline; the middleware installs `ISessionFeature` for each request.
3. The middleware synchronously loads and validates an existing session before invoking the handler, with the wait bounded by `IOTimeout`. A missing or corrupted session rotates to a new session, while a panic from `ICache.Get` is treated as a cache failure that preserves the existing cookie.
4. A modified new session commits its payload before the response starts and issues its cookie only after that commit succeeds; a new session that is never modified is neither persisted nor issued a cookie. An existing session commits changes after the handler completes and uses `Refresh` to extend idle lifetime when it was not modified. Reaching absolute expiry during commit removes the cached payload and is treated as expected expiration without issuing a cookie.
5. A new session cannot be established and the key cannot be rotated after the response has started; writing to a new session that has not yet been established panics. An existing session, or a new session established before the response starts, may still be modified after the response starts; those changes are committed when the request finishes. Streaming handlers must not rely on persistence timing in the middle of a response.

Call `Rotate` after successful authentication, a privilege change or before a sensitive operation:

```go
if err := session.Rotate(ctx); err != nil {
	return err
}
```

`Rotate` generates a new server-side key and session identifier, preserves session contents and updates the response cookie. It returns an error when the request is already canceled at the time `Rotate` is called, the response has started, the session is expired or unavailable, the implementation does not support rotation or a cache operation fails. It panics when context is nil. `Rotate` is not thread-safe: do not call it concurrently on the same session instance or concurrently with a session commit.

## Security

- `SecurePolicy=Always` is the default. Change it only for local plain-HTTP development, and expose production traffic through TLS.
- `HttpOnly` and `SameSite=Lax` are enabled by default to reduce script access and cross-site request risk.
- Session keys and server-side identifiers come from `crypto/rand`, not timestamps, process IDs or counters.
- Rotate the session key after authentication to reduce session-fixation risk.
- Do not store unnecessary sensitive data such as passwords or tokens; session entries are persisted as the raw bytes supplied by the application.
- Multi-instance deployments must share a cache and rely on its access controls, durability and failure recovery.

## Concurrency and Consistency

Configure `Options` before the pipeline receives requests and treat the resolved value as read-only. An `ISession` belongs to one request and must not be shared across requests. Individual state accesses are synchronized internally, but `Rotate` and commits are multi-step operations that are not thread-safe; callers must serialize and await them within the request. Replacing the request session should also be serialized with commit and rotation and completed before the response starts, because a cookie already issued cannot be changed. Response establishment and feature lifetime remain request-scoped.

Cache writes currently use last-writer-wins semantics and there is no distributed lock. Avoid assuming conflict-free updates when concurrent requests modify the same server-side session; use a transactional store for strongly consistent business state.

## Current Limitations

- The synchronous `ICache` interface has no context, so `IOTimeout` cannot forcibly interrupt an underlying cache call.
- Only version 3 session payloads are supported. Older binaries cannot read them, so drain old sessions or deploy compatible versions during a rolling upgrade.
- Idle expiry depends on the selected `ICache` implementation honoring `SlidingExpiration` and `Refresh`; third-party caches without those capabilities cannot guarantee automatic renewal.
- Session keys are limited to 65,535 bytes, individual values to 16 MiB, entries to 65,535 and encoded payloads to 32 MiB. Writes beyond a limit panic, and encoding or decoding payloads beyond the payload limit returns an error.
- There is no distributed lock, session conflict detection or metrics hook for failed commits.
- `ISession` does not expose its storage key; a replacement that uses a different key or store must manage its own persistence identity, otherwise the middleware cookie remains bound to the original key.
- `core/caching.MemoryCache` is process-local and is not suitable for a multi-instance production deployment.
- Authentication, authorization, login flows and user identity validation belong to modules such as `security`, not to this package.

## Documentation

- [API reference](https://pkg.go.dev/github.com/go-netcore/session)
- [Guide](https://doc.go-netcore.net/en/session)
- [Source repository](https://github.com/go-netcore/session)

## License

This project is licensed under the [Apache License 2.0](LICENSE).
