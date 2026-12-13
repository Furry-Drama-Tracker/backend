# 架构决策记录 (ADR)

本文档记录 neo-server 的关键架构决策与取舍，供维护者理解"为什么这样做"。格式：决策 → 背景 → 替代方案 → 取舍。**每个决策都是针对当时条件的权衡**，改动前请先读对应决策。

---

## ADR-001 独立仓库 + AGPL 许可

- **决策**：neo-server 是独立 git 仓库，不作为 furry-drama-tracker 的子目录模块，license AGPL-3.0-or-later，module `github.com/Furry-Drama-Tracker/backend`。
- **背景**：后端独立于前端仓库演进，用户指定独立仓库、继续 AGPL。
- **取舍**：独立仓库避免污染其他项目的 git 历史；代价是与前端仓库的接口变更需手动同步。

---

## ADR-002 分层架构（handler / service / repository / model）

- **决策**：请求链路严格四层：`middleware`（HTTP 横切）→ `handler`（HTTP 解析/响应组装，薄）→ `service`（领域逻辑）→ `repository`（mongo 访问）+ `model`（struct 映射）。
- **背景**：逻辑堆在少数大文件里难以测试和维护，按职责切分后每层可独立演进。
- **取舍**：每层职责单一，可单测（repository 可 mock）；代价是代码量增加、需要依赖注入（见 ADR-003）。

## ADR-003 依赖注入（Deps → 显式构造，无全局单例）

- **决策**：`server.Deps{Config, DB, Repos, Signer}` 在 `main.go` 组装，经 `server.NewApp` → `RegisterRoutes` 传给 handler/service/middleware。无 `sync.Once` 全局单例。
- **背景**：模块级全局单例（如 User 模型全局共享）让测试难以隔离。
- **取舍**：显式注入让测试可替换依赖（如 mail 用 `SetSendMail` 注入 fake）；代价是构造代码略啰嗦。

## ADR-004 ini 配置为主 + 环境变量覆盖

- **决策**：配置优先级从高到低：**真实环境变量 > `.env` 文件 > ini 配置文件 > 默认值**。ini 默认按 OS 读取（Linux: `/etc/furry-drama-tracker/backend.ini`，macOS: `/Library/Application Support/furry-drama-tracker/backend.ini`，Windows: `C:\ProgramData\furry-drama-tracker\backend.ini`），`--config=` 覆盖。启动时自动加载当前目录的 `.env` 文件（仅为未在真实环境中设置的变量注入值），兼容 `.env` 惯例。启动致命校验：缺 JWT_SECRET（或 <32 字符）/MONGO_URI 退出。
- **背景**：用户明确反感几十个环境变量矩阵（"这么多环境变量真是烦死了"），要求 ini 分 section。同时希望保留"放一个 `.env` 就能跑"的开发体验，避免开发时还要手敲 `--config=`。
- **取舍**：ini 好读好改（生产）；`.env` 零配置启动（开发）；保留 env 覆盖供 systemd 注入密钥、CI 注入 DEV_API_TOKEN。`IsDev` = `NODE_ENV != production`，控制 cookie secure、错误栈、CORS 信任 XFF 等。

## ADR-005 行为契约与有意偏离清单（改动前必读）

- **决策**：HTTP 行为以既有契约为准：响应结构、状态码、错误 key、限流窗口与文案都是**对外承诺**，不能凭直觉"修正"。已知的怪癖集中在下表与 ADR-011，改动任何一项都视为行为变更。
- **背景**：API 文档与实际行为存在历史偏差，实际响应才是前端依赖的真值。
- **取舍**：容忍怪癖、保住兼容。典型的有意怪癖：
  - `requestEmailChange` 限流 key 由来源 IP 与目标邮箱小写值组成，防止用不同邮箱刷验证邮件，**勿简化回单一 IP**；
  - XSS 白名单外标签一律剥除、仅保留文本内容，见 ADR-008。

## ADR-006 认证：双 token + refresh 轮换 + jti

- **决策**：access JWT 15min（无状态，不查库）+ refresh JWT 7d（轮换，**必须带随机 jti**）。refresh 原子取用并作废，重用检测：2min 并发宽限内 → 409（不吊销），超期 → 吊销全部会话。
- **背景**：**关键教训：若 refresh 不带 jti，同一秒内轮换会签发相同 token → 重用检测失效**。jti（`randomBytes(24).hex`）保证唯一。
- **取舍**：jti 是安全关键，不可省略。409 并发宽限是 UX 权衡（多标签页并发刷新不误伤），但超期重用必须吊销。

## ADR-007 字段加密 AES-256-CBC 兼容既有数据

- **决策**：敏感字段（twoFactorSecret/backupCodes、SiteContent email.pass）用 AES-256-CBC，key=`sha256(ENCRYPTION_KEY 或 JWT_SECRET)`（二选一，以其中之一为哈希输入），格式 `enc:iv:ct`。
- **背景**：必须能解密既有加密数据（2FA secret 是 base64 存储的 20 字节，email.pass 用独立的 `sha256(JWT_SECRET)` 解密，**注意 email.pass 与字段加密用不同 key 派生**，见 `internal/email/client.go decryptEmailPass`）。
- **取舍**：算法与 key 派生固定不变以兼容既有数据；未来如改 key 需迁移。

## ADR-008 换库决策（尽量不造轮子）

用户要求用成熟库，当前已替换的自实现：

| 模块 | 现用库 | 替换的自实现 | 关键取舍 |
|---|---|---|---|
| altcha PoW | `altcha-org/altcha-lib-go/v2` | 此前自实现的 920+ 行移植代码 | KDF 与前端 widget 完全一致（跨实现验证过）；挑战 signature 的 canonical JSON 形态与前端不同，但**不影响实际使用**（后端只用自生成挑战，前端只负责求解） |
| TOTP | `pquerna/otp`（hotp 底层） | 手写 RFC6238 | **secret 保持 base64 存储格式**（兼容既有数据），内部字节转 base32 供 pquerna（保字节不变） |
| IP 地域缓存 | `hashicorp/golang-lru` | 手写 map+order | 上限 1000 + 24h TTL（命中时淘汰过期） |
| 限流 | `ulule/limiter` | 手写滑动窗口 | **固定窗口语义**（沿用既定行为）；Reset/Retry-After 为近似值（客户端不依赖其精确值）；挂载规则/IP key/skip 是应用层逻辑仍自持 |
| XSS | `microcosm-cc/bluemonday` | 此前 920 行逐字节移植的清洗实现 | **行为契约：白名单外标签【剥除】**（转义会输出 `&lt;...&gt;`）；script 连同内容删除、javascript: URL/事件属性过滤。已接受此偏离（用户"向下兼容不求完美"） |

**保留的自实现（无成熟等价或标准库更合适）**：
- `internal/code/`（验证码内存存储）：进程内 Map + TTL + 尝试上限，无成熟等价库，已接口化（未来可换 Redis）。
- AES 字段加密：标准库 `crypto/aes`。
- `parseUserAgent`：业务解析（浏览器/OS/设备），标准正则。
- JWT/cookies：`golang-jwt` + `net/http`。

## ADR-009 单实例内存语义

- **决策**：验证码（emailVerify/deviceLogin）、LRU、限流计数均为**进程内存**，但写成小接口（`code.Store`、`ratelimit.Spec`）便于未来换 Redis。
- **背景**：内存状态不跨实例共享，多实例部署会破坏行为（验证码分发到另一实例失效）。
- **取舍**：保持单实例语义；多实例需显式迁移到 Redis（届时改接口实现，不动业务代码）。

## ADR-010 移除双版本挂载（v1 已删除）

- **决策**：不再提供 `/api/v1` 镜像。所有领域端点只在 `/api/X` 注册一次；`router.Mount` 只做单前缀挂载，不再注入 `Deprecation`/`Sunset` 头。
- **背景**：v1 是旧后端对外承诺的弃用镜像，但唯一客户端前端从不使用 v1。它只是同一 handler 的第二条 URL，无法独立演进，还带来 refresh cookie 路径不匹配、限流/统计/文档分裂与单边漏挂风险。
- **取舍**：这是一次有意的破坏性变更，放弃 2027-01-01 的 Sunset 承诺。若未来确实需要版本化，应通过独立 handler 或转换层实现。
- **历史**：旧实现为 `router.MountDual` + `/api/v1` + 固定 `Deprecation`/`Sunset` 头；相关不对称规则随 v1 一并删除。

## ADR-011 接受的行为偏离清单（与其他实现约定不完全一致处）

| 偏离 | 原因 | 影响 |
|---|---|---|
| XSS 白名单外标签**剥除**而非转义 | 换 bluemonday（ADR-008） | 前端展示差异（用户输入含 HTML 时） |
| 限流窗口语义**固定窗口**（ulule） | 换库 | Reset/Retry-After 头近似；极端突发行为略异 |
| `personalWallpapers` nil → 输出 `[]` | JSON nil 序列化差异 | 已显式归一化 |
| JWT claims.id 是 hex 字符串需转 ObjectID 查库 | JSON 载荷无原生 ObjectID 类型 | 已集中到 `repository.ToObjectID` |

## ADR-012 删除独立管理员登录入口

- **决策**：移除 `POST /api/admin/login`、`Admin.Login`、`AdminAuthSpec` 以及只服务于它的 `AdminFindByIdentifierWithAuth` / `AdminUpdateLastLogin`。管理员统一走 `POST /api/auth/login`，之后用 `/api/admin/verify` 校验后台权限。
- **背景**：旧 Express 后端有独立管理员表与登录入口；迁移后管理员已是 `users` 集合中带 `admin`/`superadmin` 角色的普通账号，原入口没有独立数据模型支撑。现有前端从不调用该路径（`apiEndpoints.js` 里的 `ADMIN.LOGIN` 常量已删除）。
- **取舍**：删除重复且更弱的认证路径：它缺少新设备验证、2FA 与注销宽限检查，仅以“邮箱已验证 + 未开启 2FA”作为放行条件。任何未知外部调用方会收到 404；已确认无此类客户端。

## ADR-013 客户端 IP 识别统一走 gin `c.ClientIP()`（配置化代理标头）

- **决策**：删除 4 处手写的 clientIP 解析（`middleware/ratelimit.go`、`service/auth_service.go`、`handler/episodes.go`、`handler/notifications.go`），全仓库统一用 gin 原生 `c.ClientIP()`；标头信任策略由引擎装配（`server/app.go`）按 `[server]` 配置决定：`trust_proxy_headers`（*bool，缺省=沿用 `!IsDev`：生产信任/开发不信任）、`proxy_ip_headers`（缺省 `CF-Connecting-IP, X-Real-IP, X-Forwarded-For`）、`trusted_proxies`（IP/CIDR 清单，缺省不配=gin 默认信任全部来源）、`proxy_trusted_platform`（单一无条件最高优先标头，默认不启用）。同名环境变量 `TRUST_PROXY_HEADERS` / `PROXY_IP_HEADERS` / `TRUSTED_PROXIES` / `PROXY_TRUSTED_PLATFORM` 可覆盖；`trusted_proxies` 格式错误属启动致命校验。
- **背景**：生产部署为访客 → 阿里云 ESA（「托管转换 → 添加真实客户端 IP 标头」自定义标头名 `CF-Connecting-IP`，边缘覆盖写入真实访客 IP）→ 源站本机反代（Caddy/Nginx）→ Go。旧实现 `X-Real-IP` 优先级最高，但本机反代写出的 X-Real-IP 是它看到的 TCP 对端（=ESA 节点 IP），导致真实 IP 被"莫名其妙覆盖"成 CDN 节点地址；且旧实现不校验请求来源，直连即可伪造标头绕过限流。gin v1.12 的 ClientIP 机制（来源 ∈ trustedCIDRs 才读标头、重复同名标头合并后从右往左回溯取非受信值）正面解决这两个问题。
- **取舍 / 行为变化**：
  - 生产默认解析顺序由 `X-Real-IP > XFF 首值 > CF` 改为 **`CF > X-Real-IP > XFF 首值`**（本项目部署下即修复节点 IP 覆盖问题）；
  - auth_service 开发环境从"无条件信头"改为默认不信（可 `TRUST_PROXY_HEADERS=1` 打开）；
  - 非法 IP 格式的标头值被 gin `validateHeader` 拒绝（旧实现原样采信）；IPv4-mapped IPv6 归一化输出（`::ffff:1.2.3.4` → `1.2.3.4`）；
  - `trusted_proxies` 配置后 XFF 从右往左取第一个非受信代理 IP（未配置时信任全部=取首值，与旧语义一致）；`RateLimit` 限流 key、viewLog 去重、SSE per-IP 计数随之变化属于预期修正；
  - `proxy_trusted_platform` 分支不校验来源与格式（非空即信），仅应在前置网关保证覆盖写入该头时启用；
  - `requestEmailChange` 限流 key 仍为 IP+目标邮箱（ADR-005 契约不变）。

## ADR-014 2FA 加固：enable 不降级 / 备份码哈希 / TOTP 一次性消费

- **决策**（三项均为纯服务端行为，不改变任何响应字段）：
  1. POST /api/2fa/enable 在 	woFactorEnabled=true 时返回 **400**，不再用新 secret 覆盖既有配置（原实现会顺带写入 	woFactorEnabled=false）；
  2. 备份码改为**单向哈希**存储，格式 `bc:<sha256 hex>`（`internal/auth/backupcode.go`）；旧数据仍是 AES 密文（`enc:`），读取时兼容并在命中时就地升级整个数组；
  3. TOTP 增加**一次性消费**：登录成功后把命中的时间步写入 `users.twoFactorLastStep`，同一步的重复提交按校验失败处理（计入失败次数），满足 NIST SP 800-63B「同一 OTP 在有效期内只能被接受一次」。
- **背景**：/2fa/enable 原本不检查既有状态，而 `SetTwoFactorSetup` 会写 `twoFactorEnabled=false`，结果是**一个有效会话就能在不知道任何 TOTP 的情况下关掉 2FA**（比需要 TOTP/备份码的 `/2fa/disable` 更弱）。备份码是等效于口令的凭据，可逆加密意味着密钥泄露即全部泄露。TOTP 无步长记录则可被窗口内重放。
- **替代方案**：
  - 备份码用 bcrypt：更慢（10 个码 × cost12 ≈ 数秒/次登录），且备份码是高熵随机值（64 位），无字典攻击面，快哈希已足够（GitHub 同做法）；
  - 给备份码加 pepper（HMAC）：更强，但与 `ENCRYPTION_KEY` 轮换耦合，且当前无独立的 2FA 专用密钥；
  - 挑战令牌一次性消费：**未采纳**，因为客户端需要在同一挑战内重试 TOTP（改为"成功才消费"仍需客户端契约确认，见待办）。
- **取舍 / 兼容性**：
  - 已启用 2FA 的用户若再次点"开启"，现在收到 400 而非静默重置；前端只应展示开启入口一次（现有 UI 已按状态切换）；
  - 旧备份码在**首次使用**时自动升级，未使用的旧码保持密文直到被使用；
  - 一次性消费只作用于 `/auth/login-2fa`（认证入口）；`/2fa/disable`、`/2fa/verify`、`/2fa/verify-enable` 不记步长，避免"启用 2FA 的码不能立刻用于登录"这类体验倒退；
  - `TwoFactorLastStep` 是瞬时反重放计数，不参与备份导出白名单（`handler/backup.go`），恢复后会失效（可接受）。
## ADR-015 refresh 独立限流 + 并发宽限放宽到 2min

- **决策**：
  1. /api/auth/refresh 从 TwoFactorSpec（5 次/15min）中摘出，改用新增的 RefreshSpec（**60 次/15min**，atelimit.RefreshName）；TwoFactorSpec 保留其余 6 个 2FA/设备端点；
  2. service.ConcurrentRefreshGrace 由 **30s** 放宽到 **2min**；同时删除 middleware 包里那份从未被使用、且已与 service 版本重复定义的 ConcurrentRefreshGrace（消除常量漂移源）。
- **背景**：/auth/refresh 被挂在 2FA 暴力破解限流器上，等于让"正常令牌轮换"与"TOTP 试错"共享 5 次/15min 配额。access 只有 15min，单用户约 4 次/小时刷新；移动网络大量用户共享运营商 NAT 出口 IP，任一用户把配额用掉，整片区用户在剩余窗口内全部 429；前端把 refresh 失败当作登出处理，表现为"用着用着突然掉登录"（并连带触发重新登录 → 新设备验证码）。
- **替代方案**：
  - 按用户而非 IP 限流：能精确隔离，但 middleware.RateLimit 的 key 生成是 IP 语义，改造面更大，留待后续；
  - 直接关闭 refresh 限流：失去 DoS 兜底，不采纳；
  - 宽限期保持 30s：会把"移动端后台挂起后迟到的请求"误判为 token 重用并吊销全部会话，正是要修的问题。
- **取舍 / 兼容性**：
  - 响应契约不变（409/401 语义、messageKey 均未改），仅阈值与时限变化；
  - 60/15min 仍保留 DoS 约束：refresh token 是高熵随机串，不存在被爆破的现实风险，故按可用性优先；
  - 宽限期 2min 远小于 access TTL（15min），不影响"真实重用必须吊销全部会话"的语义；
  - 新增回归测试 TestRefreshBurstNotRateLimited（连续 8 次轮换不得 429），旧配置下第 6 次即失败。
## ADR-016 认证排障：会话墓碑 + 认证事件（authevents）+ cmd/diag

- **决策**：
  1. 会话置废时写入 `usersessions.revokeReason`（取值见 `model.Revoke*`：logout / rotated / password_changed / password_reset / email_changed / refresh_reuse / user_revoked / user_revoked_all / admin_revoked / expired）；
  2. 认证链路的**失败与吊销类**事件写双出口：stderr 结构化日志（`event=<类型>`，journalctl 可直接 grep）＋ `authevents` 集合（`at` 建 30 天 TTL 索引）；
  3. 429 命中时记录 `event=ratelimited spec=<限流器名>`（原本日志里只有状态码，无法区分是哪个限流器打的）；
  4. 新增只读排障命令 `cmd/diag`（`make diag ARGS="-user=..."`），按邮箱/`_id` 输出会话时间线与事件，并给出"掉登录"结论。
- **背景**：用户报"用着用着掉登录"时，日志只有 `method/path/status`，既不知道 429 是哪个限流器、也不知道 401 是因为登出、改密、refresh 重用还是 cookie 根本没发出来；`sessions` 也只有 `isActive/logoutAt`，看不出**为什么**被置废。排查只能靠猜。
- **替代方案**：
  - 只写日志不落库：journald 未开持久化或日志轮转后就查不到了（用户通常隔天才报障）；
  - 只落库不写日志：现场 `tail -f` / `journalctl -f` 看不到实时抖动；
  - 复用 `auditlogs`：那份记业务操作（谁改了谁），语义不同且查询路径不同，混在一起反而更难查。
- **取舍 / 兼容性**：
  - `authevents` 只记失败/吊销（成功登录不记），量级很小；TTL 30 天自动清理，无需人工归档；
  - 落库是 fire-and-forget（3s 超时 + 失败只记一行 warn），**不影响响应**，Mongo 抖动也不会让登录失败；
  - API 响应**未新增字段**：`handler.sessionJSON` 是显式字段集，`revokeReason` 只存在于库与日志中（避开客户端契约冻结）；
  - 新增集合意味着备份/恢复白名单不含它（`handler/backup.go`），排障数据不入备份，属预期。
- **怎么用**：
  - 现场：`journalctl -u <unit> | grep 'event='`（看实时，含 spec/reason/detail）；
  - 事后：`make diag ARGS="-user=someone@example.com -days=7"`（结论直接给"第几秒被谁以什么原因吊销"）；
  - 面：`make diag ARGS="-recent -hours=6"`（按类型统计，判断是否大面积）。

## ADR-017 IP 地域解析默认禁用（数据出境合规）+ 可替换的本地实现预留

- **决策**：
  1. `internal/ipregion` 新增 `NewDisabled()`：只识别本地 IP（`本地`），其余 IP 一律返回 `未知`，**不发起任何网络外呼**；
  2. `RegisterRoutes` 默认装配 `NewDisabled()`，仅当 `[security].ip_region_enabled = true`（环境变量 `IP_REGION_ENABLED`，优先级同其它配置）时才装配原来的 ipapi.co 客户端；
  3. 开关缺省 **false**，运维无需改任何配置，拉到新代码即停止出境；`deploy/furry-drama-be-neo.ini` 显式写出并注明合规原因。
- **背景**：登录、注册、设备确认、2FA 登录会把客户端 IP 内联发给第三方 `https://ipapi.co/<ip>/json/`（同步、5s 超时）来拼 `LastLoginRegion`。IP 属个人信息，向境外第三方 API 传递构成数据出境，需按合规要求先停用；后续计划换成本地离线库（如 ip2region 一类）查询。
- **替代方案**：
  - 直接删掉 `ipregion` 包与外呼代码：最彻底，但未来接本地库要重写四处调用点与字段语义；保留注入点更省事；
  - service 里传 `nil` 客户端：也能走 `未知` 兜底，但调用点分散在 4 处、`!= nil` 分支长期不被执行，容易在后续改动中被"顺手清理"掉；用显式 `NewDisabled()` 让同一条代码路径保持“活着”；
  - 默认开启 + 用 ini 关掉：需要每个部署改配置，漏改即继续出境，不合规风险高。
- **取舍 / 兼容性**：
  - 响应契约不变：`LastLoginRegion` 落库值变为 `未知`（本就是外呼失败时的兜底值），前端/API 无字段变化；
  - 新设备登录提醒邮件里的地域一行显示 `未知`，不影响发送与其它内容；
  - 关闭后不再有 5s 外呼，认证路径少一个外部故障点（缓存未命中时的登录延迟随之消失）；
  - 少量历史数据仍是真实地域，不做回填（回填反而需要再次出境查询）。
- **怎么接到本地实现**：把 `register_routes.go` 里 `ipregion.NewDisabled()` 换成 `ipregion.NewClient(本地查询)`（`fetch` 签名 `func(ctx, ip) string`，返回 `country · region · city` 风格的字符串），并为本地查询函数补单测；`NewClient` 的 LRU（1000 条 / 24h TTL）会继续生效，service 侧零改动。

## ADR-018 IP 地域数据源切换纯真：云市场 API + czdb 离线库（可切换/兜底）

- **决策**：
  1. 外呼数据源由 ipapi.co 换成**阿里云云市场纯真 IP 地域 API**（cmapi00053387，`GET https://cz88geo.market.alicloudapi.com/search/ip/geo?ip=<ip>`，鉴权 `Authorization: APPCODE <code>`，境内服务）；AppCode 走 `[security].ip_region_appcode` / `IP_REGION_APPCODE`；
  2. 新增**纯真离线库 czdb** 数据源（`github.com/tagphi/czdb-search-golang`，MEMORY 模式，构造期预热避免懒加载竞态后即释放文件句柄），`[security].ip_region_czdb_path_v4` + `ip_region_czdb_path_v6` 分别指定 IPv4/IPv6 的 .czdb 库文件路径，密钥 `ip_region_czdb_key` 两库共用；本地查询**无网络外呼**，查询按 IP 协议路由到对应库；
  3. `[security].ip_region_provider`（`IP_REGION_PROVIDER`，缺省 `aliyun`）选择首选数据源；**另一数据源配置齐全时自动兜底**：首选返回 `未知`（外呼失败/IP 未命中）时改走它，封装在 `ipregion.NewConfiguredClient`；
  4. 输出统一为 `country · province · city · districts` 风格。实测官方 czdb 输出为 `国家–省–市[–区]<TAB>归属描述`（– 为 en-dash U+2013，列选择为 0 时 lib 直接返回 otherData）：取首个 tab 段按 – 拆段、丢弃归属描述；兼容 geo mapping 列形态（tab 分隔列取前 4 列非空）。阿里云 API 取 data 四字段，缺失的区县会返回字面 `未知`，与空值一并跳过。
- **背景**：ADR-017 停用的 ipapi.co 是无 SLA 的免费境外服务；需求回归后选定纯真系数据源：云市场 API 精度高（区县级）但按量计费且依赖外呼，czdb 离线库免费无外呼但需人工下载/更新库文件。两者互补，故做成可切换 + 兜底而非二选一。
- **替代方案**：
  - 只接云市场 API：外呼失败/欠费即全量 `未知`，无兜底；
  - 只接 czdb：v4/v6 双库、需定期更新，忘记维护则长期陈旧；
  - 保持 ipapi.co：境外服务，数据出境合规问题依旧。
- **取舍 / 兼容性**：
  - `ip_region_enabled` 语义与缺省值不变（ADR-017 仍成立）：默认关闭，开启才外呼/查库；开启但未配置任何数据源时保持禁用态并告警；
  - `LastLoginRegion` 格式仍是 `·` 拼接字符串，service/handler/API 契约零变化；区县级比旧 ipapi.co 多一列区县；
  - czdb 仅配一个协议的库时，另一协议 IP 记 `未知`（可由 aliyun 兜底）；
  - czdb 搜索器生命周期与进程一致（MEMORY 模式全量入内存，v4+v6 约几十 MB），不做热更新，更新库文件后重启服务生效；
  - 单行形态的启发式（首段含 `–` 或 tab 段 <3）用于区分实测形态与假想的 geo mapping 列形态，若未来换用列形态库版本需以真实样本复核 `formatCzdb`。
- **怎么配**：ini `[security]` 段（模板见 `deploy/furry-drama-be-neo.ini`）或同名大写环境变量；AppCode 在云市场控制台获取（https://market.aliyun.com/detail/cmapi00053387），czdb 密钥随库文件由纯真官方下发。真实数据源冒烟：`internal/ipregion/local_smoke_test.go`（环境变量门控，默认跳过）。

## ADR-019 认证链路安全加固：注销定点写 / 设备令牌 / 原子限流键 / 码位防覆盖

- **决策**（六项均为纯服务端改动；安全审计 BUG-R2 系列的修复落地）：
  1. **注销申请只定点写一个字段**：`request-deletion` / `cancel-deletion` 改用 `UserRepo.SetDeletionRequestedAt`（`$set deletionRequestedAt`），不再对中间件投影加载的 user 做整文档 `Save`。`publicProjection` 不含 `password/twoFactorSecret/twoFactorBackupCodes/loginAttempts/lockUntil`，整文档替换会把它们覆写成零值，一次"申请注销"就会静默销毁凭据（2FA 账号永久锁死、宽限期内无法再取消，7 天后即被物理清除）；
  2. **"已知设备"改由设备令牌判定**：新签发 `fdt-device` cookie（httpOnly、secure=prod、sameSite=lax、365d、256 位随机值），会话文档存其 sha256 哈希（`usersessions.deviceTokenHash`）；login 的已知设备判定只比对 `cookie ↔ deviceTokenHash`，**不再比对 User-Agent**（客户端完全可控、可枚举重放，CWE-290：泄露密码者重放 UA 字符串即可绕过邮件验证屏障拿到完整会话）。refresh 轮换延续旧会话的哈希；
  3. **凭证/邮件类限流 key 绑定目标邮箱**：`auth / twoFactor / passwordReset / emailVerify` 四个 spec 的计数 key 在请求体带 `email` 时改为 `spec:邮箱`（无邮箱体的挂载回退 IP key）。来源 IP 可经伪造代理标头轮换（CWE-348），纯 IP key 在轮换下退化为无限流；绑定邮箱后对同一账号的猜测无论换多少来源 IP 都共享同一计数桶；
  4. **验证码 Mint 防跨用户覆盖**：`code.Store` 新增 `SetFresh`/`Mint`，全部签发点（login/register/change-email/resend/verify-device）改用 `Mint`：6 位码是全用户共享的 900k 命名空间，旧 `Set` 静默覆盖同码条目会把攻击者已知的 code 解析到别的账号（设备码链可据此接管）；mint 保证不覆盖任何未过期条目。尝试计数等原地写回仍走 `Set`；
  5. **登录态字段定点更新**：login / confirm-device-login / login-2fa 的登录成功簿记改走 `UpdateDeviceInfoAndLogin`（既有但此前零调用的四字段 `$set`）+ `UpdateVerified` / `UpdateTwoFactorBackupCodes`（新增），消灭整文档替换回滚并发密码轮换的竞态（旧哈希复活、吊销前签发的会话存活）；超管 `change-email` 同步改为 `SetEmailPendingVerification`（定点），不再清空 2FA 密文；
  6. **2FA 无凭据恢复通道显式化**：`/2fa/disable` 在存储的 secret 与备份码均为空（配置完整性损坏，如历史版本曾覆写）时，允许持有效会话的所有者直接关闭 2FA 重新启用（审计事件注明 "no verifiable credential stored"）；正常账户行为不变。此前该状态只能靠 pquerna hotp 对空密钥的 HMAC 恰好校验通过的"意外后门"恢复。
- **背景**：OpenVuln 审计（快照 3058134）确认上述缺陷均可端到端利用：注销流程凭据清零（BUG-R2-C1-A1-H1）、UA 重放绕过设备验证（A3-H3）、设备码喷洒不可见（A3-H1）、IP 轮换击穿限流族（C2-A3-H2）、验证码跨用户覆盖（A3-H2/C1）、登录簿记竞态复活旧密码（A1-H4）、2FA 账号不可恢复（A1-H2）。其中锁定计数原子化（C2-A3-H3）已在 cfad7fc 单独修复，本批不含。
- **替代方案**：
  - 设备码/邮箱验证码改高熵令牌或按账号绑定提交标识：更彻底，但需前端契约改动，未采纳（后端单独可落地优先）；
  - confirm-device-login 前置 altcha：同样需要前端配合，未采纳；本批先落 miss 留痕（`device_code_miss` 认证事件，stderr + authevents，按 IP 节流落库），喷洒在排障链路可见，根治留待前端契约演进；
  - 注销申请改软删除字段快照：超出必要范围，`$set` 单字段已消除全部覆写面。
- **取舍 / 兼容性**：
  - **新增 cookie `fdt-device`**：浏览器自动携带，前端零改动；旧会话无 `deviceTokenHash` → 首次登录按新设备处理（走一次邮箱验证码后写入），fail-closed 属预期一次性摩擦；
  - 清 cookie / 换浏览器 → 重新走一次设备验证码（新令牌）；"记住设备"语义不变；
  - 邮箱绑定限流使"对同一账号"的 429 与来源无关：NAT 共享出口的多用户各自账号互不影响（比旧 IP key 更友好）；攻击者可在 15min 窗口内对任意账号打满 5 次，与账号锁定（5 次/30min）同量级，属预期；
  - `reset-password` / `change-password` / 2fa 管理 / `confirm-device-login` 等无邮箱体端点仍按 IP key（行为不变）；
  - Mint 在连续 100 次冲突（概率≈0）时回退 `Set` 保证可用性；
  - `SetDeletionRequestedAt(nil)` 写 BSON null，与 `*time.Time` 零值解码及 `FindDeletionRequestedBefore`（`$ne: nil`）语义一致；
  - 注销申请/取消失败现在如实返回 500（旧实现吞错返回 200 但未落库）。

## ADR-020 users.email 成为可选字段（稀疏唯一索引 + 迁移）

- **决策**：`users.email` 改为**可选字段**：`model.User.Email` 的 bson 标签加 `omitempty`（文档缺省该字段即"未绑定邮箱"）；`users.email_1` 唯一索引迁移为 **unique+sparse**（迁移 `email_unique_sparse_v1`：drop 旧非 sparse 索引 + `$unset` 存量 `email:""`/null，随后 `indexes.Ensure` 按新 spec 重建）。**写入口径铁律：不得写 `email:""`**，空串是"字段存在"，稀疏索引仍对其计唯一性；有无邮箱以字段缺省为准。
- **背景**：外部登录（QQ 互联等）发号路径的用户没有邮箱；非 sparse 的 email 唯一索引使第二个无邮箱用户必然撞唯一约束。为 QQ 登录上线做数据结构预留（2026-11，应用审核中，登录链路另行落地）。
- **替代方案**：
  - 占位邮箱（`<openid>@qq.connect.…` 占位 + 按邮箱域判定"无邮箱"）：可行，但引入保留域防冒占、UI 展示噪音与清理规则，被"文档直接缺字段"取代；
  - partial 唯一索引（`{email: {$gt: ""}}`）：同样要 drop 重建，且"空串=无邮箱"的口径不如"缺字段"直观。
- **取舍 / 兼容性**：
  - 既有用户数据零改动（真实邮箱不受影响）；`email` 的 JSON 输出契约不变（缺省输出 `""`），前端按空值展示"未绑定邮箱"；
  - 启动顺序 `migrate.Run` 先于 `indexes.Ensure`（cmd/server），drop→重建存在瞬时唯一性空窗，单实例启动期可接受；已 sparse 的索引不会被 drop（迁移幂等可重入）；
  - 清理条件 `$in: ["", null]` 同时匹配缺字段文档（`$unset` 对其是 no-op）；
  - 备份导入（`cleanBackupDocs` 只保留源文档已有字段）天然兼容缺字段文档；
  - `SetEmailVerifiedAndEmail` / `SetEmailPendingVerification` 等显式 `$set email` 的写入口只从 change-email 链路与 useradmin CLI 取已校验非空邮箱，不破坏不变量。

## ADR-021 CreateSingle 必填缺失 500 → 400（EPS0038）+ 5xx site 指向真实调用点

- **决策**：
  - `POST /api/episodes/:id/episodes`（CreateSingle）必填校验对齐同文件 `Create`（EPS0020）固定契约：`title` 为空/非字符串或 `episodeNumber` 字段缺失 → **400 `EPS0038`**，消息聚合 mongoose 风格 ``Path `title` is required., Path `episodeNumber` is required.``；`episodeNumber` 仍只校验字段存在性（值不校验），与旧行为一致；
  - errors 包导出 `CallerSite`、新增 `Abort500SiteC`（显式 site 的 500 出口）；`Abort500C/AbortErrC/AbortCoded/AbortKeyed/AbortWithAppError` 的 `callerSite(1)` 自指修正为 skip=2；episodes 的共享助手 `serverError` 以 `CallerSite(2)` 抓真实调用点转递。site 仅入 5xx 日志，不进响应体，对外契约不变；
  - `docs/gen_errors_json.py` CTORS/解析同步支持 `Abort500SiteC`（参数整体后移一位）。
- **背景**：线上 EPS0037 排障受阻：该码是 episodes 模块 60 处共用的 500 兜底，5xx 日志 site 恒为 `apperror.go:252`（skip 自指）；CreateSingle 必填缺失走 catch-all 时传入的 `err == nil`，日志连 `cause` 都没有（`duration_ms=1` + 无 cause 即此特征），参考号无法定位到具体原因。同文件 `Create` 早已是 400，二者契约不一致。
- **替代方案**：
  - 保留 500 仅补哨兵 cause：日志可读但语义错误（客户端错误回 5xx，污染告警与 5xx 日志）；
  - 每字段一个新码（EPS0038/39）：与 Create 的"单调用点聚合 msgs"风格不一致，被单码方案取代。
- **取舍 / 兼容性**：
  - 前端零改动：`addSingleEpisode` 对错误统一走 `formatApiError`（message + 编号拼装，无状态码分支），400 与 500 展示路径相同；
  - 「非法 id → 500」等其余 500 固定契约不动（这些路径 cause 非空，日志本就可读）；
  - 修正后 EPS0037 的 5xx 日志带真实 `site`（如 `episodes.go:1072`）与非空 `cause`，nil-err 调用点已清零；
  - 错误码注册表新增 EPS0038（工作树修改按 HEAD 扫描，需提交后重跑 `python3 docs/gen_errors_json.py` 刷新）。

## ADR-022 认证锁定预算前置占用 + 审核闸门补洞（OpenVuln BUG-R2 第二批修复）

- **决策**（六项；安全审计 BUG-R2-C1/C2 系列的修复落地）：
  1. **登录/2FA 锁定预算改为"先占名额再校验"**：新增 `UserRepo.TryIncLoginAttempts`（单文档条件更新：未锁定且未达阈值才 `$inc` 并在占满时同步上锁），`Login`（bcrypt 比较前）与 `Login2FA`（第二因素猜测前）改为先占名额，占不到直接拒绝（AUT0043 / DEV0016 423），不再走"读快照 → IsLocked → 校验 → 事后 IncLoginAttempts"。原 check-then-act 窗口（CWE-367）使并发请求的猜测预算从 5 次膨胀到可达并发数（实测数百/30min 周期），并使密码路径附带 C×250ms 的 bcrypt CPU-DoS 放大面；
  2. **凭证类限流 key 绑定 `identifier`**：`emailFromBody` 优先取请求体 `identifier`（login / login-2fa 的实际认证字段，email 仅旧客户端回退），无 `identifier` 时回退 `email`（passwordReset / emailVerify 等端点行为不变）。此前攻击者用 `identifier` 认证的同时轮换随机 `email`，每请求各得一个新桶，AuthSpec / TwoFactorSpec 的 5 次/15min 完全失效（实测 900× 放大）；反向地，5 个垃圾请求携带 `email=<受害者>` 即可再生式 429 锁死旧契约客户端的登录/2FA 完成；
  3. **创作者版本回滚强制回 pending**：`versions.Rollback` 对 `role=creator` 从快照 `$set` 中剥除 `reviewNote/reviewedBy/reviewedAt/pendingChanges/hasPendingChanges/pendingChangeSummary` 并强制 `reviewStatus=pending`；admin/superadmin 回滚保持原语义。此前快照逐字 `$set` 可把管理员已拒绝下架的剧集直接翻回 `approved`（推翻处置 + 伪造历史审核归属），或复活/清空审核队列条目；
  4. **审核 approve 绑定内容版本**：`PUT /review/approve/:id` 请求体新增可选 `expectedUpdatedAt`（管理员所见内容的 `updatedAt` 毫秒时间戳）；提供且与当前不符 → 409 REV0007，强制重新查看。0/缺省跳过校验（向后兼容；前端接入后应必传）。封堵"管理员查看后、审批前创作者改写正式字段或整体替换 pendingChanges"的 TOCTOU；
  5. **创作者单集 platformLinks 门禁**：单集集合无审核字段（无 pendingChanges 等价物），创作者写入的播放链接会绕过审核直接公开到已过审剧集详情页并随追更通知/邮件广播。`CreateSingle` / `UpdateSingle` 对 `role=creator` 且请求体携带非空 `platformLinks` 返回 403 EPS0039；编号/标题/排期等常规字段与管理员操作不受限（与剧集级链接必须走审核的既有信任决策对齐）；
  6. **生产 trust-all 代理标头启动告警**：`!IsDev` 且信任代理标头生效、`trusted_proxies` 未配置时，启动打 `[SECURITY WARN]`（沿用 WeakSecret/InsecureOrigins 告警模式，不阻止启动）。trust-all 下任何能直连本进程的客户端都可轮换 CF-Connecting-IP/XFF：所有 IP 维度限流桶按请求轮换失效、审计/新设备邮件 IP 归因可被伪造。配套部署加固：新增 `deploy/nginx.conf.example`（反代覆盖写入代理标头 / CDN 回源网段限制两种形态），`run.sh` 与 systemd 注释的 TCP 默认监听从 `0.0.0.0:5000` 收紧为 `127.0.0.1:5000`；ini 模板注明 trusted_proxies 防不住"经本机反代透传的伪造标头"。
- **背景**：OpenVuln 审计（快照 0bfa8b2）确认上述缺陷可端到端利用/复现：2FA 锁定竞态（BUG-R2-C1-A1-H2）、密码登录锁定竞态（BUG-R2-C1-A4-H2）、限流 key 轮换绕过（BUG-R2-C1-A1-H1）、回滚推翻下架（BUG-R2-C2-A1-H1）、approve TOCTOU（BUG-R2-C2-A1-H2）、单集无审核发布（BUG-R2-C2-A1-H3）、IP 信任装配（BUG-R2-C1-A4-H1）。
- **替代方案**：
  - 锁定计数改 Redis/分布式锁：超出单实例语义（ADR-009），单文档条件更新已足够；
  - 单集引入完整 pendingChanges 审核流：需要新集合字段 + 审核队列改造，超出最小修复；先按报告建议只封链接发布面（标题为纯文本、bluemonday 已剥 HTML），后续如需再演进；
  - approve 改内容哈希/ETag 锁定：`updatedAt` 已是审核队列渲染并回传的字段，毫秒时间戳绑定即可满足，前端接入成本最低；
  - trust-all 改为启动致命：会阻断未配置 trusted_proxies 的存量部署平滑升级，先告警（与弱密钥/CORS 占位同策略）。
- **取舍 / 兼容性**：
  - 占名额语义下，**正确密码签发 2FA 挑战也计入名额**（既有"签发前不清零"契约的延伸）；连续 5 次只签发挑战不完成 2FA 会触发 30min 瞬态锁（正常用户单次登录即被 Login2FA/Login 成功路径的 ResetLoginAttempts 清除，仅在反复弃登录时可见）；2FA 失败响应由"第 5 次起 423"变为"第 6 次起（名额占满时）423"，对外错误码 DEV0016/DEV0017、AUT0043/AUT0045 均未变；
  - 限流 key 变化使既有按 email 预填的桶失配一次（新桶从满额开始），攻击面修复优先，属预期；
  - 创作者回滚现在会把已过审剧集打回 pending（管理员需重审），这是"创作者发起的任何内容变更都回 pending"契约（Update 已如此）的补全，管理员回滚不受影响；
  - `expectedUpdatedAt` 为新增可选字段：现有前端不传则行为与旧版一致（审核绑定暂不生效），属灰度兼容设计；
  - EPS0039 / REV0007 为新增错误码（已入 `docs/errors.json` 注册表）。

## ADR-023 SVG 图标包功能整体移除（前端图标收敛 Font Awesome）

- **决策**：删除 `/api/icons` 图标管理子域与全部 SVG 图标链路（2026-11）：
  - 整文件删除 `internal/handler/icons.go`、`internal/repository/icon.go`、`internal/upload/svg.go`（含 deny-list SVG 内容清洗；`POST /icons/upload` 此前已注释停用，本次物理删除）；
  - 主题域收窄为壁纸单槽：移除 `Theme.Icons` 字段与 `sanitizeThemeIcons`/`themeProtectedIconKeys`/`themeIconsOr`，`ThemeType` 收敛为 `wallpaper|legacy`，删除 `Themes.UploadIcon` 与 `/upload-icon` 注册；`PUT /selection` 不再接受 `iconsThemeId`（静默忽略），`GET /my/selection` 不再输出 `iconsTheme`/`iconsIsDefault`；
  - 用户侧 `themeIconsId`/`themeApplyIcons` 停写：`UpdateThemeSlots` 收敛为单壁纸槽（顺带 `$unset` 两个残留字段），`ClearThemeReferences` 对壁纸/旧字段命中即回收背景偏好，孤立的 `themeIconsId` 残留仅清字段、不动背景偏好；
  - 配置与落盘：`IconsDir`（ini `icons_dir` / env `ICONS_DIR`）、`upload.SetIconsDir`、启动建 `uploads/icons` 目录全部移除。
- **背景**：前端图标引擎已移除、组件图标写死 Font Awesome（`ThemeColorPicker` 只写 `wallpaperThemeId`），读取链路与上传端点均无消费方；deny-list SVG 清洗无成熟 Go 库可替换，同 origin 服务用户上传 SVG 的存储型 XSS 面随功能死亡一并消除（删除即最硬的防护）。
- **替代方案**：
  - 保留 `GET /icons/list|all` 读取链路兼容存量图标主题：前端已无图标引擎，无消费方，纯死代码；
  - 数据迁移清洗存量 `themes.icons` 子文档与 `icons` 集合：字段已无读取方，存量数据无行为影响，不值得一次性迁移（`icons` 集合可择期手工 drop）。
- **取舍 / 兼容性**：
  - API 形状变化：主题 DTO 与选择接口不再输出 `icons`/`iconsTheme`/`iconsIsDefault`，`themeType` 不再出现 `full|icons`；当前前端仅消费壁纸槽，零改动；
  - 旧客户端携带 `iconsThemeId`/`applyIcons` 请求键被静默忽略（不报错、不生效）；存量用户文档的 `themeIconsId` 残留被忽略，下一次主题选择变更时随 `UpdateThemeSlots` 清除；
  - 错误码 ICN0001-0016、THM0015/0025/0076/0077 随代码删除成为空洞（取号规则不受影响：新码仍取当前最大序号 +1）；注册表按 HEAD 扫描，提交后需重跑 `python3 docs/gen_errors_json.py` 刷新；
  - 磁盘 `uploads/icons/` 不再由服务端创建，存量图标文件失去服务端回收通道（Delete 端点已删），需要清盘时手工删除目录。

## ADR-024 三处轮子换现成件：fieldcrypto AES-GCM、UA 解析 mssola、调度 robfig/cron

- **决策**（轮子盘点后的三项替换）：
  1. **fieldcrypto 改 AES-256-GCM + fail-closed**：新数据 `enc2:<nonce hex>:<ct hex>`（AEAD 带认证标签）；`EncryptField`/`DecryptField` 签名改为 `(string, error)`，失败返回错误，修复旧版 EncryptField 在 key/rand 错误路径上**静默返回明文落库**的 fail-open 设计缺陷；存量 `enc:` CBC+PKCS7 只读兼容（DecryptField 按前缀分派），无前缀明文透传兜底；死代码 EncryptArray/DecryptArray 删除；
  2. **UA 解析换 github.com/mssola/useragent v1.0.0**（上游最新 tag 即 v1.0.0，v2 不存在）：`ParsedUA`/`BuildDeviceInfo` 契约不变，OS 名归一（Mac OS X→macOS、iPhone OS→iOS），DeviceModel 用其 Model() 提取；新增 parseuseragent_test.go（旧版 192 行无测试）；
  3. **调度换 github.com/robfig/cron/v3**：三个任务改墙钟 cron spec（'0 * * * *' / '0 3 * * *' / '0 6-18/6 * * *'），注销清理从「启动后延迟 6 小时再每 6 小时」改为对齐墙钟 6/12/18 点整，只在固定时刻触发，天然避免重启瞬间批量删除；Recover chain 保证单次任务 panic 不终止调度器；ctx 取消 → Stop 并等待在跑任务收尾。
- **背景**：轮子盘点确认：旧 EncryptField 存在 fail-open（错误路径静默存明文，实际经 FieldKey 派生不可达但设计错误）；旧 UA 解析 192 行正则无测试且需持续追新 UA 特例；旧 cron 为手写 Timer 对齐循环。
- **替代方案**：
  - fieldcrypto 用 Tink：重依赖，stdlib GCM 已是「现成件」，无需引入；
  - UA 换 mileusna/useragent（v1.3.5）或保留手写：mssola 与 mileusna 均多年未实质更新，且旧手写版的 Safari 26→macOS 版本映射等 2025 特例任何现成库都不跟踪；UA 解析在本项目只是兜底（前端 utils/deviceInfo.js 上报的 deviceInfo 优先），口径降级可接受，选 API 更干净且有 Model() 提取的 mssola；
  - 存量 enc: 一次性重加密迁移：行为无差异（双前缀自动分派），暂缓，可择期补 migrate 条目。
- **取舍 / 兼容性**：
  - EncryptField/DecryptField 签名变化涉及 7 处调用点：twofactor 新增 TFA0017（setup 加密失败）/TFA0018-0020（三处解密失败）如实 500，device 新增 DEV0018，备份码解密失败按未命中处理（数据兼容路径，不加码）；
  - enc: 只读兼容意味着 CBC 解密代码将随存量数据长期保留；是否一次性重加密由后续 migrate 决定；
  - UA 口径变化：旧版特例不再保留，桌面端 DeviceModel 为空、OSVersion 来自 mssola 的 OSInfo（如 Windows 10.0），客户端上报优先，兜底差异仅影响未上报 deviceInfo 的登录；
  - 注销清理触发时刻从「启动相位」变为墙钟 6/12/18 点整（部署时区语义）；错误注册表按 HEAD 扫描，提交后需重跑 `python3 docs/gen_errors_json.py`。

## ADR-025 UA 解析改用 mileusna + CBC 存量迁移完毕、fieldcrypto 移除 CBC

- **决策**：
  1. **UA 解析从 mssola/useragent（ADR-024 的过渡选择）改为 github.com/mileusna/useragent v1.3.5**：其 OS 常量与既有统计口径一致（macOS/iOS/Android/Windows 原生输出，无需归一化映射），Device 字段直接给出 Android 机型 / iPhone / iPad（mssola 靠 Model() 的部分由它覆盖）；`ParsedUA`/`BuildDeviceInfo` 契约不变；
  2. **新增启动迁移 fieldcrypto_gcm_v1**：把 users.twoFactorSecret 与 twoFactorBackupCodes 数组中的存量 enc:（AES-CBC）条目一次性重加密为 enc2:（AES-GCM）。迁移跑在流量之前（cmd/server：migrate.Run → 启动服务），解密失败（key 不符/密文损坏）中断启动，静默跳过会把故障推迟到 2FA 使用时刻；幂等可重入（settings 标记控制，崩溃重跑只处理剩余 enc: 文档）；
  3. **fieldcrypto 移除 CBC 兼容**：DecryptField 遇 enc: 前缀返回错误（迁移遗漏即 fail-closed 暴露），pkcs7Unpad 与 CBC 分支删除；EncryptField 的 enc: 前缀幂等豁免同步移除（enc: 开头的输入按普通明文加密）。迁移自带的 decryptLegacyCBC 仅存于 migrate 包：迁移代码需要永久理解旧格式，运行时代码不需要。
- **背景**：ADR-024 曾以 mssola v1.0.0（上游 2018 年后无 tag）过渡并暂缓存量重加密；本次确认 mileusna 口径更贴合且版本维护更近，双前缀兼容的长期成本（CBC 代码永久保留在运行时）大于一次性迁移成本。
- **替代方案**：
  - 运行时保留 CBC 双前缀分派：迁移代码与运行时代码长期并存，维护面无谓扩大；
  - sitecontents email.pass 一并迁移：全库无任何代码对它调用 EncryptField（fieldcrypto 旧注释中的 email.pass 用途系历史遗留，已修正），无 enc: 数据可迁，不纳入。
- **取舍 / 兼容性**：
  - 部署顺序安全：新版二进制首次启动即执行迁移，迁移完成前不接流量，运行时无 CBC 不会读到旧格式；
  - UA 口径：mileusna 的 OSVersion 为字符串、Windows 报 NT 版本号（Win11 显示 10.0），客户端上报 deviceInfo 优先，兜底差异有限；
  - 无新增错误码，errors 注册表不变。

## ADR-026 Altcha PoW 挑战算法从 SHA-256 切换 Argon2id（老设备兼容）

- **决策**：`CreateCaptcha` 改签发 Argon2id 挑战（官方 altcha-lib-go `DeriveKeyArgon2id`：cost 1、memoryCost 16384 KiB、parallelism 1、keyLength 32）；难度由确定性 counter=0 模式承载：keyPrefix 取 counter=0 派生键的前 16 字节，求解恰好等于 1 次内存困难运算。`VerifyAltcha` 按挑战携带的 algorithm 分派 KDF（Argon2id → argon2id；SHA 系列保留，兼容发布过渡期 ≤5min 在途的旧挑战）。前端在 widget 初始化前注册 `altcha/workers/argon2id?worker`（`$altcha.algorithms.set('Argon2id', …)`；widget 主构建不含 Argon2id，键名与后端 algorithm 字符串精确匹配）。
- **背景**：widget 的 SHA 求解依赖 `crypto.subtle`（WebCrypto），仅在 HTTPS 安全上下文可用，老设备/非 HTTPS 部署直接求解失败；Argon2id 求解走 widget 的 hash-wasm WASM，无 WebCrypto 依赖。同时 SHA-256 PoW 可被 GPU/ASIC 轻易并行加速，Argon2id 的内存困难性天然抵抗硬件加速。旧参数（SHA-256 cost 10000 + keyPrefix "00"，期望 256 次 × 1 万轮哈希）在老设备上耗时过长。
- **替代方案**：
  - 非确定性挑战（keyPrefix 固定 "00"，期望 256 次尝试）：Argon2id 下老设备需约 256 次 KDF，耗时分钟级；若压低 memoryCost（1MB 级）来换速度，内存困难性名存实亡；
  - 保持 SHA-256 仅降 cost：WebCrypto 依赖仍在，治标不治本；
  - memoryCost/parallelism 不显式下发（靠两端缺省值）：Go 库缺省 64 MiB 与 widget 缺省 16 MiB 不一致，字段缺失时两端 KDF 参数错位、验证恒失败，故必须显式携带（测试锁定 JSON 含 `"memoryCost":16384`/`"parallelism":1`）。
- **取舍 / 兼容性**：
  - 求解工作量从「≈256 × 10k SHA-256」变为「1 × Argon2id(16 MiB)」：桌面 ~50-150ms，老设备 ~0.3-1.5s；widget 对 Argon2 内存不足默认自动减半并发重试（retryOnOutOfMemoryError 缺省 true）；
  - 服务端成本：签发与验证各 1 次 Argon2id（~20ms 级）。签发端已有 60/min/IP 限流、各验证端点独立限流，CPU 放大面可控；
  - **部署顺序：先前端后后端**。前端先行：新前端保留 SHA worker（内置），旧后端的 SHA-256 挑战照常求解；后端先行：旧前端拿 Argon2id 挑战会抛 "Unsupported algorithm"，验证码不可用直至前端发布；
  - 过渡期旧版签发的 SHA-256 挑战仍可验证（TestAltchaLegacySHAChallengeStillVerified）；未知算法因挑战 HMAC 签名失效 fail-closed（TestAltchaUnknownAlgorithmRejected）；
  - 前端求解需 WASM 支持（Chrome 57+/Safari 11+/Firefox 52+，约 2017 起）；本次切换的目标正是绕开 SHA 路径的 crypto.subtle（HTTPS 限定）依赖，两语义不同、非替代关系；
  - `GET /auth/captcha` 响应 parameters 新增 memoryCost/parallelism 字段，API.md 已同步。

## ADR-027 剧集写路由移除 Altcha 门禁（EPS0040-0042 下线）

- **决策**：三条剧集写路由不再校验请求体 `altcha`，即 `PUT /episodes/:id`（Update）、`POST /episodes/:id/episodes`（CreateSingle）与 `PUT /episodes/single/:id`（UpdateSingle）。`handler.Episodes` 删除 `VerifyAltcha` 字段，`NewEpisodes` 去掉验证器注入参数；前端 `AdminEpisodes` 编辑页同步移除 `CaptchaWidget` 与 `adminEpisodes.captchaRequired`。认证域（登录/注册/找回密码/重发验证/改邮箱）、友链申请、反馈、举报的 Altcha 保持原样。
- **背景**：门禁于 2026-11-22（5b139c4）作为「高广播面写入」防护补入，起因是这三条路由会触发追更通知与邮件广播。调用方位于登录、creator 角色保护与 CSRF 之后，PoW 的边际收益有限。门禁同时误伤了不带 payload 的合法调用方：单集拖拽排序保存（`persistSingleEpisodeOrder`，经 Refine `useCustomMutation` 只发 `episodeNumber`/`episodeLabel`）恒 400 `EPS0040`，排序无法落库。
- **替代方案**：
  - 保留门禁，只给排序保存补 payload：已知调用方可修，新增调用方仍会踩同一隐式契约，且每次成功提交后都要等新一轮 PoW 求解才能再次保存；
  - 改挂 per-endpoint 限流替代 PoW：限流只约束频次，对已登录创作者而言信任模型与现状一致，防护收益有限。
- **取舍 / 兼容性**：
  - 向后兼容：旧客户端多带的 `altcha` 字段被忽略，带 payload 的请求照常成功；
  - 追更邮件滥用面：已登录创作者可绕过 PoW 触发广播，仍受 `emailNotifyCooldown`（同剧集/集号/事件 1h 去重）与全局限流约束；
  - EPS0040/0041/0042 随调用点删除成为空洞。它们是该前缀的最大序号，下一个新增 EPS 码按「最大序号 +1」会从 EPS0040 复用，需避开历史码时从 EPS0043 起取号；注册表 `docs/errors.json` 已重生成（748→745）。

## ADR-028 创作者单集播放链接单独审核

取代 ADR-022 的单集链接写入门禁。新增、替换及清空都暂存于单集的 linkReview。公开详情和追更通知仅使用 platformLinks。管理详情通过 manage=1 鉴权并跳过公共缓存。管理员对指定 revision 决策，版本过期返回 409。拒绝保留原因和草稿，通过才原子替换正式链接。其他单集字段及管理员直接编辑流程保持原有权限。先部署后端，无需迁移存量数据。

## ADR-029 安全审计加固批次（认证预算/吊销纪元/放大面钳制）

2026-12 安全审计（79 findings）后对全部 high 与 medium 的落地修复，按根因分组：

- **密码再认证预算统一**：全部 `auth.Compare` 再认证路径（改名/改密/注销/改邮/超管改邮/2FA 开关与关闭与校验/passkey 管理/admin verify-password）在比较前经 `service/reauth.go` 的 `ReserveReauthBudget` 原子占用登录失败预算（IsLocked 423 → TryIncLoginAttempts 423），通过后 `CompleteReauthBudget` 清零——与登录路径同源，消除"被窃会话的无预算密码神谕"（F-81cab092be/X-69c1b93830/F-8f01f4a3e8/X-8c4539699f/X-366fdd0a55/X-fbc4e07083）。
- **吊销纪元（revocationEpoch）**：`DeactivateAllByUser` 唯一咽喉处同步推进 `users.revocationEpoch`；refresh 插入后栅栏（refresh.go）与登录签发栅栏（IssueSession 新增 `credCheckedAt` 参数 + 插入后复核，AUT0115）以 passwordChangedAt ∪ revocationEpoch 双信号拦截"吊销扫描与插入竞态"（X-a3b1f5f82e/X-21f6aa2c74/X-23bf32c411）。改绑邮箱成功时同 `$set` 推进 passwordChangedAt，userID 绑定的旧重置链接一并失效（X-693826fc67）。
- **改密/重置驱逐 WebAuthn 凭据**：ChangePassword/ResetPassword 追加 `Passkeys.DeleteByUser`（X-b8dfed85ed）；`UpdatePassword` 同步 `$unset loginAttempts/lockUntil`——身份已验证的所有者动作释放第三方恶意刷出的登录锁（X-823d24948a）。
- **限流挂载修复**：PasswordResetSpec.Mounts 补 `/users/login-name` 与 `/admin/verify-password`（F-cad7de224c/X-fbc4e07083）；NoRoute 的 `/api/*` 未命中流量过独立全局限流桶 + apiusages 加 updatedAt TTL（180 天）+ 未命中路径固定 `<unmatched>` 标签（X-5fb176407d/F-2835d03665）。
- **SSE 会话绑定**：sse-ticket 的 jti 携带签发时会话 tokenHash，verify 与 10s 轮询循环双重复核会话存活——SSE 不再是会话吊销的常驻旁路（X-d3dfc4a1d5/X-fb2f0c99a3）。
- **审核绑定强制**：剧集 approve/reject 的 `expectedUpdatedAt` 从可选改为必传（缺失 400 REV0012，不匹配 409 REV0007）；主题 approve 增加同一绑定（THM0079/THM0080）+ status 条件写；主题 owner 写路径（Update/Delete/Submit）全部条件化（`FindOneAndUpdateWhere`/`FindOneAndDeleteWhere`），读-写窗口内被过审的主题不再按旧快照改写（F-de8c511fff/X-6a9ce01eeb/F-343f25a123）。
- **放大面钳制**：currentEpisodes 写入钳制 [0,100000] 且单次扇出 delta ≤100（两臂同源封顶，F-b7868662cf/F-b631943d09）；authlog UA/Path/Detail 落库前截断（X-34d0d3d8bd）；Referer 清洗前截断 256 字节 + x/net ≥v0.62.0（X-3793bbcb75）；50MB 备份导入体放宽以"已认证 superadmin 会话"为闸（BodyParse 新增 WideBodyGate，nil 即不放宽，F-b15e17a59c）；安全类邮件（验证码/重置/新设备）独立 30/h 预算桶，通知洪泛不再挤占（X-71d946856e）。
- **其他**：验证码 Mint 前一律 DeleteForUser（X-7473bcea68）；审核/追番邮件的 title/note 插值 stdhtml 转义（F-40584b5e54）；share-unclassified 响应回传虚拟收藏夹 _id 使分享令牌可吊销（X-8d55496fe7）；2FA 账户改绑邮箱要求第二因素（`x-2fa-token` 头，TOTP/备份码，X-a677b815ac——**前端设置页需同步在改邮表单附加验证码输入**，属已知的前端跟进项）。
- **取舍 / 兼容性**：
  - 审核绑定必传与改邮 2FA 复核为**破坏性契约变更**：旧前端审核页/改邮页需同步更新（审核队列表单补 `expectedUpdatedAt`；改邮表单对 2FA 账户补验证码输入）。后端先行部署期间，这两类操作会得到明确的 400/401 提示而非静默危险操作；
  - PasswordResetSpec 扩容后 `/users/login-name` 与 `/admin/verify-password` 变为 3/1h/IP；配合预算占用，神谕面收紧为"3 次外推 + 账户锁联动"；
  - NoRoute 限流为独立桶（300/min），不与业务路由共享配额；apiusages TTL 依赖 UpsertInc 的 updatedAt（存量行无该字段，TTL 以其零值 `1970-01-01` 立即过期，等效一次性清空重建，符合"统计非关键数据"定位）；
  - 新增错误码：AUT0111-0117 / REV0012 / THM0079-0080 / TRA0011，注册表已重生成（759 条）。

## ADR-030 IP 地域解析只保留纯真离线库（移除阿里云云市场 API 外呼）

ADR-018 曾提供「阿里云云市场纯真 API + czdb 离线库可切换 / 自动兜底」。本决策收窄为**单一离线数据源**：

- **背景**：只要 aliyun 数据源在配置里存活，`ip_region_enabled = true` 就可能把用户 IP 发往 `cz88geo.market.alicloudapi.com`，属对外提供个人信息，需单独同意并列入隐私政策第三方清单。隐私政策起草核查时确认该外呼通道无必要（离线库覆盖足够、无需计费与网络依赖），且「默认关闭」在运维中容易被误开。
- **变更**：
  1. 删除 `ipregion` 的 aliyun 实现（`geoAPIURL`、`NewAliyunClient`、`newAliyunFetch`）与 `WithFallback` 兜底装配；`NewConfiguredClient(czdbV4Path, czdbV6Path, czdbKey)` 只装配 czdb，未配置库路径时返回 `(nil, nil)`，调用方保持 `NewDisabled`。
  2. 移除配置项 `[security].ip_region_provider` / `ip_region_appcode` 与环境变量 `IP_REGION_PROVIDER` / `IP_REGION_APPCODE`（`SecurityConfig` 字段同步删除）。存量 ini 中的这两个键变为无害未知键，可留可删。
  3. 启动告警改为「已开启但未配离线库路径 → 地域记 未知」，不再提示 AppCode。
  4. 测试：删除 3 个 aliyun 单测与 aliyun 真实 API 冒烟用例（`IPREGION_ALIYUN_SMOKE_APPCODE`），装配测试改为断言「库加载失败时返回 nil 且不回落任何网络源」。
- **取舍 / 兼容性**：
  - `ip_region_enabled` 语义不变（默认 false）；开启后查询为纯内存读，认证流程无网络等待，`lastLoginRegion` 行为对齐原 czdb 路径；
  - 只能拿到离线库覆盖范围内的地域，库未命中记 `未知`（等同原「两源都未命中」）；
  - 隐私合规收益：IP 地址不再离开服务器，隐私政策第三方清单可删去该 API，也无需为该场景单独同意；
  - 部署方需要把 `.czdb` 库文件与密钥放到服务器并按新键配置；未配置时功能静默降级为 `未知`，不影响登录。

## ADR-031 安全日志留存延长至 180 天（法定不少于六个月）

- **背景**：《网络安全法》要求网络运营者按规定留存网络日志不少于六个月（现行文本第二十三条第（三）项；2025 年修订前为第二十一条）。`authevents` 原先 30 天 TTL 清理，短于法定下限；隐私政策起草时按 30 天写进保留期表，属**承诺与法定要求双低**。
- **变更**：`indexes.Ensure` 的 `authevents.at_1` TTL 从 30 天改为 180 天；`authlog` 注释同步。审计日志（`auditlogs`）3 年 TTL 不变，已覆盖该下限。
- **取舍**：存储量增加约 6 倍（仅失败/吊销类低概率事件，量级可控）；`internal/authlog` 的 UA/Path/Detail 截断仍在，放大面不变。
- **遗留**：进程 stdout 访问日志（method/path/status/ip/userId）的留存由部署方（journald / 文件轮转）决定，未纳入应用层 TTL，需在部署文档中明确 ≥ 6 个月。
