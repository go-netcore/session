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

## Requirements

- Go 1.21 or later.
- `github.com/go-netcore/abs v1.0.4` or a compatible version.
- `github.com/go-netcore/core v1.0.4` or a compatible version.
- `github.com/go-netcore/ginject v1.0.3` or a compatible version.
- `github.com/go-netcore/http v1.0.2` or a compatible version.
- `github.com/go-netcore/options v1.0.4` or a compatible version.
- The dependency injection container must provide `caching.ICache` and `logging.ILogger` implementations.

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
	"github.com/go-netcore/core"
	"github.com/go-netcore/core/caching"
	"github.com/go-netcore/core/logging"
	"github.com/go-netcore/ginject"
	netcorehttp "github.com/go-netcore/http"
	"github.com/go-netcore/session"
)

func main() {
	services := core.New[*ginject.ServiceCollection]()
	ginject.AddSingleton[abshttp.IMiddlewareFactory, *abshttp.MiddlewareFactory](services)
	ginject.AddSingleton[logging.ILogger, *logging.Logger](services)
	ginject.AddSingletonByFactory[caching.ICache](func(core.IServiceProvider) caching.ICache {
		return core.New[*caching.MemoryCache](10_000)
	}, services)

	session.AddSession(func(options *session.Options) {
		options.Cookies().Get().Name().Set("app-session")
		options.Cookies().Get().Secure().Set(true)
		options.IOTimeout().Set(time.Second)
		options.IdleTimeout().Set(20 * time.Minute)
		options.AbsoluteTimeout().Set(8 * time.Hour)
	}, services)

	provider := services.BuildServiceProvider(nil)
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
- `IdleTimeout` is mapped to cache sliding expiration and is refreshed by valid loads and commits.
- `AbsoluteTimeout` is checked against the server-side creation time and cannot be extended by later requests.
- A new session issues its cookie only after it has been established or modified successfully; responses for existing sessions disable caching.
- An existing session may still be modified after the response starts; those changes are committed when the request finishes and do not reissue the cookie.
- Malformed cookies safely establish a new session; duplicate cookies with the same name are rejected.
- A cache load failure preserves the existing browser cookie instead of treating a temporary backend failure as logout.

## Configuration

The default cookie is named `.GoNetCore.Session` and uses `Path=/`, `HttpOnly=true`, `SameSite=Lax` and `Secure=true`. It has no `MaxAge` or `Expires` attribute; browser cookie retention is independent of server-side idle and absolute expiry. `MaxAge` only changes how long a browser retains the cookie and must not be used as a substitute for `IdleTimeout` or `AbsoluteTimeout`.

- `Cookies()` controls the cookie name, path, domain, Secure, SameSite and HttpOnly attributes.
- `IdleTimeout()` defaults to 20 minutes and controls server-side sliding idle expiry.
- `IOTimeout()` defaults to one second and must be greater than zero and no greater than two seconds.
- `AbsoluteTimeout()` defaults to 12 hours and controls non-renewable absolute expiry.
- The session middleware cannot set the cookie `Expiration` property.

`IOTimeout` limits how long one cache load or commit may occupy a request worker. It does not forcibly stop a synchronous call already inside `ICache`. If a cache implementation blocks indefinitely, the request still returns on time, but the underlying call can continue running.

## Lifecycle

1. Register `caching.ICache`, `logging.ILogger` and other dependencies, then call `AddSession`.
2. Call `UseSession` before building the pipeline; the middleware installs `ISessionFeature` for each request.
3. An existing session is loaded on first access, with its wait bounded by `IOTimeout`.
4. A new session commits its payload before the response starts and issues its cookie only after that commit succeeds; an existing session commits changes after the handler completes.
5. A new session or key rotation cannot be established after the response has started. An existing session may still be modified after the response starts; those changes are committed when the request finishes. Streaming handlers must not rely on persistence timing in the middle of a response.

Call `Rotate` after successful authentication, a privilege change or before a sensitive operation:

```go
if err := session.Rotate(ctx); err != nil {
	return err
}
```

`Rotate` replaces the server-side key, preserves session contents and updates the response cookie. It returns an error when the response has started, the session is unavailable or the implementation does not support rotation.

## Security

- `Secure=true` is the default. Disable it only for local plain-HTTP development, and expose production traffic through TLS.
- `HttpOnly` and `SameSite=Lax` are enabled by default to reduce script access and cross-site request risk.
- Session keys and server-side identifiers come from `crypto/rand`, not timestamps, process IDs or counters.
- Rotate the session key after authentication to reduce session-fixation risk.
- Do not store unnecessary sensitive data such as passwords or tokens; session entries are persisted as the raw bytes supplied by the application.
- Multi-instance deployments must share a cache and rely on its access controls, durability and failure recovery.

## Concurrency and Consistency

Configure `Options` before the pipeline receives requests and treat the resolved value as read-only. An `ISession` belongs to one request and must not be shared across requests. Its methods are synchronized internally, while response establishment and feature lifetime remain request-scoped.

Cache writes currently use last-writer-wins semantics and there is no distributed lock. Avoid assuming conflict-free updates when concurrent requests modify the same server-side session; use a transactional store for strongly consistent business state.

## Current Limitations

- The synchronous `ICache` interface has no context, so `IOTimeout` cannot forcibly interrupt an underlying cache call.
- Only version 3 session payloads are supported. Older binaries cannot read them, so drain old sessions or deploy compatible versions during a rolling upgrade.
- There is no distributed lock, session conflict detection or metrics hook for failed commits.
- `core/caching.MemoryCache` is process-local and is not suitable for a multi-instance production deployment.
- Authentication, authorization, login flows and user identity validation belong to modules such as `security`, not to this package.

## Documentation

- [API reference](https://pkg.go.dev/github.com/go-netcore/session)
- [Guide](https://doc.go-netcore.net/en/session)
- [Source repository](https://github.com/go-netcore/session)

## License

This project is licensed under the [Apache License 2.0](LICENSE).
