---
type: api-domain
title: 管理与审核 API
description: 后台管理、剧集审核与回收站（含单集链接/封面按版本审核与重复驳回 409）、举报（含 Altcha 门禁与 24 小时判重）、统计、分类与轮播图（含固定欢迎图位）、自动任务、版本历史与审计日志的角色门槛和副作用。
tags: [api, admin, moderation, review, audit, statistics]
verified:
  - by: openwiki/0.7.2
    at: 2026-12-09T18:10:14.457Z
sources:
  - id: openwiki-source-85047375915a57a29b05d0cd
    resource: repo://cmd/useradmin/main.go
  - id: openwiki-source-44e96c77b4637e4ff46c5518
    resource: repo://internal/handler/admin.go
  - id: openwiki-source-039537f045c759e7b68c50fa
    resource: repo://internal/handler/auditlogs.go
  - id: openwiki-source-2796508087fca859a79d72b7
    resource: repo://internal/handler/autostatus.go
  - id: openwiki-source-fbe0ed3fc3b71427d96e3c62
    resource: repo://internal/handler/banners.go
  - id: openwiki-source-f89e324c07065d291ea97e16
    resource: repo://internal/handler/episodes.go
  - id: openwiki-source-c8c9d34df7c2b365c89ecb02
    resource: repo://internal/handler/episodetrash.go
  - id: openwiki-source-c71d9937fb8fe9a87857856e
    resource: repo://internal/handler/feedback.go
  - id: openwiki-source-5892c79bee89b56ec4322f3f
    resource: repo://internal/handler/reports.go
  - id: openwiki-source-b9d3a8c329294b54d48d5a73
    resource: repo://internal/handler/review.go
  - id: openwiki-source-2705037b16fa0486414860f8
    resource: repo://internal/handler/sitecontent.go
  - id: openwiki-source-8bf4cd0f9bad70a28fad32ec
    resource: repo://internal/handler/stats.go
  - id: openwiki-source-9492bfb29873d9e820f1f091
    resource: repo://internal/handler/versions.go
  - id: openwiki-source-54e2988cad872a1deb6494f6
    resource: repo://internal/repository/episode_trash.go
  - id: openwiki-source-2dc75881bd4e3c81559c0887
    resource: repo://internal/repository/single_episode.go
generated: { by: "workbuddy", at: "2026-12-09T18:10:14.457Z" }
---

# 管理与审核 API

管理面分散在多个挂载路由组中。它们都位于受限流的 `/api` 组下，并通过 `router.Mount` 以单前缀挂载；每个 handler 都是薄 HTTP 层，直接调用 repository 或委托 service。鉴权通过 `middleware.Auth.Protect(...)` 的角色列表表达，部分域再叠加内联角色校验。

错误响应已全部纳入统一错误信封（2026-11 契约）：4xx/5xx 响应体为 `{message, error, ref, status}`，`error` 是 `XXXYYYY` 错误码（grep 直达唯一调用点）。本域常用前缀：`ADM`（后台管理）、`REV`（审核）、`TRS`（回收站）、`RPT`（举报）、`AUD`（审计日志）、`CAT`/`BAN`（分类/轮播图）。多数 handler 的通用 500 走 `episodes.go` 里的共享 `serverError` 辅助函数，固定渲染 `EPS0037`（message `Server error`）。

## 鉴权层级

| 挂载点 | 读权限 | 写权限 |
|---|---|---|
| `/admin` | `verify`、`pending-counts`、`verify-password` 与 `logout` 允许 `creator` / `admin` / `superadmin`；`creators` 仅 `admin` / `superadmin`；账号列表与创作者主页管理仅 `superadmin` | 仅 `superadmin`，且变更路由附加 `RequireEmailChanged` |
| `/review` | 先经 `Protect` 允许 `creator` / `admin` / `superadmin`，再由 `adminOnlyReview` 收窄为 `admin` / `superadmin`；单集链接待审列表 `GET /single-links` 也在此组 | 同上，另含单集链接按版本决策 `PUT /single-links/:id`（附加 `RequireEmailChanged`） |
| `/episode-trash` | 先经 `Protect`，再由 `adminOnlyReview` 收窄 | 同上 |
| `/reports` | 提交：任意登录用户；列表：`admin` / `superadmin` | 处理：`admin` / `superadmin` |
| `/stats` | overview/heatmap/lifecycle/realtime：`admin` / `superadmin`；calendar 与相关推荐公开；个性化推荐需登录 | 无 |
| `/categories`、`/banners` | 公开列表 | `admin` / `superadmin` |
| `/auto-status` | 无 | `superadmin` |
| `/versions` | `creator` / `admin` / `superadmin` | 同上 |
| `/audit-logs` | `superadmin` | 无 |

新增路由时有两个细节需要注意：

- `adminOnlyReview` 是内联 handler 校验，不是 `Protect` 角色列表。非 `admin` / `superadmin` 的调用者会收到 403（错误码 `REV0001`），因此“创作者可进入的 `Protect` 列表 + 该内联校验”最终等价于“仅管理员可访问”。它是工厂函数 `adminOnlyReview(isDev bool) gin.HandlerFunc`，由 `Review.Register` / 回收站路由传入 `Config.IsDev` 后挂载，因为内联校验要自行渲染带码响应，需要知道开发模式开关。
- `RequireEmailChanged` 会拦截默认超管邮箱（`admin@furry09.com`）发出的非 GET 请求，直到邮箱被修改。它挂在 `/admin` 的变更类 `superadmin` 路由上，所以刚初始化的超管可以查看但不能修改。

## 后台管理

`Admin.Register` 挂载后台端点。后台没有独立登录入口：

1. 管理员使用公开的 `POST /api/auth/login` 完成统一登录分支（Altcha、锁定、邮箱验证、设备验证与 2FA 全部生效）。
2. 登录成功后调用 `GET /api/admin/verify` 校验后台权限并返回当前管理员信息；角色不足时由 `Protect` 返回 403。
3. `POST /api/admin/logout` 与前台登出一致，吊销当前 refresh/access 会话并清除鉴权 cookie。

历史上曾有独立的 `POST /api/admin/login`，但它缺少新设备验证与 2FA，只以“邮箱已验证且未开启 2FA”放行；该入口、`Admin.Login`、`AdminAuthSpec` 及只服务于它的 repository 方法均已移除（ADR-012），管理员统一走前台登录。后台登录不再是单独的锁定分支。

账号管理分为三类角色：

- `RegisterAccount` 只接受 `admin` 和 `creator` 角色，使用共享密码强度规则，推导或校验唯一 `accountId`，将用户创建为邮箱已验证；创作者账号会尝试创建 `CreatorProfile`（失败静默），并发送“账号已创建”邮件。`UID` 由 `counters` 集合的原子 `FindOneAndUpdate({$inc})`（`NextUID`）发号（失败码 `ADM0085`），修复了此前两个管理员并发建号可能拿到相同 UID 的问题；注册/登录名路径共用同一计数器。
- `DeleteAccount` 拒绝删除自己、拒绝删除最后一个 `superadmin`，且只接受管理或创作者账号。删除委托 `service.PurgeUserData` 做 best-effort 级联清理（单个集合失败不阻断），比 `DeleteUser` 宽松。
- `DeleteUser` 执行完整级联：追番、历史、通知、收藏、收藏夹、反馈、会话、推送订阅与举报（举报同时按遗留字段 `reporter` 与 `reporterId` 清理），删除该用户的评分，然后对每个受影响的剧集重算平均分与评分人数；随后继续清理收藏夹收藏项、主题与创作者主页。任一步失败即返回 500。
- `UpdateRole` 接受 `user`、`creator`、`admin`、`superadmin`；拒绝修改自己、拒绝降级最后一个 `superadmin`，并在账号变为 `creator` 时创建 `CreatorProfile`。角色化 2FA 策略在此落地：把开启 2FA 的账号降级为 `user` 时，自动关闭其 2FA（旧凭据一并清除）、以 `RevokeAdmin` 原因吊销全部会话，并写入 `ROLE_DOWNGRADE_2FA_OFF` 审计记录：普通用户不允许持有 2FA，降级必须保持策略一致。
- `ToggleAdminAccess` 在普通 `user` 与 `admin` 之间切换，但拒绝操作 `superadmin` 或 `creator` 账号。

### 带外维护 CLI：useradmin

`cmd/useradmin` 是与 API 并行的维护通道，供能直接访问 MongoDB 的运维环境救砖（配置与 server 相同：`MONGO_URI`/`JWT_SECRET` 来自 env/`.env`/ini）。支持 `list`、`show <uid|accountId|email|_id>`、`set-role`、`reset-password`、`clear-2fa`、`unlock`、`rename`（`--force` 越过黑名单与冷却，不能越过占用检查）、`set-email`（`--verify` 直接标记已验证）、`verify-email`、`revoke-sessions`；破坏性命令需交互确认，`--yes` 跳过。与 API 的职责分工：管理员/超管的 2FA 被 API 层禁止自行关闭，丢失验证器被锁在强制设置流程外时只能用 `clear-2fa` 恢复；CLI 清除 2FA 凭据并吊销全部会话，账号下次登录重新走强制设置流程；后台 API 的 `UpdateRole` 则在降级时把目标账号的 2FA 一并清掉。

`PendingCounts` 汇总后台待办：待审核剧集、举报、反馈、友链和主题。

### 创作者主页审核

`ApproveCreatorProfile` 把 `pendingChanges` 应用到正式字段，清空待审核块，标记 `reviewStatus=approved`，并为创作者创建 `profile_review` 通知。`RejectCreatorProfile` 保留待审核改动供创作者修改后重提，保存驳回备注并通知创作者。超管通过 `UpdateCreatorProfile` 直接编辑视为终态：清空待审核改动并标记为已通过。通知发送为 fire-and-forget，Web Push 在此处是空实现。

## 剧集审核流程

审核路由最终仅管理员可访问。通过和拒绝的语义取决于剧集是否已审核：

`PUT /review/approve/:id` 的请求体除备注外还接受可选的 `expectedUpdatedAt`（管理员所查看内容的 `updatedAt` 毫秒时间戳，由审核队列/详情响应原样回传）：提供且与当前剧集不符时返回 409 `REV0007`「内容在送审后已变更，请重新查看再审批」，强制管理员重新查看后再审批；0/缺省跳过该校验（向后兼容，前端接入后应必传）。这封堵了「管理员查看之后、审批之前创作者改写正式字段或整体替换 pendingChanges」的 TOCTOU 窗口（CWE-367，2026-11）。`Reject` 的请求体同样会读取该字段但当前忽略。

附加快剧集附加视频（`extraVideos`）时，approve 还有一道前置闸门：若 `pendingChanges` 中含 `extraVideos` 或线上文档已有非空的 `extraVideos`，请求体必须带 `mediaReview: true`，否则返回 409 `REV0010`「请更新审核页面并检查封面或附加视频后再通过」，强制管理员在更新过的页面上确认媒体内容。该校验位于 `expectedUpdatedAt` 之前。`Reject` 忽略该标志。

- **已审核剧集有待审核改动时通过**：把 `episode.PendingChanges` 应用到线上字段并清空待审核块。失效 `episode_<id>` 与所有 `episodes_` 前缀的缓存，并通知创作者。
- **新提交的待审核剧集通过**：用单次原子更新把 `reviewStatus` 置为 `approved`，失效缓存并通知创作者。
- **已审核剧集的待审核改动被拒绝**：丢弃 `pendingChanges`，线上内容不变，记录备注与审核人，并通知创作者。
- **从未通过的待审核剧集被拒绝**：标记为 rejected，并把整个文档移入剧集回收站（原因 `rejected`），立即从公开列表与个人列表消失。
- **无待审修改时重复驳回**：若剧集既没有 `pendingChanges`，审核状态又不是 `pending`（已是 `approved` 或 `rejected`），返回 409 `REV0011`「该剧集没有待审修改，无需驳回」。此前第二次驳回会把已上线剧集整体下架送进回收站（审计 FDT-03）；现在这条路径幂等拒绝，已发布内容不受影响。

审核通过导致 `currentEpisodes` 增加时，`notifyEpisodeNumberChange` 会为每个新增集数向全部追番用户写入一条 `new_episode` 通知，然后向邮箱已验证且开启 `episodeUpdate` 偏好的用户发送更新邮件。邮件按 `(剧集, 集数, 事件)` 去重一小时，使用上限 2000 条的内存映射。approve/reject 目标剧集不存在时分别返回 404 `REV0002`/`REV0003`。

### 单集播放链接与封面审核（ADR-028）

取代 ADR-022 的创作者单集链接写入门禁（`EPS0039` 已删除）：创作者对单集播放链接与封面的新增、替换、清空不再直接落到线上，而是暂存到单集的 `linkReview` 草稿，每次提交生成新的 `revision`（ObjectID）。公开详情、追番通知与邮件只使用已公开的 `platformLinks`/`coverImage`；管理详情用 `GET /api/episodes/:id?manage=1` 取得，返回 `linkReview` 草稿及 `singleLinkReviewEnabled`/`episodeMediaEnabled` 标志，并跳过公共缓存、设置 `Cache-Control: private, no-store`。

- `GET /review/single-links`：管理员分页列出 `linkReview.status=pending` 的单集，聚合出剧集标题、集号/标签、标题、链接与封面，按 `revision` 升序，响应 `{list, total}`，并设 `private, no-store`。
- `PUT /review/single-links/:id`：对指定 `revision` 决策，请求体需带 `revision`、`status`（`approved`/`rejected`）以及拒绝时必填的 `note`；通过且草稿带封面申请时还需 `mediaReview: true`。版本与当前草稿 `revision`/`status` 不符、单集或父剧集不存在、或已被处理时返回 409 `REV0008`「链接申请已变更或已处理，请刷新后重试」；参数非法返回 400 `REV0009`。拒绝保留原因与草稿；通过才原子替换正式的 `platformLinks`（及封面）、清除 `linkReview` 并使剧集缓存失效，随后向提交者写 `single_link_review` 站内通知。并发决策或替换由 repository 的 `UpdateWithReviewCheck` 按 revision/status 做条件更新保护。

## 剧集回收站

删除剧集或拒绝新提交会把文档移入 `episodetrash` 集合。repository 持有 `episodes`、`episodeversions`、`singleepisodes`、`follows`、`favorites`、`histories`、`ratings` 与 `notifications` 的句柄，因此回收站可以跨集合操作：

- `MoveToTrash` 复制剧集并附加 `trashReason`、`trashNote`、`trashBy`、`trashAt`，然后从 `episodes` 删除。
- `Restore` 用原 `_id` 重新插入 `episodes`（版本历史保持有效）并删除回收站副本；如果删除副本失败，会回滚插入。
- `Purge` 是破坏性路径，删除回收站文档及其关联的单集、版本、追番、收藏、历史、评分和通知。

HTTP 层只暴露列表、版本日志、恢复与彻底删除，四者均为管理员专属；恢复/彻底删除目标不存在时返回 404（`TRS0002`/`TRS0003`）。

## 举报

任何登录用户都可以举报 `episode` 或 `creator`，请求体为 `targetType`/`targetId`/`reason`/`description`，并在 2026-11 起要求 `altcha` 载荷。创建路径的校验顺序本身就是契约（先廉价校验、再人机门槛、最后库查询）：

1. 目标类型非 `episode`/`creator` → `RPT0001`；原因不在 `inappropriate`、`copyright`、`spam`、`misleading`、`other` 内 → `RPT0002`；描述超过 2000 个 UTF-16 码元 → `RPT0003`。
2. **Altcha 人机校验**：`altcha` 载荷交给装配方注入的 `VerifyAltcha`（即 `service.AuthService.VerifyAltcha`）验证，失败或未注入（`nil`）时一律 400 `RPT0007`「验证码错误或已过期」。该校验 fail-closed，校验器缺装配时同样拒绝请求。`x-dev-token` 与 `DEV_API_TOKEN` 匹配时由 `VerifyAltcha` 内部绕过（开发环境专用）。
3. `targetId` 非法 hex 走固定契约：500 `Server error`（`EPS0037`），不是 400；Altcha 校验因此排在它之前，避免非法 id 探测绕过人机门槛。
4. 同一举报者对同一目标的待处理举报重复 → 400 `Already reported`（`RPT0004`）。
5. **同账号 24 小时内容判重**：key 为 `userID + reason + "\x00" + description` 的 SHA-256，窗口内重复返回 409 `RPT0008`「请勿重复提交相同的内容」。key 刻意**不含** `targetId`，因此「同一段文本刷不同目标」也会被拦（同目标重复已由第 4 步先拦），实现见 `contentDedup`：24 小时窗口、进程内 map、重启即清空、每 256 次判定清扫过期项，与 `email.TargetRate` 同属单实例部署模型。

反馈提交（`POST /api/feedback`，见 [CMS 与站点内容 API](cms-and-site-content.md)）复用同一套防护与同一 `contentDedup` 类型：Altcha 失败 `FBK0014`（400），判重命中 `FBK0015`（409），key 为 `userID + sha256(content)`。

列表与处理仅管理员可用。处理接受 `resolved` 或 `dismissed`（非法值返回 400 `RPT0005`，举报不存在返回 404 `RPT0006`），保存处理人与备注，并向举报者写入 `report_result` 通知。Web Push 是空实现，因此只送达站内通知。

## 统计

`Stats` 持有一个 `middleware.Cache`，TTL 五分钟、上限 200 条。`overview`、`calendar`、`recommendations/:episodeId`（相关推荐）、`activity-heatmap` 与 `episode-lifecycle` 按完整请求 URI 缓存；`collaborative`、`personalized` 与 `/stats/realtime` 不走缓存，直接查询实时数据。

- `overview` 接受 `7d`/`30d` 周期，聚合剧集、用户、追番、评分与举报计数，并返回高分、最多观看、最多追番榜单与活跃度趋势。
- `realtime` 把最近五分钟活跃的会话计为在线用户，把本地午夜以来活跃的会话计为今日访问，并返回今日新增用户与新增剧集。
- `episode-lifecycle` 根据剧集总观看量推导每周曲线，输出为近似值。
- `calendar` 与 `recommendations/:episodeId` 公开；协同与个性化推荐需要登录。更新日历响应在 `episodeNumber` 之外还带 `episodeLabel`：单集自定义显示序号非空时用它，否则回退为「第N集」（经 `episodeRefText` 解析）。

## 分类与轮播图

两个域都为 GET 和 POST 同时注册 `""` 与 `"/"`，以避免 Gin 自动尾斜杠重定向，因为接口契约要求两种形式都直接匹配。

- 分类：公开列表按 `order` 再按创建时间排序。管理员创建时拒绝重名（`CAT0001`）；缺失名称会落到通用 500 路径（`EPS0037`，固定契约），这是既有设计。更新与删除仅管理员可用，目标不存在时分别返回 `CAT0002`/`CAT0003`。
- 轮播图：公开列表只返回 `active` 记录，按 `order` 升序、创建时间降序。`/banners/all` 返回全部但需要管理员权限。链接只允许 `http`/`https`（`BAN0001`/`BAN0002`），缺失 `title` 或 `image` 同样落到通用 500 路径（`EPS0037`）；更新与删除目标不存在时返回 `BAN0003`/`BAN0004`。
- 固定欢迎图位：`GET /banners/welcome` 公开返回 `{image}`（未设置时为空串、`Cache-Control: no-store`），`PUT /banners/welcome` 仅管理员可调用并附加 `RequireEmailChanged`。它与可排序、可删除的轮播图分离，存放在 `sitecontents` 的 `welcome-banner` 键而非 `banners` 集合；图片地址必须为空、`/uploads/` 路径或 `http(s)`，否则 400 `BAN0005`。该键被 `site-content` 的写入端点拒绝（404），并从 `GET /site-content` 列表（管理员）中排除。

## 自动任务

`/auto-status` 暴露两个仅超管可调用的维护触发器，在旧系统中它们本是后台任务：

- `auto-complete` 扫描连载中的剧集，当 `currentEpisodes > 0`、`totalEpisodes > 0` 且 `currentEpisodes >= totalEpisodes` 时把 `status` 置为 `completed`。
- `check-premieres` 发布到期的单集，把 `isUpcoming` 置为 `false`，并令 `releaseDate = premiereDate`。

两者都返回被修改的文档数。它们是手动触发器，没有调度器调用。

## 版本历史

`/versions` 读取 `episodeversions` 集合，对创作者和管理员开放：

- 分页列出版本（`page` 默认 1，`limit` 默认 20，无上限钳制）；
- 获取单个版本快照；
- 对比两个版本，按固定 DTO 字段顺序遍历，客户端依赖该顺序；
- 回滚到指定版本。回滚语义按角色分流（2026-11，CWE-863）：创作者发起的回滚从版本快照的 `$set` 中剥除 `reviewNote`/`reviewedBy`/`reviewedAt`/`pendingChanges`/`hasPendingChanges`/`pendingChangeSummary` 六个审核态字段，并强制 `reviewStatus=pending` 重新送审；快照逐字写入会把已被拒绝下架的剧集直接翻回 `approved`（推翻管理员处置并伪造审核归属），或把历史 `pendingChanges` 复活进审核队列；admin/superadmin 回滚保持原语义（管理员操作本身即审核决定）。

有一个固定怪癖：`limit` 为 0 时，列表响应的 `totalPages` 序列化为 `null`。

## 审计日志

`/audit-logs` 仅超管可访问，返回按 `action`、`admin`（操作者名）和 `user`（被操作用户名）过滤的审计文档，过滤使用转义后的不区分大小写正则。响应键严格为 `logs`、`total`、`page`、`totalPages`，没有 `limit` 键。

审计记录只在登录会话签发成功、备份导入以及角色降级自动关闭 2FA（`ROLE_DOWNGRADE_2FA_OFF`，见上文 `UpdateRole`）时写入。其余日常管理变更（改角色、删除账号、审核决定）不产生审计条目，因此该日志仍不是完整的管理操作轨迹。

## 相关阅读

- [错误信封与错误码契约](error-envelope.md)：`{message, error, ref, status}` 响应体与错误码注册表。
- [内容目录 API](content-catalog.md)：被审核的剧集文档与共享 `serverError` 辅助函数。
- [鉴权中间件与角色](../auth/middleware-and-authorization.md)：`Protect` 状态码与 `RequireEmailChanged`。
- [邮件发送](../integrations/email-delivery.md)：审核与追番通知邮件。
