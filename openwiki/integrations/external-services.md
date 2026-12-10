---
type: integration
title: 外部服务
description: Altcha 工作量证明集成及其密钥派生、默认禁用（可选开启 ipapi.co）的 IP 地域解析与本地离线库替换缝，以及只暴露配置却从不用于发送的 VAPID 设置。
tags: [integration, altcha, geolocation, vapid, external-apis]
sources:
  - id: openwiki-source-a8910515ddd14810ad43f5c1
    resource: repo://internal/config/config.go
  - id: openwiki-source-c71d9937fb8fe9a87857856e
    resource: repo://internal/handler/feedback.go
  - id: openwiki-source-d96aab034efe83a94d9977ae
    resource: repo://internal/handler/friendlinks.go
  - id: openwiki-source-7e5389f01ee56b40448faee1
    resource: repo://internal/handler/notifications.go
  - id: openwiki-source-4b6649913d9eb04add9a5c21
    resource: repo://internal/handler/oauth.go
  - id: openwiki-source-5892c79bee89b56ec4322f3f
    resource: repo://internal/handler/reports.go
  - id: openwiki-source-9d45be1491b0521011ea6e6a
    resource: repo://internal/ipregion/client.go
  - id: openwiki-source-ab5c4b1bca556999a73341b0
    resource: repo://internal/model/authfactors.go
  - id: openwiki-source-ebbcecfb3e8c07ba5e940ccd
    resource: repo://internal/server/register_routes.go
  - id: openwiki-source-abb86f32cd0103731f45dfe9
    resource: repo://internal/service/altcha_compat_test.go
  - id: openwiki-source-f7acf9d278285ec2e6b81113
    resource: repo://internal/service/auth_service.go
  - id: openwiki-source-1994cba008c20be8b9db7693
    resource: repo://internal/service/login.go
  - id: openwiki-source-da44a950f6747f4662d4d376
    resource: repo://internal/service/oauth.go
  - id: openwiki-source-3f2309f0c3b4e4f8068472e9
    resource: repo://internal/service/register.go
generated: { by: "workbuddy", at: "2026-12-09T18:10:14.457Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-09T18:10:14.457Z
---

# 外部服务

代码中可见四个外部集成：Altcha 工作量证明校验、双数据源的 IP 地域查询（aliyun 云市场 API 与 czdb 离线库）、QQ 互联 OAuth 预留，以及 VAPID Web Push 配置。前两者会发起网络请求（IP 地域默认关闭），QQ 预留恒 501，VAPID 只是配置加一个公钥端点。

## Altcha 工作量证明

Altcha 是全站人机验证机制，使用 `github.com/altcha-org/altcha-lib-go/v2` 实现。接入点分三类：

- **认证域**（`service.AuthService` 内部校验）：注册、登录、密码重置、邮箱重发、邮箱变更请求；
- **匿名可达的内容提交**：友链申请（`POST /friend-links/apply`，`OptionalAuth`）；
- **登录用户的高广播面写入**：反馈提交（`FBK0014`）、举报提交（`RPT0007`）。2026-11 曾补入三个会触发追更邮件广播的创作者剧集写路由（`EPS0040`-`EPS0042`），但 ADR-027 已将其移除：`handler.Episodes` 的 `VerifyAltcha` 字段与 `NewEpisodes` 的验证器参数被删除，三条路由不再读取 `altcha`，旧码成为永久空洞；追更滥用面改由 `emailNotifyCooldown`（同剧集/集号/事件 1 小时去重）与全局限流约束。

后两类的校验不在中间件里，而是由 `register_routes.go` 把 `svc.VerifyAltcha` 注入 `NewFeedback`、`NewReports`、`NewFriendLinks` 三个容器（字段 `VerifyAltcha`），在业务校验序列中自行调用；未注入即拒绝（fail-closed），错误码按域区分但消息统一为「验证码错误或已过期」。

挑战生成使用固定参数（ADR-026）：

- 算法 `Argon2id`（`DeriveKeyArgon2id`）；
- cost `1`；
- `memoryCost` `16384`（KiB，即 16 MiB）；
- `parallelism` `1`；
- 密钥长度 32；
- `counter = 0` 的确定性派生（取代旧版的 `keyPrefix "00"` 前缀挖矿，求解恰好 1 次 KDF）；
- 五分钟过期。

校验流程：

1. 如果配置了 `DEV_API_TOKEN` 且请求的 `x-dev-token` 头完全匹配，立即通过。该绕过用于开发与测试。
2. 否则把 base64 payload 解码为 challenge/solution。
3. 按 `challenge.parameters.algorithm` 选 KDF 校验 solution：`Argon2id` 用 `DeriveKeyArgon2id`，其余落 SHA 分支（保留给过渡期 ≤5 分钟的旧挑战；未知算法由官方库以 "unsupported SHA algorithm" 失败，即 fail-closed）。

**`memoryCost` 与 `parallelism` 必须显式下发，这是这块最容易踩的坑**：altcha-lib-go 的缺省是 64 MiB，而前端 widget 的缺省是 16 MiB，两端靠默认值就会 KDF 参数错位、验证恒失败且看不出原因（挑战本身合法、签名也对）。测试因此锁定了 JSON 里必须出现 `"memoryCost":16384` 与 `"parallelism":1`。历史参数是 SHA-256 + cost 10000 + `keyPrefix "00"`，其期望工作量约等于 256 × 1 万轮哈希。

HMAC 密钥在设置 `ALTCHA_HMAC_KEY` 时使用它，否则使用 `"altcha-" + JWT_SECRET` 的 hex SHA-256。派生规则固定；修改会让变更前签发的挑战失效，不过它们五分钟就过期。

挑战签名的 canonical JSON 形态与部分前端实现不同，但后端只校验自己生成的挑战，因此不影响运行。

失败返回 400 与固定消息“验证码错误或已过期”（认证域另有 `AUT`/`DEV` 系列码）。所有入口共用认证服务的同一套 `VerifyAltcha` 实现；独立的 `/api/admin/login` 及其辅助函数已随 ADR-012 删除。

## IP 地域查询（默认禁用，ADR-017/ADR-018）

`ipregion` 把客户端 IP 解析为可读地域，用于登录历史与新设备邮件展示。按数据出境合规要求，该能力**默认禁用**（ADR-017）：

- 默认装配走 `ipregion.NewDisabled()`：本地地址 `127.0.0.1`、`::1`、`::ffff:127.0.0.1` 仍返回 `本地`，其余 IP 一律返回 `未知`，**不发任何网络请求**。登录、注册、Passkey 登录与 2FA 登录不再把客户端 IP 发给第三方。
- 仅当 `cfg.Security.IPRegionEnabled` 为 true 时，`register_routes.go` 才用 `ipregion.NewConfiguredClient` 按 `[security].ip_region_provider` 装配双数据源（ADR-018）。
- `cmd/server/main.go` 启动时打印开关状态：开启时打 `[SECURITY WARN]` 并注明首选数据源。

### 双数据源与自动兜底（ADR-018）

- **aliyun（默认首选）**：阿里云云市场纯真 IP 地域 API（`cz88geo.market.alicloudapi.com/search/ip/geo`，cmapi00053387），鉴权 `Authorization: APPCODE <code>`（`[security].ip_region_appcode` / `IP_REGION_APPCODE`），5 秒超时。取响应 `data` 的 country/province/city/districts 四字段用 ` · ` 连接（缺失与字面「未知」的区县跳过），区县级精度、按量计费、依赖外呼。
- **czdb**：纯真离线库（`github.com/tagphi/czdb-search-golang`，MEMORY 模式）。`ip_region_czdb_path_v4`/`ip_region_czdb_path_v6` 分别指定 IPv4/IPv6 的 .czdb 库文件路径，`ip_region_czdb_key` 两库共用。本地查询**无网络外呼**，查询按 IP 协议路由到对应库；MEMORY 模式构造期预热全量入内存后即释放文件句柄，之后查询为纯内存读、可安全并发。库文件损坏/密钥错误/协议放反时构造报错（调用方记告警并继续其它数据源）；仅配一个协议的库时另一协议 IP 记 `未知`。更新库文件后需重启生效（不做热更新）。
- **自动兜底**：`NewConfiguredClient` 把两个数据源用 `WithFallback` 串起来：首选返回「未知」（外呼失败/未命中）时改走另一数据源；任一未配置则退化为单源；两个都不可用时返回 nil，调用方保持 `NewDisabled` 并告警。
- **输出统一**为 `country · province · city · districts` 风格。czdb 官方库实测输出为 `国家–省–市[–区]<TAB>归属描述`（– 为 en-dash）：`formatCzdb` 取首个 tab 段按 – 拆段、丢弃归属描述；同时兼容 tab 分隔列形态（geo mapping 列，取前 4 列非空）。区分启发式：首段含 – 或 tab 段不足 3 列按单行形态处理。

`service/handler/API` 契约零变化：`LastLoginRegion` 仍是 ` · ` 拼接字符串。真实数据源冒烟测试在 `internal/ipregion/local_smoke_test.go`（环境变量门控，默认跳过）。

开启时的缓存行为不变：`hashicorp/golang-lru`，最多 1000 条，TTL 24 小时。过期在读取时检查；过期条目会被移除并重新请求。LRU 上限意味着流量 IP 很分散时可能提前淘汰热点条目。

查询是同步的：登录、注册、Passkey 登录与 2FA 登录都会在保存/签发会话前内联调用 `GetRegion`。因此显式开启后首选数据源响应慢时，缓存未命中的这些请求最多可能增加五秒。没有熔断或后台预取。

## QQ 互联 OAuth（预留，501）

`/api/auth/qq/*`（`status`/`start`/`callback`）是外部身份提供方的预留路由。`OAuthConfig`（`[oauth]` 的 `qq_app_id`/`qq_app_key` 或 `QQ_APPID`/`QQ_APPKEY`）配置齐全时 provider 视为启用，但当前后端实现仍返回 501「QQ 登录尚未开放」，待接入 SDK。`GET /api/auth/qq/status` 返回 `{"enabled": <bool>}` 供前端探测。`externalidentities` 集合已建好（`(provider, openid)` 唯一索引，provider 预留 `"qq"`），上线前不会有数据；注册路径已为「OAuth 绑定、无邮箱」的外部身份预留分支，这正是 ADR-020 把 `users.email` 改为可选字段（缺字段 + 稀疏唯一索引）的直接动机：外部登录发号的用户没有邮箱，非稀疏的唯一索引会让第二个无邮箱用户必然撞唯一约束。

501 响应保持 `{"message": "QQ 登录尚未开放"}` 裸形态，**不**带错误信封的 `error`/`ref`/`status` 字段；这是错误码契约明列的例外（业务性"未开放"），Swagger 注解虽统一引用 `errors.ErrorBody`，本端点的实际响应仍按例外处理。

## VAPID 与 Web Push

`VAPIDConfig` 持有 `PublicKey`、`PrivateKey` 与 `Subject`，由 `[vapid]` ini 段或 `VAPID_PUBLIC_KEY`、`VAPID_PRIVATE_KEY`、`VAPID_SUBJECT` 填充。

- `GET /notifications/vapid-public-key` 公开，只有当公钥与私钥都配置时才返回 `{"publicKey": "<key>"}`，否则为 `null`。这样前端不会在缺少私钥、无法真正推送时误以为 Web Push 可用。
- 推送订阅文档存储 endpoint 与密钥，由通知域管理。
- 私钥与 subject 没有被任何发送器使用。

Web Push 投递尚未实现：每个领域的 `sendPushToUser` 辅助函数都是显式空实现。配置 VAPID 目前只允许客户端创建会被存储、之后可删除的订阅，而不会真正使用。

## 翻译提供方

翻译域也会调用外部服务：配置时用 Azure Translator，然后 MyMemory，再并行 Google 与 Bing。这些提供方及回退记录在工具页面的翻译 API 部分，不在此处展开。

## 运维注意点

- Altcha 与地域数据源失败都是降级而非崩溃：验证码失败会阻止请求，地域失败回退 `未知`（aliyun 失败时由 czdb 兜底，反之亦然）。
- IP 地域解析默认关闭，认证路径少一个外部故障点；`LastLoginRegion` 与新设备提醒邮件的地域一行显示 `未知`（本就是外呼失败的兜底值），响应字段不变。
- 显式开启后：aliyun API 按量计费且无重试/退避（`http.DefaultClient` 加每请求 5 秒上下文超时）；czdb 免费无外呼但库文件需人工定期更新，忘记维护则数据陈旧。
- 两个集成都通过可注入函数测试（邮件用 `SetSendMail`，ipregion 用 `NewClient(fetch)`/`NewAliyunClient`/`NewCzdbClient` 与 `NewDisabled()`），因此单元测试不需要网络。

## 相关阅读

- [错误信封与错误码契约](../api/error-envelope.md)：错误码契约及其 501/oauth 例外。
- [配置与环境变量](../architecture/configuration.md)：密钥与 VAPID 配置。
- [注册与登录流程](../auth/login-and-registration.md)：验证码与地域查询所在位置。
- [通知与实时推送](../api/notifications-and-realtime.md)：推送订阅及其当前空发送器。
