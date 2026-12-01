---
type: api-domain
title: 内容目录 API
description: 剧集与系列目录、审核门控的写入路径（含创作者写路由的 Altcha 门禁）、观看计数与缓存，以及用户追番、收藏、收藏夹、历史与评分域的行为。
tags: [api, episodes, series, follows, favorites, folders, histories, ratings]
sources:
  - id: openwiki-source-f89e324c07065d291ea97e16
    resource: repo://internal/handler/episodes.go
  - id: openwiki-source-3272d4a2a73dae56315eac5a
    resource: repo://internal/handler/folders.go
  - id: openwiki-source-a2c91d36f26b79bf16108ec2
    resource: repo://internal/handler/follows.go
  - id: openwiki-source-2e2a241e8abdb3a5ebecb00e
    resource: repo://internal/handler/histories.go
  - id: openwiki-source-2fd6aa6286220db4ac2e224f
    resource: repo://internal/handler/series.go
  - id: openwiki-source-6b98ba42af046aa58117648f
    resource: repo://internal/middleware/cache.go
  - id: openwiki-source-073b77f6a5791985babef0c1
    resource: repo://internal/model/episode.go
  - id: openwiki-source-7dbb03889219204710573384
    resource: repo://internal/model/misc.go
generated: { by: "workbuddy", at: "2026-12-01T17:27:15.090Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-01T17:27:15.090Z
---

# 内容目录 API

内容目录是产品的核心面。它横跨多个挂载路由组，共享 `episodes` 集合与一个公共缓存：`/episodes`、`/series`、`/follows`、`/favorites`、`/folders`、`/saved-folders`、`/histories` 与 `/ratings`。handler 直接调用 repository；只有认证与导出路径使用 service 层。4xx/5xx 响应统一走错误信封 `{message, error, ref, status}`；本域通用 500 复用 `episodes.go` 的共享 `serverError`（`EPS0037`），域内错误码前缀有 `EPS`（剧集）、`SER`（系列）、`FOL`（追番）、`FLD`（收藏夹）、`HIS`（历史）、`RAT`（评分）等。

## 剧集目录与单集

剧集文档包含多语言标题与简介、封面、集数计数、状态（`ongoing`、`completed`、`upcoming`）、分类与标签、平台链接、首播日期、审核字段（`reviewStatus`、`reviewNote`、`reviewedBy`、`reviewedAt`）、待审核改动字段，以及创作者/编辑者引用。剧集引用的单集存放在独立的 `singleepisodes` 集合中，并在详情响应里内嵌。单集除整数 `episodeNumber`（排序与计数依据）外，还有自由字符串 `episodeLabel`（如 `1（上）`、`1（番外）`）：它仅用于展示。响应中的 `episodeLabel` 已由后端解析：未填写（含旧数据）时回退为 `第N集`；`episodeLabelCustom` 保留原始自定义值（空串表示未填写），供编辑表单回填，避免把回退文案写回数据库。通知、邮件、RSS 与更新日历同样按此回退。

可见性受审核门控：

- 公开列表与搜索只包含 `reviewStatus` 为 `approved` 或缺失（遗留文档早于该字段）的文档。
- `GET /episodes/:id` 使用 `OptionalAuth`。未审核剧集返回 404，除非调用者是创作者、授权编辑、自定义作者或管理员；有权查看者还会收到 `X-Robots-Tag: noindex, nofollow`。
- 匿名可达的公开端点（列表、详情、观看计数、创作者公开主页）会对输出 DTO 调用 `stripEpisodeReviewFields`，删除 `reviewNote`、`pendingChanges`、`hasPendingChanges`、`pendingChangeSummary`、`reviewedBy`、`reviewedAt` 六个审核内部字段（CWE-200 信息泄露修复，2026-11）。追番/收藏列表展开剧集用的 `repository.FollowsEpisodeDoc` 同步把同组字段改为 `json:"-"`（`reviewStatus` 保留），创作中心与审核等私有视图不受影响。
- 追番、收藏与评分写入会以 403 拒绝未审核剧集，用户无法与未发布内容交互。

### 列表、搜索与缓存

`GET /episodes` 支持分类、标签、状态、年份（含 2016 年之前的特殊 `earlier` 桶）、最低评分、全文搜索、排序（`latest`、`views`、`premiere`、`rating`）与方向。分页是可选行为：只有同时提供 `page` 和 `limit` 时响应才包含分页字段；否则返回 `episodes` 与 `total`，默认上限 100 且没有页码上限。

响应缓存在进程级 LRU 缓存（`EpisodeCache`，TTL 五分钟，上限 200 条）中。缓存键拼接所有过滤条件以及 page/limit。任何剧集写入、观看递增、评分变化或审核决定都会删除单键 `episode_<id>` 与所有 `episodes_` 前缀键。

`GET /episodes/search` 是轻量端点，最多返回 50 条，按观看量排序，只返回 `_id`、标题、封面、分类和平均分。`search-suggestions` 返回标题和标签，`popular-tags` 聚合标签。

### 观看计数

`PUT /episodes/:id/view` 先确认剧集已审核通过才计数。随后按 `episodeId + 客户端IP` 应用内存冷却：十分钟内重复观看直接返回当前剧集而不递增。观看日志会择机清理，且是进程本地的，因此不会跨实例去重。

客户端 IP 统一取自 gin 的 `c.ClientIP()`：观看计数不再维护手写的 X-Real-IP/XFF 解析，标头信任策略（信任开关、标头清单、受信代理来源）由 `[server]` 配置在引擎级装配（见请求生命周期页面）。

该路由注册了 `ratelimit.ViewSpec`，但端点限流只匹配字面挂载路径，而实际路径包含 `:id` 段，所以限流不会触发。十分钟的 handler 内冷却才是有效保护。

## 写入路径与审核交互

- `POST /episodes` 需要 creator、admin 或 superadmin。创作者提交会创建为 `reviewStatus=pending`；管理员与超管提交立即通过。
- `PUT /episodes/:id` 会先把编辑前文档快照写入 `episodeversions`。版本历史上限 50 条，超出时丢弃最旧记录。
- 创作者编辑已通过剧集时，改动存入 `pendingChanges`，线上文档继续提供旧内容，直到管理员批准。创作者编辑待审核或已拒绝剧集时，字段直接写入且状态回到 `pending`。管理员绕过待审核机制。
- `POST /episodes/:id/resubmit` 只对已拒绝剧集有效，会把审核字段重置为 pending。
- `DELETE /episodes/:id` 不做物理删除，而是以原因 `deleted` 把文档移入剧集回收站；只有回收站彻底删除才会清理关联数据。创作者只能删除自己创建或被授权管理的剧集，管理角色不受此限。
- 单集更新与删除同样校验归属：创作者只能操作其有权编辑的父剧集下的单集，越权返回 403。
- `POST /episodes/:id/episodes`（创建单集）对必填字段做前置校验：`title` 为空（或非字符串）或 `episodeNumber` 字段缺失时，聚合为 400 `EPS0038`（mongoose 风格消息 ``Path `title` is required., …``；2026-11 之前该路径走 500 catch-all，ADR-021 修正）。
- **创作者单集播放链接门禁**（2026-11，CWE-863）：单集集合没有审核字段（无 `pendingChanges` 等价物），创作者写入的 `platformLinks` 会绕过审核直接公开到已过审剧集的详情页并随追更通知/邮件广播。因此 `CreateSingle` 与 `UpdateSingle` 对 `role=creator` 且请求体携带非空 `platformLinks`（map 中任一非空字符串值）返回 403 `EPS0039`；空对象/缺省视为未提交，不影响清空语义；编号/标题/排期等常规字段与管理员操作不受限。
- **创作者写路由的 Altcha 门禁**（2026-11）：三个会触发追更广播的创作者写路径都要求请求体携带 `altcha`——`PUT /episodes/:id`（失败 400 `EPS0042`）、`POST /episodes/:id/episodes`（`EPS0041`）、`PUT /episodes/:id/episodes/:episodeId`（`EPS0040`），消息统一为「验证码错误或已过期」，`x-dev-token` 匹配时绕过；校验器未注入（`nil`）时一律拒绝。门禁位置不同因而错误码优先级不同：`Update` 在确认剧集、记下 `oldCurrentEpisodes` 之后、字段清洗之前校验；`CreateSingle` 在归属校验之后、必填字段聚合（`EPS0038`）之前；`UpdateSingle` 读 body 后立刻校验，早于 `platformLinks` 清洗（`EPS0013`）与链接门禁（`EPS0039`）——即缺验证码时 400 会先于这些域内错误出现。
- 创建与更新单集都接受 `episodeLabel` 并去除首尾空白后持久化，作为显示用序号；`episodeNumber` 仍是排序、`currentEpisodes` 计数与已看/新更新判断依据。
- 创建与更新会校验资源地址：`coverImage` 必须是 `/uploads/` 或 `http(s)`，`platformLinks` 经过清洗，`qqGroupLink` 必须是 `http(s)`。

集数计数驱动通知：创建带 `available`、`preview`、`preview_video` 或 `preview_info` 事件的单集时，会为每个追番用户写入一条 `new_episode` 通知；直接编辑导致 `currentEpisodes` 增加时，会为每个新增集数通知追番用户。推送发送是空实现；邮件只发给邮箱已验证且保留 `episodeUpdate` 偏好的用户，并按剧集、集数、事件去重一小时。

## 系列

系列是剧集 ID 的有序数组加多语言名称与简介。列表与详情响应会把这些 ID 填充为剧集投影：列表投影包含标题、封面、计数、状态和评分；详情投影额外包含简介、分类、标签和观看量。系列分页默认每页 50 条（不是共享默认的 20），并钳制到 100。

创建要求名称和 creator 及以上角色。更新会校验归属：创作者只能修改自己创建的系列，管理员与超管可以修改任意系列；删除同样校验归属，创作者删除他人系列返回 403。删除系列只移除系列文档，引用的剧集不受影响。

## 追番

`/follows` 全部需要认证。

- `POST /add` 校验剧集存在且已通过，然后把 `followedAtEpisodes` 存为追番时的当前集数。提供 `folderId` 时必须存在且属于当前用户，否则 400。唯一索引冲突会变成 400 `Already following`。
- `POST /remove` 幂等。
- `GET /list` 使用共享 `pagination` 包分页，并关联剧集与收藏夹对象。按 `name` 或 `rating` 排序时最多加载 `page*limit + 100` 条并在内存排序，因为这些字段位于剧集文档上。
- `GET /check/:episodeId` 返回 `isFollowing`，没有追番时省略 `followedAtEpisodes`。

## 收藏

`/favorites` 与追番类似，但使用独立集合与响应契约。添加时校验剧集已通过，并在提供 `folderId` 时校验收藏夹属于调用者。重复收藏变成 400 `Already favorited`。`GET /counts` 返回聚合计数，`GET /check/:episodeId` 报告成员关系。

## 收藏夹与分享

收藏夹有类型（`follow` 或 `favorite`）并属于单个用户。API 支持列出、创建、重命名/更新、删除、重排、添加与移除条目，以及分享。

- `__unclassified__` 收藏夹是虚拟的：分享它会暴露 `folderId` 为 null 的追番或收藏。
- 分享会惰性生成随机 `shareToken`；撤销会清空它。
- `GET /folders/shared/:shareToken` 公开，返回收藏夹及填充后的剧集，并过滤掉审核状态为 pending 或 rejected 的剧集。
- `POST /folders/share-unclassified` 为未分类桶创建可分享表示。

`/saved-folders` 是独立概念，存储在 `savedfolders` 中：用户可以创建命名保存夹、列出并删除。它们不包含条目，是收藏夹定义的书签。

## 观看历史

`POST /histories/record` 按用户与剧集 upsert 历史文档。请求体需要可解析的 `episodeNumber` 和 `episodeId`；缺失标识返回 404，格式非法返回 500，两者都是有意的契约怪癖。upsert 会把观看集数合并进 `watchedEpisodes`，更新 `lastWatched`，并写入 `lastWatchedEpisodeNumber`。

读取端点为 `GET /continue-watching`（最近 10 条）和 `GET /list`（分页）。两者都关联剧集文档，剧集不存在时输出 `null`。删除单条历史移除一个剧集条目；删除根路径清空该用户全部历史。`histories` 集合在 `lastWatched` 上有 365 天 TTL 索引。

## 评分

`POST /ratings/` 接受 1 到 5 分，目标必须是已通过剧集。输入转换刻意模仿 JavaScript `Number()` 与 `parseInt` 语义，因此 `"4"` 会被接受，`"3abc"` 解析为 `3`。评分按用户与剧集 upsert，然后重算聚合平均分与人数，平均分四舍五入到一位小数，并写回剧集文档。剧集缓存随之失效。

`DELETE /ratings/:episodeId` 移除评分并重算相同聚合。`GET /ratings/check/:episodeId` 返回调用者当前分数。

## 横切行为

- 所有用户内容库端点都需要认证，并且只操作调用者自己的文档。
- 对象 ID 是 hex 字符串；路径或请求体中格式非法的 ID 通常表现为 500 `Server error`（信封码 `EPS0037`），与旧 API 一致。
- **版本历史读取授权**：`GET /versions/list|:id|diff` 在读取前经 `canReadVersions` 校验——剧集不存在（含已进回收站）或调用者既非管理员/超管、又非创作者本人或授权编辑时，一律按 404 `VER0011` 处理（CWE-639 IDOR 修复，2026-11；用 404 而非 403 以避免泄露剧集存在性）。回滚端点本就要求可编辑权限。
- 目录变更会使共享剧集缓存失效；部分操作还会触发站内通知与邮件。
- 推送发送在该域中已定义但当前为空实现。

## 相关阅读

- [错误信封与错误码契约](error-envelope.md)——`{message, error, ref, status}` 响应体与错误码注册表。
- [管理与审核 API](administration-and-moderation.md)——通过/拒绝与回收站语义。
- [上传、RSS、翻译、备份与分页](utilities-and-uploads.md)——封面上传与分页。
- [持久化与数据模型](../architecture/persistence-and-data-model.md)——集合布局与 ObjectID 处理。
- [请求生命周期与中间件管线](../architecture/request-lifecycle.md)——客户端 IP 的统一解析策略。
