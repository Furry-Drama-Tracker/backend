---
type: guide
title: 快速开始
description: neo-server 是什么、最短的构建与运行路径、无法启动时缺失的配置、认证排障入口 make diag，以及按任务查阅后续页面。
tags: [quickstart, setup, navigation]
sources:
  - id: openwiki-source-4d1d392666be6dfdd7a91a2e
    resource: repo://.github/workflows/release.yml
  - id: openwiki-source-0f6ed11169bd8e6b34b44280
    resource: repo://cmd/server/main.go
  - id: openwiki-source-85047375915a57a29b05d0cd
    resource: repo://cmd/useradmin/main.go
  - id: openwiki-source-6ca2ae0d44448102cf549f8a
    resource: repo://internal/code/store.go
  - id: openwiki-source-a8910515ddd14810ad43f5c1
    resource: repo://internal/config/config.go
  - id: openwiki-source-da21c4a01f369bb3503d0dfb
    resource: repo://internal/handler/csrf.go
  - id: openwiki-source-c71d9937fb8fe9a87857856e
    resource: repo://internal/handler/feedback.go
  - id: openwiki-source-7e5389f01ee56b40448faee1
    resource: repo://internal/handler/notifications.go
  - id: openwiki-source-5892c79bee89b56ec4322f3f
    resource: repo://internal/handler/reports.go
  - id: openwiki-source-a759557a449edc99daccb392
    resource: repo://internal/middleware/auth.go
  - id: openwiki-source-7106c8455bb73d12832c8523
    resource: repo://internal/server/app.go
  - id: openwiki-source-a8fb1ba11cf3dbe31498bcae
    resource: repo://internal/server/integration_test.go
  - id: openwiki-source-1994cba008c20be8b9db7693
    resource: repo://internal/service/login.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
generated: { by: "workbuddy", at: "2026-12-01T17:27:15.090Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-01T17:27:15.090Z
---

# 快速开始

neo-server 是兽剧聚合平台的 Go/Gin 后端，用于聚合与追踪兽剧内容。它是单一 HTTP 服务，后端使用 MongoDB；前端 React 应用位于另一个仓库，通过 `/api` 调用并依赖既有响应契约。

## 前置条件

- Go 1.26 或更高版本。
- 可访问的 MongoDB。
- 至少 32 字符的 `JWT_SECRET` 与 `MONGO_URI`。缺少任一或 secret 过短时进程立即退出。设置了 `ENCRYPTION_KEY` 时它也至少要有 32 字符。
- 可写的上传目录（默认 `./uploads`，启动时会自动创建；失败只告警）。

## 构建与运行

```bash
cd backend
make build
./bin/furry-drama-be-neo
```

发布构建用 `make release`（`-trimpath -ldflags "-s -w"`），需要初始超管时用 `make seed`，认证排障用 `make diag ARGS="-user=<邮箱|ObjectID> -days=7"`（只读，输出会话墓碑 + 认证事件时间线）。用户救砖走第四个入口 `cmd/useradmin`（无 make 目标）：`go run ./cmd/useradmin <命令>`——`clear-2fa`（管理员丢失 2FA 设备）、`unlock`、`set-role`、`reset-password`、`rename`、`revoke-sessions` 等，破坏性命令需 `--yes`。

开发时创建 `backend/.env`，至少包含：

```
JWT_SECRET=replace-with-at-least-32-random-characters
MONGO_URI=mongodb://127.0.0.1:27017/furry_drama_tracker
NODE_ENV=development
```

`.env` 会从工作目录自动加载。真实环境变量覆盖它，两者都覆盖 ini 文件。默认监听 `tcp:127.0.0.1:5000`（仅回环；对外访问经反代并按 `deploy/nginx.conf.example` 覆盖写入代理标头，勿绑 `0.0.0.0` 直曝公网）；Unix socket 使用 `--listen=unix:/run/furry-drama-be-neo.sock`，生产配置使用 `--config=/path/to/backend.ini`。

## 验证

- MongoDB 可访问时 `GET /api/health` 返回 `status: ok`，否则 503。
- `GET /api/csrf-token` 设置 CSRF cookie；非 GET 请求需要匹配的 `X-XSRF-TOKEN` 头。
- `GET /api/docs` 仅在开发环境提供 Swagger UI。

## 测试

```bash
cd backend
go test ./...    # 单元与集成测试；集成测试需要 127.0.0.1:27017 上的 mongod
go vet ./...
```

`go test ./...` 是行为回归闸门。CI（`.github/workflows/release.yml`）的 `test` job 先跑 `go vet` + `go test -count=1`（mongod 由 `mongo:8` service 容器提供），构建 job 通过 `needs: test` 依赖它——因此推送到 main 的 8 目标交叉构建与滚动 Release 只从通过测试的代码产生。

## 接下来读什么

| 如果你需要…… | 阅读 |
|---|---|
| 理解包布局与依赖注入 | [架构总览](architecture/overview.md) |
| 跟踪请求经过中间件、CSRF 与限流 | [请求生命周期与中间件管线](architecture/request-lifecycle.md) |
| 处理 4xx/5xx 错误响应、错误码或排障参考号 | [错误信封与错误码契约](api/error-envelope.md) |
| 配置或部署服务 | [配置与环境变量](architecture/configuration.md) 与 [部署与运行时](operations/deployment-and-runtime.md) |
| 处理 MongoDB 集合、索引或迁移 | [持久化与数据模型](architecture/persistence-and-data-model.md) |
| 修改登录、刷新或鉴权行为 | [注册与登录流程](auth/login-and-registration.md)、[会话与令牌生命周期](auth/session-and-token-lifecycle.md)、[鉴权中间件与角色](auth/middleware-and-authorization.md) |
| 修改密码、2FA、Passkey、用户名改名、邮箱或账号注销 | [账号安全能力](auth/account-security.md) |
| 新增或修改内容、内容库或管理端点 | [内容目录 API](api/content-catalog.md)、[管理与审核 API](api/administration-and-moderation.md) |
| 处理 CMS、主题（单壁纸槽）或创作者主页 | [CMS 与站点内容 API](api/cms-and-site-content.md) |
| 处理通知、SSE 或推送 | [通知与实时推送](api/notifications-and-realtime.md) |
| 处理上传、RSS、翻译、备份、用户名改名端点或分页 | [工具与上传 API](api/utilities-and-uploads.md) |
| 排查邮件投递 | [邮件发送](integrations/email-delivery.md) |
| 理解 Altcha、IP 地域数据源、QQ 预留或 VAPID | [外部服务](integrations/external-services.md) |
| 调查日志、计数或后台任务 | [可观测性与后台任务](operations/observability-and-background-jobs.md) |
| 编写或运行测试 | [测试策略](quality/testing.md) |
| 避免破坏兼容契约 | [约定与有意保留的怪癖](quality/conventions-and-gotchas.md) |

## 首先要知道的事

- 每个领域路由只挂载在 `/api` 下（单前缀，v1 镜像已移除）；端点限流只匹配 `/api/<mount>`，全局限流覆盖所有 `/api/*`。
- 管理员与普通用户共用 `/api/auth/login`；登录标识符支持用户名（折叠小写）与邮箱；登录后由 `GET /api/admin/verify` 校验后台权限，没有独立的 `/api/admin/login`。
- **角色化 2FA**：普通用户禁开 2FA，admin/superadmin 强制开启且不可自行关闭——未开启时非 GET 写操作被 force2FASetup 门禁拦截（403 + `force2FASetup`）；管理员丢失验证器用 `cmd/useradmin clear-2fa` 带外恢复。2026-11 起 `POST /api/2fa/enable` 额外要求请求体携带 `currentPassword`（密码再认证），并已纳入 2FA 限流桶。
- **新设备不再拦截登录**（2026-11 重构）：登录成功后只发提醒邮件，"已知设备"由 `fdt-device` cookie ↔ 会话 `deviceTokenHash` 判定；User-Agent 仅作展示。
- **登录/2FA 失败配额前置占用**（2026-11 ADR-022）：失败名额在密码/第二因素猜测前经 `TryIncLoginAttempts` 原子占用（并发猜测预算恒为锁定阈值，占不到名额直接拒绝且不执行 bcrypt）；正确密码签发 2FA 挑战也计入名额——反复只签发挑战不完成 2FA 会触发 30 分钟瞬态锁，正常单次登录成功即清除。凭证类限流键按请求体 `identifier` 绑定（login/login-2fa 的实际认证字段，email 仅旧客户端回退）。
- **错误排障口径（2026-11 契约）**：所有 4xx/5xx 响应体为 `{message, error, ref, status}`——拿用户报的错误码（如 `USR0007`）grep 源码直达唯一调用点，拿 `ref`（或响应头 `X-Ref-ID`）grep 服务日志定位请求；message 恒为纯文案，生产 5xx 掩码「服务器内部错误」。详见[错误信封与错误码契约](api/error-envelope.md)。
- **email 是可选字段**（ADR-020）：无邮箱用户（外部登录预留）的文档缺省该字段、API 输出 `""`；任何写路径不得写 `email:""`。
- 非 GET 请求需要 CSRF，419 表示 access 令牌过期。
- Refresh 令牌带随机 `jti` 轮换；2 分钟并发宽限期外的重用会吊销全部会话（`/auth/refresh` 有独立的 60 次/15 分钟限流，不与 2FA 桶共享）。带 `jti` 的 access 令牌也会在会话失效后立即被拒绝。用户报"掉登录"时用 `make diag` 查会话吊销原因与认证事件。
- IP 地域解析默认禁用（`IP_REGION_ENABLED`/`ip_region_enabled` 缺省 false，数据出境合规）：登录/注册不外呼，`LastLoginRegion` 记为「未知」；开启后按 `[security].ip_region_provider` 装配 aliyun 云市场 API 或 czdb 离线库并互相兜底（ADR-018）。代理标头信任策略由 `[server]` 的 `trust_proxy_headers`/`proxy_ip_headers`/`trusted_proxies` 配置装配。
- 索引创建、七项数据迁移（含 email 稀疏唯一 `email_unique_sparse_v1` 与 CBC→GCM 重加密 `fieldcrypto_gcm_v1`）与会话/通知/注销账号清理 cron 都在启动时执行，但失败只告警——包括 `fieldcrypto_gcm_v1` 的解密失败（服务仍会起来，2FA 使用时报 500，ADR-025 描述的「中断启动」并未实现）。调度用的是 `robfig/cron/v3` 墙钟 spec（注销清理在 6/12/18 点）。Web Push 发送仍是空实现。不要假设它们成功。
- 验证码（含 2FA 邮件 OTP 独立 store）、Passkey 仪式会话、限流计数、剧集缓存与 SSE 连接状态是进程本地的，多实例部署需要共享存储。
- **图标子域已删除**（2026-11 ADR-023）：`/api/icons` 全部端点、`IconsDir`/`ICONS_DIR`/`icons_dir` 配置、`internal/upload/svg.go` 与主题图标槽一并移除，主题只剩壁纸单槽；前端图标改用 Font Awesome。存量 `icons` 集合与 `uploads/icons/` 文件失去服务端读取/回收通道，需要时手工清理。
- **Altcha 覆盖到用户提交面**（2026-11）：除注册/登录/密码找回/友链申请外，反馈（`FBK0014`）、举报（`RPT0007`）与三条会触发追更邮件广播的创作者剧集写路由（`EPS0040`-`EPS0042`）也要求 `altcha` 载荷，缺失即 400；开发环境用 `x-dev-token` 绕过。反馈与举报另有同账号 24 小时内容判重（`FBK0015`/`RPT0008`，409）。
