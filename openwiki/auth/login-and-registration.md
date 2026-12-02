---
type: auth-flow
title: 注册与登录流程
description: 注册与登录的有序校验分支、Altcha 工作量证明、登录标识符折叠（用户名/邮箱）、UID 发号、账号锁定、注销清理、验证码 Mint 防覆盖、带邮箱 OTP 方法的 2FA 挑战（含 DEV0018 fail-closed）、设备令牌判定的新设备提醒与 mileusna UA 兜底口径，以及串联这些流程的内存验证码存储。
tags: [auth, login, registration, altcha, identifier, 2fa, email-otp, device-token]
sources:
  - id: openwiki-source-5e8cfa6ef22542c9ea8aaf4a
    resource: repo://docs/decisions.md
  - id: openwiki-source-23003eb756962feb57338738
    resource: repo://internal/auth/parseuseragent.go
  - id: openwiki-source-6ca2ae0d44448102cf549f8a
    resource: repo://internal/code/store.go
  - id: openwiki-source-314bd77139a7d3c62ed804bf
    resource: repo://internal/handler/auth.go
  - id: openwiki-source-f9cd993b1da0967b3ad454b7
    resource: repo://internal/repository/user.go
  - id: openwiki-source-ebbcecfb3e8c07ba5e940ccd
    resource: repo://internal/server/register_routes.go
  - id: openwiki-source-f7acf9d278285ec2e6b81113
    resource: repo://internal/service/auth_service.go
  - id: openwiki-source-219229851f95542ab08870c4
    resource: repo://internal/service/device.go
  - id: openwiki-source-1994cba008c20be8b9db7693
    resource: repo://internal/service/login.go
  - id: openwiki-source-ca7fc5574740b07d87bb29b5
    resource: repo://internal/service/password.go
  - id: openwiki-source-3f2309f0c3b4e4f8068472e9
    resource: repo://internal/service/register.go
generated: { by: "workbuddy", at: "2026-12-02T06:06:18.096Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-02T06:06:18.096Z
---

# 注册与登录流程

注册与登录是服务中最敏感的契约路径。分支顺序与状态码被视为固定，因为前端依赖响应标志。`POST /auth/register` 与 `POST /auth/login` 是 `service.AuthService` 之上的薄 handler；下面的顺序就是实际实现顺序。

登录标识符（`identifier` 字段）支持用户名（`accountId`）与邮箱：含 `@` 按邮箱查找（大小写不敏感），否则按 `accountIdLower` 折叠小写查找（GitHub 式大小写策略——存储保留原样，登录/唯一性按折叠判定）。登录前统一 `strings.ToLower(strings.TrimSpace(...))`，兼容旧客户端的 `email` 字段回退。

## Altcha 工作量证明

注册与登录在一切之前先校验 Altcha payload。校验辅助函数：

- 配置了 `DEV_API_TOKEN` 且 `x-dev-token` 头匹配时接受开发绕过；
- base64 解码 payload 并反序列化 challenge/solution；
- 用配置的 HMAC 密钥以 SHA-256 校验 solution；**KDF 按挑战自带的 `algorithm` 分派**（`Argon2id` 走 Argon2id，其余落 SHA 分支）。

挑战由 `altcha-lib-go` 生成：`Argon2id`、cost `1`、`memoryCost 16384`（16 MiB）、`parallelism 1`、密钥长度 32、`counter=0` 的确定性派生（取代旧版的 `keyPrefix "00"` 前缀挖矿）、五分钟过期。HMAC 密钥在配置了 `ALTCHA_HMAC_KEY` 时使用它，否则使用 `"altcha-" + JWT_SECRET` 的 hex SHA-256。这些参数与前端求解器共享，不能修改，`memoryCost` 尤其不能省——Go 库缺省 64 MiB、前端缺省 16 MiB，靠默认值就会两端错位。难度模型与安全取舍见[账号安全能力](./account-security.md)。

验证侧保留 SHA 分支是为了发布过渡：切算法的窗口内，仍在途（≤5 分钟）的旧 SHA-256 挑战必须还能通过，否则正在填表的用户会莫名失败。发布顺序也因此固定为**先前端后后端**：前端先注册好 Argon2id worker，后端再开始下发 Argon2id 挑战。

`GET /auth/captcha` 的响应 `parameters` 里因此新增了 `memoryCost` 与 `parallelism` 两个字段（`docs/API.md` 已同步）——前端 widget 直接照抄这几个值求解，所以它们既是响应字段也是两端共享的契约。`/api/auth/captcha` 与 `/api/translate` 是全局限流器显式跳过的路径（前者要支撑登录页反复取挑战），见[请求生命周期](../architecture/request-lifecycle.md)。

## 注册顺序

`POST /auth/register` 按以下顺序校验，首个失败返回 400：

1. Altcha。
2. 邮箱正则。
3. **用户名（accountId）规则**（`ValidateLoginName`）：3–32 字符，`^[A-Za-z_][A-Za-z0-9_-]{2,31}$`（首字符字母或下划线）；显式拒绝 `.`/`..`；内置黑名单子串匹配（admin/root/system/api 等，可与 `[security].username_blacklist` 合并）；保留名精确匹配（me/self/login 等）。存储保留原样大小写，唯一性按折叠小写判定。
4. 昵称长度 1–20。
5. 密码强度（`ValidatePassword`：8 位起、至少一个字母与数字；2026-11 起新增 **72 字节上限**——对齐 bcrypt 硬限制，x/crypto v0.42+ 对超长口令直接报错而非静默截断，不前置校验会把合法注册变成 500；文案提示汉字/表情符号占多字节）。
6. 演示邮箱保护：`DEMO_EMAILS` 中的地址不能新注册（仅当该邮箱尚不存在）。
7. 邮箱唯一性——失败返回 `emailTaken: true` 供前端引导。
8. 账号 ID 唯一性（折叠小写比较）。
9. **旧名保留期**：`loginnamereservations` 中处于保留期（默认 90 天）的旧用户名不可注册（按折叠小写匹配，注册者无自身豁免），防止改名释放的旧名被冒充。

随后哈希密码、从 `counters` 集合原子发号 UID（首个用户/seed 账号为 0，普通注册从计数器取号）、解析 User-Agent、构建设备信息、解析 IP 地域（默认禁用态下记为「未知」），创建 `role: "user"`、`isEmailVerified: false`、带默认通知与背景偏好、空壁纸数组的用户——`UserRepo.Create` 在 `createdAt` 为零值时补当前时间（UTC 毫秒对齐），因此注册不会再把 `ISODate("0001-01-01")` 落库。六位验证码经 `Mint` 写入并异步发送邮件。

成功返回 200 与 `{message, email, needVerification: true}`。重复键竞态映射为 400“该信息已被使用”。

## 登录分支顺序

`service.Login` 严格按以下顺序执行：

1. **Altcha**——失败返回 400“验证码错误或已过期”。
2. **按标识符查找账号**——用户名折叠或邮箱；不存在时返回通用 400“用户名或密码错误”，不附带 `accountNotFound`，避免账号枚举。
3. **锁定检查**——返回通用凭据错误而不是锁定专用消息，避免暴露锁定状态。
4. **注销宽限期**——如果已过七天删除截止时间，调用 `PurgeUserData` 做级联物理清理，然后返回通用凭据错误。如果清理失败，流程继续，因此清理失败不会阻塞登录。
5. **失败配额前置占用**——`TryIncLoginAttempts` 在 bcrypt 比较之前原子占用一个名额：占不到（配额耗尽或已锁定）直接返回与密码错误不可区分的通用 400（`AUT0043`），不执行比较——既消除并发爆破窗口，也消除对已锁/超额账号每猜一次 C×250ms 的 bcrypt CPU 消耗（ADR-022，2026-11）。
6. **密码校验**——失败仅返回通用 400（名额已在比较前占用）。
7. **重置失败计数**——2026-11 起清零点后移（CWE-307）：密码通过但停在 2FA 挑战阶段**不再清零**，否则“正确密码 + OTP 猜测”交替请求会让锁定永不触发。现在清零只发生在两处：密码通过且无第二因素待完成的邮箱未验证分支，以及完整认证成功之后。
8. **邮箱验证**——未验证（且未跳过）时经 `Mint` 生成并发送验证码，结果为 `NeedVerification`。
9. **演示/跳过自动验证**——开发环境中演示邮箱自动标记为已验证（`UpdateVerified` 定点更新，避免整文档替换清空 2FA 密文）。
10. **2FA**——已启用时签发五分钟的 `2fa-challenge` 令牌并返回 `Need2FA`，响应附带 `twoFactorMethods` 列表（`totp` 恒有；`emailOtp` 仅邮箱已验证时可用）。挑战签发分支按既有「签发前不清零」契约保留本次占用——正确密码反复只签发挑战不完成 2FA 同样会计入名额。
11. **成功**——定点更新登录态字段（`UpdateDeviceInfoAndLogin`：设备信息、最后登录时间/IP/地域），签发会话，并在未识别设备时异步发送新设备提醒邮件。

**新设备不再拦截登录**（2026-11 重构变更）：旧实现的“新设备 → 设备验证码邮件 → `verify-device`/`confirm-device-login` 确认链”已整体移除（两个路由也已删除）。现在新设备只在登录成功后收到一封提醒邮件（受 `emailNotificationPrefs.newDeviceLogin` 控制），是事后提醒而非屏障。“已知设备”由服务端签发的设备令牌判定（见下节）。

handler 把结果映射为响应（错误分支走带码信封 `{message, error, ref, status}`，本域前缀 `AUT`）：

| 结果 | 状态码 | 响应信号 |
|---|---|---|
| `User != nil` | 200 | 会话用户对象 |
| `NeedVerification` | 403 | `needVerification`、`email`（`AUT0108`，经 `NewExtraC` 携带布尔标志） |
| `Need2FA` | 200 | `need2FA`、`email`、`twoFactorChallenge`、`twoFactorMethods` |

2FA 挑战保持 200 而验证分支为 403，这是有意设计。

## 设备令牌与新设备提醒

已知设备的唯一信任依据是服务端签发的设备令牌：

- `IssueSession` 在每次登录成功时生成 256 位随机设备令牌，写入会话文档的 `deviceTokenHash`（sha256），并设置 httpOnly 的 `fdt-device` cookie（secure=生产、sameSite=lax、365 天）。
- `isKnownDevice` 把请求 cookie 的哈希与该用户全部活跃会话的 `deviceTokenHash` 比对；未匹配时发新设备提醒邮件。
- User-Agent 客户端完全可控、可枚举重放（CWE-290），只作展示字段，不再作为信任依据。旧会话无 `deviceTokenHash` 时不匹配（fail-closed），下次登录会收到一次提醒邮件——这是一次性的预期摩擦。
- **UA 解析口径**（ADR-025）：`auth.ParseUserAgent` 基于 `github.com/mileusna/useragent`——设备类型按 `Tablet`/`Mobile` 二分（其余 `desktop`），浏览器名/版本、OS 名与版本直接取库输出，`DeviceModel` 仅对非桌面端取 `Device` 字段并截断到 50 rune。它是**兜底**：`BuildDeviceInfo` 优先采用前端上报的 `deviceInfo`，UA 解析只在客户端没上报时填充。mileusna 的 `OSVersion` 是字符串且 Windows 报 NT 版本号（Win11 显示 `10.0`），因此兜底口径与 UI 展示存在已知偏差。


## 账号锁定

`users.loginAttempts` 与 `users.lockUntil` 实现锁定。默认五次尝试、30 分钟，可通过 `[security]` 配置。`repository.IsLocked` 把 `lockUntil`（Unix 毫秒）与当前时间比较。登录与 2FA 路径自 2026-11 ADR-022 起**不再走「读快照 → 校验 → 事后计数」**，改由 `TryIncLoginAttempts` 在校验前原子占用名额：单文档条件更新先重启过期锁，然后仅当未锁定且 `loginAttempts` 未达阈值（或字段缺失，兼容 Express 时期遗留文档）时 `$inc` 成功，本次占用达到阈值时同步上锁——过滤器即状态守卫 + 配额守卫，并发下恰好放行 `LoginMaxAttempts` 次，消除 TOCTOU 并发绕过；密码正确的成功路径随后的 `ResetLoginAttempts` 清掉占用（含达到阈值时的毫秒级瞬态锁）。旧的 `IncLoginAttempts` 仍保留，用于改密码路径。

同一锁定也适用于 2FA 登录（占用阶段 423）和邮箱变更请求（423）；管理员与普通用户共用同一个登录入口，因此也走这里的通用凭据错误，而不再有返回 423 的独立后台登录分支。修改密码时输入错误的当前密码同样会递增 `loginAttempts`，成功后才清零，因此反复猜当前密码也会触发锁定。

## 2FA 登录

`POST /auth/login-2fa` 接收 `identifier`（用户名或邮箱，兼容旧 `email` 字段）、`twoFactorChallenge`、`method` 与 `twoFactorToken`。它校验挑战令牌（五分钟、purpose `2fa-challenge`），按折叠标识符加载带 2FA 敏感字段的用户，确认挑战 subject 与用户匹配，重新检查锁定与邮箱验证，然后按 `method` 校验第二因素：

- **`emailOtp`**——校验并一次性消费独立 `EmailOTPCodes` store 中的六位码（限五次尝试，码属他人按失败处理不留痕）。
- **`totp`（默认）**——解密 secret 后接受有效 TOTP 或备份码。解密失败（key 不符/密文损坏，含迁移遗漏的 `enc:`）返回 500 `DEV0018`，不再把空 secret 当作可跳过（ADR-024 fail-closed）。TOTP 命中的时间步通过 `users.twoFactorLastStep` 原子标记做一次性消费——同一步重复提交按校验失败处理并记录 `twofa_replay` 诊断事件（仅作用于本端点，“开启 2FA 用的码不能立刻用于登录”的体验不受影响）。使用过的备用码由 `auth.ConsumeBackupCode` 移除，剩余数组就地升级为哈希格式落库。

失败名额在第二因素猜测前经 `TryIncLoginAttempts` 原子占用：占不到名额（配额耗尽或已锁定）在占用阶段即被 423 `DEV0016` 拒绝，不执行校验；任一方法校验失败仅返回 400 `DEV0017`——`rejectTwoFactor` 自 2026-11 ADR-022 起不再递增计数，重放路径同样计入已占名额。成功后登录态字段定点更新（`UpdateDeviceInfoAndLogin`，备份码消费单独定点落库），签发会话并按设备令牌判定发提醒邮件。

## Passkey 登录

`POST /auth/passkey/options` + `POST /auth/passkey/verify` 提供 Passkey 登录仪式（identifier 可空走可发现凭据模式）。Passkey 是单因素登录——即使账号开启 2FA 也不再挑战第二因素；通过后仍走注销宽限与邮箱验证门槛。完整机制见[账号安全能力](account-security.md)。

## 验证码存储

邮箱验证、密码重置与邮箱变更使用 `internal/code.Store`：

- 进程内 map，以六位随机码为键；
- 每条包含用户 ID、可选邮箱、过期时间、尝试次数与可选 2FA 标志；
- 默认 TTL 十分钟；
- 60 秒清理 goroutine 删除过期条目；
- 调用方负责尝试上限与消费后删除。

**签发走 `Mint`/`SetFresh`（ADR-019）**：六位码是全用户共享的 900k 命名空间，旧的 `Set` 会静默覆盖同码未过期条目，把攻击者已知的 code 解析到别的账号（设备码链可据此接管）；`SetFresh` 在同码已有未过期条目时拒绝，`Mint` 循环生成直到无冲突（连续 100 次冲突回退 `Set` 保可用性）。原地写回（尝试计数等）仍走 `Set`。

认证服务持有两个独立 store 实例：`EmailVerifyCodes`（注册/登录验证码）与 `EmailOTPCodes`（2FA 邮件 OTP 第二因素）——共享六位命名空间但独立实例，避免同码跨流程误消费。

这是单实例状态。多实例会生成只存在于某一个进程的验证码，因此水平扩展需要用共享实现替换该存储。存储已接口化，但仓库中没有 Redis 实现。

## 会话签发

所有成功登录路径最终汇聚到 `IssueSession`：签发 15 分钟 access 令牌（带随机 `jti`）、带随机 `jti` 的 7 天 refresh 令牌，把 access 与 refresh 的 SHA-256 哈希连同设备令牌哈希（`deviceTokenHash`）、设备信息与 IP 写入 `usersessions` 文档，设置鉴权 cookie 与 `fdt-device` 设备 cookie，并异步写审计记录。access 令牌的 `tokenHash` 让中间件可以在会话被吊销后拒绝仍然有效的 access 令牌。

## 相关阅读

- [错误信封与错误码契约](../api/error-envelope.md)——`{message, error, ref, status}` 响应体与 `AUT` 错误码。
- [会话与令牌生命周期](session-and-token-lifecycle.md)——轮换与重用检测、设备令牌。
- [账号安全能力](account-security.md)——角色化 2FA 策略、Passkey 与邮箱 OTP 细节。
- [外部服务](../integrations/external-services.md)——Altcha 与 IP 地域行为。
