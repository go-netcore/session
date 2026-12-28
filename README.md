# GO-NETCORE 服务端会话中间件

[![Go Reference](https://pkg.go.dev/badge/github.com/go-netcore/session.svg)](https://pkg.go.dev/github.com/go-netcore/session)
[![Go 1.21+](https://img.shields.io/badge/Go-1.21%2B-00ADD8?logo=go&style=flat-square)](https://go.dev/dl/)
[![Apache-2.0 License](https://img.shields.io/badge/license-Apache--2.0-blue.svg?style=flat-square)](LICENSE)
[![Latest Tag](https://img.shields.io/github/v/tag/go-netcore/session.svg?style=flat-square)](https://github.com/go-netcore/session/tags)

<div align="left">

中文 | [English](README_EN.md)

</div>

`session` 为 GO-NETCORE HTTP 管线提供服务端会话中间件。浏览器只保存密码学随机会话 key，会话内容、服务端标识和创建时间保存在 `caching.ICache` 中。模块同时支持滑动空闲过期、不可续期的绝对过期和登录后的会话 key 轮换。

本模块负责会话加载、建立、提交、Cookie 写入和轮换，不提供 HTTP 服务器、协议解析、用户认证或授权。会话缓存必须由宿主注册；`core/caching` 的内存缓存只适合单实例部署。

会话工厂和中间件属于模块内部实现；`AddSession` 不注册公开的 `ISessionFactory`（`abs/http/session` 包），应用不能通过依赖注入替换会话工厂。共享缓存、持久化或存储扩展应通过 `caching.ICache` 与 `Options` 完成。

## 使用要求

- Go 1.21 或更高版本。
- `github.com/go-netcore/abs v1.0.9` 或兼容版本。
- `github.com/go-netcore/core v1.0.8` 或兼容版本。
- `github.com/go-netcore/ginject v1.0.8` 或兼容版本。
- `github.com/go-netcore/http v1.0.7` 或兼容版本。
- `github.com/go-netcore/logging v1.0.6` 或兼容版本。
- `github.com/go-netcore/options v1.0.9` 或兼容版本。
- 依赖注入容器中必须提供 `caching.ICache` 实现。
- 会话中间件由模块内部实现，使用 `github.com/go-netcore/logging` 泛型日志器记录日志；`ghost` 宿主会自动注册该日志器，独立宿主未注入时由中间件构造默认日志器。

## 安装

```bash
go get github.com/go-netcore/session@latest
```

## 快速开始

下面的程序注册会话服务，将中间件加入 HTTP 管线并完成构建；它不会监听端口：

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

输出：

```text
session pipeline ready: true
```

本示例使用内存缓存演示服务注册。多实例部署必须改用所有实例共享、线程安全的 `ICache` 实现。

## 会话模型

- Cookie 只保存 32 字节密码学随机数经无填充 base64url 编码后的 key。
- 服务端载荷使用格式版本 3，包含 16 字节随机会话标识、创建时间和会话条目。
- `IdleTimeout` 作为缓存条目的滑动过期时间；每次成功提交都会刷新空闲期限，未修改的既有会话通过 `Refresh` 刷新。读取本身是否刷新由 `ICache` 实现决定，`core/caching.MemoryCache.Get` 会刷新滑动期限。
- `AbsoluteTimeout` 依据服务端保存的创建时间判定，后续请求不能延长绝对期限。
- 被修改的新会话在响应开始前提交载荷，提交成功后才发送 Cookie；从未修改的新会话不写入缓存，也不发送 Cookie。已有会话不重新发送 Cookie，且响应会写入禁止缓存的响应头。
- 绝对过期会在提交流程中返回错误；中间件将其视为预期过期，不发送 Cookie，也不记录 ERROR。
- 已有会话，以及在响应开始前已经建立的新会话，在响应开始后仍可修改，修改会在请求完成时统一提交且不会重新发送 Cookie；尚未建立的新会话在响应开始后写入会 panic。
- 中间件提交 `ISessionFeature` 中的当前会话。响应开始前将当前会话替换为 `nil` 会撤销待发送的新会话 Cookie 并跳过提交，但不会删除已有服务端会话；非 `nil` 替换应保持原会话的服务端 key/存储身份，并在支持 `SetRotationHandler` 时由中间件重新绑定轮换处理器。响应开始后替换不会改变已经发出的 Cookie。
- 畸形 Cookie 不会被接受并会建立新会话；多个有效同名 Cookie 视为无效并轮换为新会话。
- `ICache.Get` 返回 nil/空值或载荷无法解码时会视为无效会话；在已知旧 key 时删除旧条目并建立新会话。
- `ICache.Get` 发生 panic 时按缓存故障处理，保留浏览器现有 Cookie 并记录加载失败。由于 `ICache` 没有错误返回值，缓存实现自行吞掉错误并返回 nil 时无法与未命中区分，会按无效会话轮换。

## 配置

默认 Cookie 名称为 `.GoNetCore.Session`，`Path=/`、`HttpOnly=true`、`IsEssential=true`、`SameSite=Lax`、`SecurePolicy=Always`（始终输出 `Secure`）。会话 Cookie 不设置 `MaxAge` 或 `Expires`，浏览器保留期限与服务端空闲/绝对期限相互独立。`MaxAge` 只影响浏览器保留 Cookie 的时间，不能替代服务端 `IdleTimeout` 或 `AbsoluteTimeout`，也不应被设置为其中任意一个超时值。

- `Cookies()` 控制 Cookie 名称、路径、域、`IsEssential`、`MaxAge`、`SecurePolicy`、SameSite 和 HttpOnly 等属性。
- `Secure()` 保留兼容语义：`Set(true)` 映射为 `Always`，`Set(false)` 映射为 `NonePolicy`；需要跟随请求协议时使用 `SecurePolicy().Set(cookie.SameAsRequest)`。
- `IdleTimeout()` 默认 20 分钟，用于服务端滑动空闲过期。
- `IOTimeout()` 默认 1 秒，必须大于 0 且不超过 2 秒。
- `AbsoluteTimeout()` 默认 12 小时，用于不可续期的绝对过期。
- 默认 Cookie 构建器禁止设置 `Expiration()`（赋值会 panic）；会话有效期由服务端超时控制。若通过 `Cookies().Set(...)` 替换为自定义 `ICookieBuilder`，其 `Expiration` 行为由该实现决定。

`IOTimeout` 限制一次底层缓存加载、写入、刷新或删除调用最多占用请求 worker 的时间；它不会强制终止已经进入 `ICache` 的同步调用。缓存实现若永久阻塞，请求会按时返回，但底层调用仍可能继续运行。

## 生命周期

1. 先注册 `caching.ICache` 等依赖，再调用 `AddSession`。
2. 在构建管线前调用 `UseSession`，中间件会为每个请求安装 `ISessionFeature`。
3. 中间件在调用处理器前同步加载并验证既有会话，等待受 `IOTimeout` 限制；会话缺失或损坏时轮换为新会话，`ICache.Get` panic 时按缓存故障保留现有 Cookie。
4. 被修改的新会话在响应开始前提交载荷，提交成功后才写入 Cookie；从未修改的新会话不会持久化，也不会发送 Cookie。已有会话在处理器完成后提交修改，未修改时通过 `Refresh` 刷新空闲期限。提交时达到绝对期限会移除缓存载荷，并作为预期过期处理，不发送 Cookie。
5. 响应已经开始后不能建立尚未建立的新会话或轮换 key；对尚未建立的新会话写入会 panic。既有会话以及响应开始前已建立的新会话仍可在响应开始后修改，修改会在请求完成时提交；流式响应不应依赖响应中途的持久化时序。

登录成功、权限提升或敏感操作前应调用 `Rotate`：

```go
if err := session.Rotate(ctx); err != nil {
	return err
}
```

`Rotate` 会生成新的服务端 key 和新的会话标识，保留会话内容并更新响应 Cookie；调用时请求已取消、响应已经开始、会话已过期或不可用、实现不支持轮换或缓存操作失败时返回错误，context 为 nil 时 panic。`Rotate` 不是线程安全的，同一会话实例上不得并发调用 `Rotate`，也不得与提交操作并发执行。

## 安全

- 默认 `SecurePolicy=Always`；只有本地明文 HTTP 开发环境才应改为 `NonePolicy`，并通过可信 TLS 网关对外提供服务。
- `HttpOnly` 和 `SameSite=Lax` 默认启用，降低脚本读取和跨站请求风险。
- 会话 key 和会话标识均来自 `crypto/rand`，不使用时间戳、进程号或递增序号。
- 登录后必须轮换会话 key，以降低会话固定攻击风险。
- 不要把密码、令牌等不必要的敏感数据放入会话；会话条目按应用写入的原始字节存入缓存。
- 多实例必须共享缓存，并确保缓存后端自身具备访问控制、持久性和故障恢复能力。

## 并发与一致性

`Options` 应在管线开始接收请求前完成配置，解析后的值应按只读使用。`ISession` 属于单个请求，不应跨请求复用；其内部状态访问有同步保护，但 `Rotate` 与提交属于多步操作，不是线程安全的，调用方必须在请求内串行执行并等待完成。替换请求会话引用也应与提交、轮换串行执行，并在响应开始前完成，否则无法更改已经发出的 Cookie。响应建立和 Feature 生命周期仍是请求级的。

当前缓存写入采用最后写入者获胜语义，没有分布式锁。多个并发请求同时修改同一服务端会话时，应尽量避免无冲突假设；需要强一致业务状态时应使用独立的事务存储。

## 当前限制

- `ICache` 同步接口没有 context，`IOTimeout` 到期后无法强制中断底层缓存操作。
- 会话载荷只支持版本 3；旧二进制不能读取新载荷，滚动部署前应排空旧会话或使用兼容版本。
- 空闲过期语义依赖 `ICache` 对 `SlidingExpiration` 和 `Refresh` 的支持；不支持这些能力的第三方缓存无法保证自动续期。
- 会话键最大 65,535 字节，单个值最大 16 MiB，条目数最多 65,535，编码载荷最大 32 MiB；超限写入会 panic，超限载荷编码或解码会返回错误。
- 不提供分布式锁、会话并发冲突检测或提交失败指标钩子。
- `ISession` 不暴露服务端 key；替换为使用不同 key 或存储的实现时，该实现必须自行维护持久化身份，否则中间件 Cookie 仍绑定原 key。
- `core/caching.MemoryCache` 不跨进程共享，不适合多实例生产部署。
- 模块不包含认证、授权、登录流程或用户身份校验，这些能力由 `security` 等模块提供。

## 文档

- [API 参考](https://pkg.go.dev/github.com/go-netcore/session)
- [指南](https://doc.go-netcore.net/cn/session)
- [源码仓库](https://github.com/go-netcore/session)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
