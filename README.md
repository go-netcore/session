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

## 使用要求

- Go 1.21 或更高版本。
- `github.com/go-netcore/abs v1.0.4` 或兼容版本。
- `github.com/go-netcore/core v1.0.4` 或兼容版本。
- `github.com/go-netcore/ginject v1.0.3` 或兼容版本。
- `github.com/go-netcore/http v1.0.2` 或兼容版本。
- `github.com/go-netcore/options v1.0.4` 或兼容版本。
- 依赖注入容器中必须存在 `caching.ICache` 和 `logging.ILogger` 实现。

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

输出：

```text
session pipeline ready: true
```

本示例使用内存缓存演示服务注册。多实例部署必须改用所有实例共享、线程安全的 `ICache` 实现。

## 会话模型

- Cookie 只保存 32 字节密码学随机数经无填充 base64url 编码后的 key。
- 服务端载荷使用格式版本 3，包含 16 字节随机会话标识、创建时间和会话条目。
- `IdleTimeout` 映射为缓存滑动过期；每次有效加载或提交会刷新空闲期限。
- `AbsoluteTimeout` 依据服务端保存的创建时间判定，后续请求不能延长绝对期限。
- 新会话只有在建立或修改成功后才发送 Cookie；已有会话的响应写入禁止缓存头。
- 已有会话在响应开始后仍可修改，修改会在请求完成时统一提交，不会重新发送 Cookie。
- 畸形 Cookie 会安全地建立新会话；同名重复 Cookie 不会被接受。
- 缓存加载失败时保留浏览器现有 Cookie，避免把临时故障误判为用户退出登录。

## 配置

默认 Cookie 名称为 `.GoNetCore.Session`，`Path=/`、`HttpOnly=true`、`SameSite=Lax`、`Secure=true`。会话 Cookie 不设置 `MaxAge` 或 `Expires`，浏览器保留期限与服务端空闲/绝对期限相互独立。`MaxAge` 只影响浏览器保留 Cookie 的时间，不能替代服务端 `IdleTimeout` 或 `AbsoluteTimeout`，也不应被设置为其中任意一个超时值。

- `Cookies()` 控制 Cookie 名称、路径、域、Secure、SameSite 和 HttpOnly 等属性。
- `IdleTimeout()` 默认 20 分钟，用于服务端滑动空闲过期。
- `IOTimeout()` 默认 1 秒，必须大于 0 且不超过 2 秒。
- `AbsoluteTimeout()` 默认 12 小时，用于不可续期的绝对过期。
- Cookie 的 `Expiration` 不允许由会话中间件设置。

`IOTimeout` 限制一次缓存加载或提交最多占用请求 worker 的时间；它不会强制终止已经进入 `ICache` 的同步调用。缓存实现若永久阻塞，请求会按时返回，但底层调用仍可能继续运行。

## 生命周期

1. 先注册 `caching.ICache`、`logging.ILogger` 等依赖，再调用 `AddSession`。
2. 在构建管线前调用 `UseSession`，中间件会为每个请求安装 `ISessionFeature`。
3. 既有会话在首次访问时加载；加载等待受 `IOTimeout` 限制。
4. 新会话在响应开始前提交载荷，提交成功后才写入 Cookie；已有会话在处理器完成后提交修改并刷新空闲期限。
5. 响应已经开始后不能建立新会话或轮换 key。既有会话仍可在响应开始后修改，修改会在请求完成时提交；流式响应不应依赖响应中途的持久化时序。

登录成功、权限提升或敏感操作前应调用 `Rotate`：

```go
if err := session.Rotate(ctx); err != nil {
	return err
}
```

`Rotate` 会更换服务端 key、保留会话内容并更新响应 Cookie；响应已经开始、会话不可用或实现不支持轮换时返回错误。

## 安全

- 默认 `Secure=true`；只有本地明文 HTTP 开发环境才应显式关闭，并通过可信 TLS 网关对外提供服务。
- `HttpOnly` 和 `SameSite=Lax` 默认启用，降低脚本读取和跨站请求风险。
- 会话 key 和会话标识均来自 `crypto/rand`，不使用时间戳、进程号或递增序号。
- 登录后必须轮换会话 key，以降低会话固定攻击风险。
- 不要把密码、令牌等不必要的敏感数据放入会话；会话条目按应用写入的原始字节存入缓存。
- 多实例必须共享缓存，并确保缓存后端自身具备访问控制、持久性和故障恢复能力。

## 并发与一致性

`Options` 应在管线开始接收请求前完成配置，解析后的值应按只读使用。`ISession` 属于单个请求，不应跨请求复用；其方法内部有同步保护，但响应建立和 Feature 生命周期仍是请求级的。

当前缓存写入采用最后写入者获胜语义，没有分布式锁。多个并发请求同时修改同一服务端会话时，应尽量避免无冲突假设；需要强一致业务状态时应使用独立的事务存储。

## 当前限制

- `ICache` 同步接口没有 context，`IOTimeout` 到期后无法强制中断底层缓存操作。
- 会话载荷只支持版本 3；旧二进制不能读取新载荷，滚动部署前应排空旧会话或使用兼容版本。
- 不提供分布式锁、会话并发冲突检测或提交失败指标钩子。
- `core/caching.MemoryCache` 不跨进程共享，不适合多实例生产部署。
- 模块不包含认证、授权、登录流程或用户身份校验，这些能力由 `security` 等模块提供。

## 文档

- [API 参考](https://pkg.go.dev/github.com/go-netcore/session)
- [指南](https://doc.go-netcore.net/cn/session)
- [源码仓库](https://github.com/go-netcore/session)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
