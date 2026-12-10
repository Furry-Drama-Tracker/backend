---
type: quality
title: 测试策略
description: Go 单元与集成测试套件、MongoDB 依赖、两种应用夹具模式、带 CSRF 与 cookie 的 HTTP 辅助工具、认证与加密/调度/判重链路的覆盖变化，以及仍存在的缺口。
tags: [testing, go-test, integration, mongodb, regression]
sources:
  - id: openwiki-source-4d1d392666be6dfdd7a91a2e
    resource: repo://.github/workflows/release.yml
  - id: openwiki-source-193053215eb2d471ac4f675e
    resource: repo://docs/contributing.md
  - id: openwiki-source-3a913f0617ce5050cec34673
    resource: repo://internal/auth/fieldcrypto_test.go
  - id: openwiki-source-4a0edaf4fbb77bba219eb9d5
    resource: repo://internal/auth/parseuseragent_test.go
  - id: openwiki-source-683ec95640fec4fac3057bec
    resource: repo://internal/cron/cron_test.go
  - id: openwiki-source-05413cbb20b3f13e4a67bc5a
    resource: repo://internal/errors/apperror_test.go
  - id: openwiki-source-605d1503b82e25824739c4d3
    resource: repo://internal/handler/episodes_test.go
  - id: openwiki-source-6ed7a32190c94c2442206da4
    resource: repo://internal/handler/feedback_dedup_test.go
  - id: openwiki-source-e6c7522152e60d391a17f718
    resource: repo://internal/indexes/indexes_test.go
  - id: openwiki-source-8c6f0713dcc0fe3d8c1f685f
    resource: repo://internal/ipregion/client_test.go
  - id: openwiki-source-53c1ec7850e6cfa263e4f451
    resource: repo://internal/ipregion/local_smoke_test.go
  - id: openwiki-source-c7ecdff94f5112a400a92cb2
    resource: repo://internal/middleware/csrf_test.go
  - id: openwiki-source-a5ee09c1401361b766b6b860
    resource: repo://internal/middleware/middleware_test.go
  - id: openwiki-source-79b990e4802d50aa1790ca3a
    resource: repo://internal/middleware/ratelimit_test.go
  - id: openwiki-source-fce8bcc8408620f767d87b7a
    resource: repo://internal/migrate/migrate_test.go
  - id: openwiki-source-68427c90d83d93d90b330034
    resource: repo://internal/server/auth_security_regression_test.go
  - id: openwiki-source-a8fb1ba11cf3dbe31498bcae
    resource: repo://internal/server/integration_test.go
  - id: openwiki-source-8682e2d422d5e5bad0113559
    resource: repo://internal/server/loginname_passkey_test.go
  - id: openwiki-source-6070436ccd2d188f29f21465
    resource: repo://internal/server/series_test.go
  - id: openwiki-source-abb86f32cd0103731f45dfe9
    resource: repo://internal/service/altcha_compat_test.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
generated: { by: "workbuddy", at: "2026-12-09T18:10:14.457Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-09T18:10:14.457Z
---

# 测试策略

仓库没有专门测试运行器或框架，只使用标准 `go test`。47 个 `_test.go` 文件中共有 275 个测试函数。大多数行为要么通过小型 Gin 路由的聚焦单元测试验证，要么通过基于真实 MongoDB 装配真实应用的 HTTP 集成测试验证。

## 前置条件与命令

```bash
cd backend
go test ./...        # 完整套件；需要 127.0.0.1:27017 上的 mongod
go test ./internal/server -run TestRegisterLoginMeRefresh -v
go vet ./...
go build ./...
```

CI 在每次推送时先跑 `test` 门禁：`go vet ./...` 与 `go test -count=1 ./...`（`-count=1` 禁用测试缓存），集成测试所需 mongod 由 `mongo:8` service 容器提供；`build` 通过 `needs: test` 依赖它，再做 8 目标交叉构建与滚动 Release（见部署页面）。因此二进制只能从通过测试的代码产生，本地 `go test ./...` 仍是贡献指南要求的行为回归闸门，外加 `go vet` 与构建。

需要 MongoDB 的测试连接 `mongodb://127.0.0.1:27017`；不可用时失败而不是跳过。不访问数据库的单元测试可以单独运行，但通常以 `./...` 调用，因此本地 `mongod` 是整套测试的实际基线。

## 单元级测试

以下包测试纯逻辑或可注入逻辑，不需要 MongoDB：

- `internal/middleware`：安全头、CORS、请求体解析、CSRF、限流（含代理标头信任策略与受信代理来源用例 `TestRateLimitClientIPHeaders`/`TestRateLimitClientIPTrustedProxies`）、API 统计、超时与日志辅助，使用 `httptest`。
- `internal/auth`：bcrypt 哈希与比较、字段加密往返与兼容性、TOTP 向量与一次性时间步（`VerifyTOTPStep`）、SecretBase32 转换（`totp_test.go`）、备份码哈希格式与旧 AES/明文数据就地升级（`backupcode_test.go`）。
- `internal/code`：验证码 TTL、尝试次数、清理与 `Mint`/`SetFresh` 防覆盖行为（`code_test.go`）。
- `internal/cron`：调度对齐辅助函数。
- `internal/email`：目标限流、未配置 SMTP 行为与注入发送点。
- `internal/ipregion`：本地 IP 处理与注入 fetch 的缓存行为，ADR-018 新增：aliyun fetch 用 httptest 注入地址覆盖成功/失败/非 200（`TestAliyunFetchSuccess`/`TestAliyunFetchFailures`/`TestAliyunClientWiring`）、czdb 输出格式化两种形态与库路径错误（`TestFormatCzdb`/`TestCzdbClientInvalidPath`）、`WithFallback` 与 `NewConfiguredClient` 装配（`TestWithFallback`/`TestNewConfiguredClientWiring`）；另有环境变量门控的真实数据源冒烟 `local_smoke_test.go`（默认跳过）。
- `internal/security`：XSS 清洗与密码校验。
- `internal/ratelimit`：spec 与 IP key 行为。
- `internal/router`：锁定 `Mount` 只在 `/api` 下注册，`/api/v1` 返回 404 且不带 `Deprecation` 头。
- `internal/upload`：图片校验、魔数、SVG 规则与路径安全，以及 Unix 落盘权限回归（`perm_unix_test.go`：落盘后执行位被剥离、`O_EXCL` 不覆盖已有文件）。
- `internal/altcha` 行为通过 service 测试覆盖：用官方库创建、求解并验证挑战。ADR-026 之后这组用例集中在 `internal/service/altcha_compat_test.go`，锁四件事：挑战 JSON 含 `"memoryCost":16384` 与 `"parallelism":1`（两端缺省值不同，靠默认值会错位）、按挑战 `algorithm` 分派 KDF 后能正常求解验证、过渡期旧 SHA-256 挑战仍可通过（`TestAltchaLegacySHAChallengeStillVerified`）、被篡改 `algorithm` 的未知算法 fail-closed（`TestAltchaUnknownAlgorithmRejected`，挑战 HMAC 亦随之失效）。服务端集成侧的 `solveCaptcha` 也改成按挑战 `algorithm` 分派 KDF，否则它自己对 Argon2id 挑战求解会失败。

这些测试快速且确定；外部网络调用由注入函数替换（ipregion 另有 `NewDisabled()` 不外呼的用例）。

`internal/repository/user_test.go` 是仓储级集成测试，由环境变量 `FDT_TEST_MONGO_URI` 门控，未设置时跳过（不像服务端集成测试那样失败）；覆盖 `createdAt` 零值兜底与显式值保留两条路径，并断言落库原始文档；`TestTryIncLoginAttemptsQuotaAndTOCTOU`（2026-11 ADR-022）覆盖配额前置占用的原子语义：配额内逐次放行、第 maxAttempts+1 次被拒、过期锁重启与并发下的预算恒定。

## 数据库测试

`internal/indexes` 与 `internal/migrate` 有自己的 MongoDB 夹具。它们创建隔离数据库，执行操作，断言索引或迁移后的文档，并在清理时删除数据库。

`internal/handler` 等领域包包含集成式测试，用相关 handler 与真实 `Repos` 构建小型 Gin 应用：

- 剧集、收藏夹、追番/收藏、管理及对应路由组；
- 夹具在测试前后删除专用数据库，清空全局剧集缓存，设置临时上传目录，并只安装该领域需要的中间件（recovery、请求体解析、清洗、CSRF）。

`internal/server` 包含端到端测试，用完整生产装配调用 `server.NewApp`，因此真实中间件链与单前缀 `/api` 路由表都会被覆盖。覆盖包括注册/登录/me/refresh、错误密码、2FA 登录、refresh 重用、通知与 SSE、历史与评分、举报/审核/统计、CMS 域、系列、RSS、翻译校验与备份导出/导入。认证排障链路新增的用例：`TestTwoFactorEnableTwiceRejected`（已启用时 enable 返回 400）、TOTP 同一时间步重放被拒、备份码消费后失效、refresh 连续 8 次轮换不触发 429（`RefreshSpec` 独立配额）、`TestSessionRevokeReasonAndEvent`（吊销原因与 session_revoked 事件）、`TestRefreshInvalidEventRecorded`（refresh_invalid 事件）。

用户系统重构与安全加固（快照 3058134 之后）新增两个集成测试文件与一个迁移用例：

- `internal/server/auth_security_regression_test.go`（ADR-019 回归闸门，2026-11 再扩充）：`TestDeletionRequestCancelPreservesCredentials`（注销申请/取消后 2FA 凭据与锁定字段不被覆写，定点写回归）、`TestNewDeviceLoginNoGate`（新设备登录不再被设备验证码拦截）、`TestEmailBoundLoginRateLimit`（凭证限流键绑定目标邮箱）、`TestDisable2FAWithoutStoredCredentials`（无凭据恢复通道）、`TestEmailOTPSecondFactor`（邮箱 OTP 第二因素发送与消费）、`TestEnable2FARequiresPasswordReauth`（`/2fa/enable` 缺 `currentPassword` 被拒）、`TestTwoFactorChallengeDoesNotResetLoginAttempts`（2FA 挑战阶段不清零失败计数，CWE-307；已随 ADR-022 前置占用语义同步调整断言）。
- `internal/server/loginname_passkey_test.go`：`TestUsernameLoginAndUID`（UID 发号与折叠登录）、`TestLoginNameChangeFlow`（改名：密码再认证/冷却/保留期）、`TestForce2FASetupGate`（管理员未开 2FA 的 force2FASetup 门禁）、`TestUsernameCaseInsensitiveLogin`（大小写折叠登录）。
- `internal/migrate/migrate_test.go` 补充 `TestMigrateLoginNameLowerBackfill`（折叠回填与大小写冲突改名）与 `TestMigrateEmailUniqueSparse`/`TestMigrateEmailUniqueSparseNoDropWhenSparse`（email 稀疏唯一迁移：drop 旧非 sparse 索引、清理空串/null、已 sparse 时幂等不 drop）。
- 集成夹具 `testServerWithRepos` 现同时返回 `*repository.Repos`（供直接查库断言），并把改名冷却/保留期配置为生产默认值。

错误信封契约（快照 0bfa8b2，2026-11）新增的测试面：

- `internal/server/error_contract_test.go`：`TestUnknownRouteReturnsCoded404`，未命中路由必须返回 404 信封（`SYS0003`/`status`/`ref` 字段齐全）。
- `internal/middleware/ratelimit_test.go`：限流键 sha256 摘要（相同输入同桶、不同输入不同桶）、verify-email 固定 IP 同桶与 email 分桶回归。
- `internal/middleware/refid_test.go` 与 `internal/middleware/bodyparse_test.go`：参考号中间件与请求体解析（含非对象 JSON → `SYS0002`）。
- `internal/service/validate_password_test.go`：密码 72 字节边界（含多字节字符）表驱动用例；`internal/code/code_test.go`：`DeleteForUser` 只删未过期条目。

ADR-021/022 安全修复（快照 0bfa8b2 之后，2026-11）新增的测试面：

- `internal/handler/episodes_test.go`：`TestEpisodesCreateSingleRequiredFields`（title/episodeNumber 缺失 → 400 `EPS0038`，替代旧 500 catch-all）、`TestEpisodesCreatorSingleLinksReview`（创作者提交链接/封面进入 `linkReview` 审核流程，旧 `EPS0039` 硬门禁已删除）。
- `internal/middleware/ratelimit_test.go`：`TestRateLimitIdentifierKeyPreferredOverEmail`，identifier 与 email 同时携带时按 identifier 取键，与 email 键不共享桶。
- `internal/repository/user_test.go`：`TestTryIncLoginAttemptsQuotaAndTOCTOU`（见上文仓储级测试）。
- `internal/errors/apperror_test.go`：`TestCallerSiteSkip`/`TestCallerSiteSeesThroughWrapper`（site 抓取 skip 语义与穿透包装）与 `TestAbort500SiteC5xxLog`（`Abort500SiteC` 的 5xx 日志 site 为显式传入的真实调用点）。

ADR-023/024/025（2026-11）带来的测试面变化：

- `internal/auth/fieldcrypto_test.go` 重写为 GCM 语义：`TestEncryptRoundtripGCM`（`enc2:` 往返）、`TestEncryptFailClosed`/`TestDecryptFailClosed`（key 非法或密文损坏必须返回错误而不是明文）、`TestDecryptLegacyCBCRejected`（`enc:` 前缀必须报错）、`TestDecryptLegacyPlaintext`（无前缀透传）与 `TestEncryptUniqueness`（同明文两次加密 nonce 不同）。
- `internal/auth/parseuseragent_test.go` 新增 6 个用例（桌面/iPhone/Android/iPad/空串与 `BuildDeviceInfo` 合并优先级），替代旧版 192 行无测试的手写正则。
- `internal/cron/cron_test.go` 断言 `newCron` 注册三条任务及非法 spec 时 `mustAdd` panic，调度从手写 Timer 换成 `robfig/cron/v3` 后，spec 是编译期常量，写错必须在启动期暴露。
- `internal/migrate/migrate_test.go` 新增 `TestMigrateFieldCryptoGCM`（`enc:` → `enc2:` 且标记幂等）与 `TestMigrateFieldCryptoGCMBadData`（密文损坏时报错而非静默跳过）。
- `internal/handler/feedback_dedup_test.go` 直接测 `contentDedup.First` 的窗口语义：首次通过、窗口内重复被拒且**不刷新时间戳**、不同 key 独立、窗口过期后可再次通过（用 20ms 窗口避免 sleep 过久）。
- 剧集 handler 测试夹具 `episodesTestApp` 只装配领域路由与最小中间件；`NewEpisodes` 不再注入 Altcha 验证器，创作者写请求无需携带 `altcha`（ADR-027）。ADR-028 相关回归由 `TestEpisodesCreatorSingleLinksReview` 与 `TestEpisodeMediaReview` 覆盖：前者验证链接/封面进入草稿审核与按 revision 决策，后者验证附带视频/封面需 `mediaReview` 与审核门槛、集号校验（`EPS0045`-`EPS0047`）及公开/管理详情的字段差异。

## 夹具模式

共存两种数据库命名策略：

- `integration_test.go` 使用固定名 `neo_integration_test`，在测试开始与清理时删除，因此可重复但无法并行执行。
- `series_test.go` 及部分较新测试使用唯一名称如 `neo_series_test_<UnixNano>`，在运行之间隔离而无需全局删除。

清理始终使用 `context.Background()` 而不是 `t.Context()`，因为测试上下文在清理阶段已取消，删除会失败。

## HTTP 测试客户端

集成辅助函数构建带 cookie jar 与 CSRF 引导的 `http.Client`：

1. GET `/api/csrf-token` 获取 cookie 与 token；
2. 为每个非 GET 请求附加 `X-XSRF-TOKEN`；
3. 通过 jar 自动携带鉴权 cookie；
4. 可选使用 bearer token 与 `x-dev-token` 头绕过 Altcha。

角色专用辅助函数会注册、登录并直接在数据库中提升用户，然后返回该用户 ID 与独立客户端，避免 cookie jar 相互覆盖。

## 覆盖较好的部分

- 认证分支行为：错误密码、2FA、refresh 重用、重复注册、密码修改。
- 单前缀路由：`router.Mount` 只在 `/api` 注册且 `/api/v1` 返回 404。
- CSRF 与中间件契约细节。
- 剧集可见性、审核门控、观看计数、单集通知、单集显示序号（`episodeLabel` 写入/回退/回填）、重新提交与删除。
- 收藏夹分享、归属校验与未分类行为。
- 管理级联、角色门控、审计日志列表。
- 备份导入/导出与覆盖语义。
- CMS 公告广播行为与友链申请。
- 加密兼容性：bcrypt 前缀、字段加密格式、TOTP 向量、Altcha 往返。

## 缺口

- 没有测试断言 `cron.StartSessions`、`indexes.Ensure` 或 `migrate.Run` 已在 `main` 中接线；这些启动路径仍靠人工检查启动日志。
- Web Push 发送无法测试，因为它是空实现。
- SSE 测试覆盖票据认证、连接与读取流程；10 秒轮询广播依赖时间，缺少确定性测试。
- 翻译测试避免真实提供方；Google/Bing/Azure 分支没有集成测试。
- 没有覆盖率阈值，Makefile 中也没有 race detector 配置。

## 相关阅读

- [错误信封与错误码契约](../api/error-envelope.md)：错误契约测试断言的信封字段。
- [快速开始](../quickstart.md)：本地设置。
- [约定与有意保留的怪癖](conventions-and-gotchas.md)：测试保护的兼容规则。
- [请求生命周期与中间件管线](../architecture/request-lifecycle.md)：被断言的中间件。
