---
type: api-domain
title: 工具与上传 API
description: 共享图片上传校验与落盘安全（O_EXCL、剥离执行位）、SVG 上传链路删除后的静态服务、用户名（登录名）改名与预检、RSS 订阅、翻译提供方回退、整库备份导出/导入限制，以及通用分页契约。
tags: [api, uploads, rss, translation, backup, pagination, login-name]
sources:
  - id: openwiki-source-1649edbcafe0eab861fed46a
    resource: repo://internal/handler/backup.go
  - id: openwiki-source-f89e324c07065d291ea97e16
    resource: repo://internal/handler/episodes.go
  - id: openwiki-source-12bf4f6da3684593b4c87988
    resource: repo://internal/handler/rss.go
  - id: openwiki-source-3a7c36409770ce04e5cdeef4
    resource: repo://internal/handler/translate.go
  - id: openwiki-source-98ac6fe2e30d23a1386f80db
    resource: repo://internal/handler/users.go
  - id: openwiki-source-90472325131c7abb6569a18c
    resource: repo://internal/indexes/indexes.go
  - id: openwiki-source-dbaf2c53f5cefea8a8bb2ff3
    resource: repo://internal/middleware/bodyparse.go
  - id: openwiki-source-4b411986ff37b5fb340aff2a
    resource: repo://internal/pagination/paginate.go
  - id: openwiki-source-173a70940596e74d32066fb7
    resource: repo://internal/repository/backup.go
  - id: openwiki-source-41a2783aa92ed53b4752ea41
    resource: repo://internal/repository/loginname_reservation.go
  - id: openwiki-source-7106c8455bb73d12832c8523
    resource: repo://internal/server/app.go
  - id: openwiki-source-77e540df76c24affc46048e3
    resource: repo://internal/service/loginname.go
  - id: openwiki-source-62a9837f2b45c92ae81ca775
    resource: repo://internal/upload/upload.go
generated: { by: "workbuddy", at: "2026-12-09T18:10:14.457Z" }
verified:
  - by: openwiki/0.7.2
    at: 2026-12-09T18:10:14.457Z
---

# 上传、RSS、翻译、备份与分页

本页覆盖其他功能依赖的服务型领域：二进制存储、用户名改名、订阅生成、机器翻译、数据可移植性，以及大多数列表端点共用的分页辅助。4xx/5xx 响应统一走错误信封 `{message, error, ref, status}`；上传错误经 `internal/errors` 的 `UploadError` 识别后映射为 `UPL0001`（大小）/`UPL0002`（类型）/`UPL0003`（魔数）/`UPL0004`（其它），bodyparse 中间件的固定契约响应带 `BDP0001`-`BDP0004`（读取失败/超限/JSON 语法错误/urlencoded 解析失败）与非对象 JSON 的 `SYS0002`。

## 图片上传

所有图片上传都经过 `upload.SaveImage(c, field, prefix, maxBytes)`。校验顺序属于契约：

1. 请求必须是 `multipart/form-data`，否则返回 `ErrNoFile`。
2. 整个 multipart 请求体被 `http.MaxBytesReader` 包裹在 `maxBytes + 1 MB` 的粗限内。超出返回 `UploadError{Code: "LIMIT_FILE_SIZE"}`。
3. 文件自身大小精确对比 `maxBytes`，因此 multipart 开销不计入文件限制。
4. 小写扩展名必须完整匹配 `.jpg`/`.jpeg`/`.png`/`.gif`/`.webp`（锚定匹配，避免 `.notjpg` 绕过），声明的 `Content-Type` 必须匹配 `^image/(jpeg|png|gif|webp)$`。失败返回 `LIMIT_FILE_TYPE`。
5. 文件写入配置的上传目录，文件名为 `<prefix>-<32 位 hex><原扩展名>`。
6. 前 12 字节经 base64 编码后必须匹配已知魔数前缀；失败会删除文件并返回 `BAD_MAGIC`。

落盘有两条硬性安全约束（`saveToDisk`）：

- 目标文件用 `os.OpenFile(O_WRONLY|O_CREATE|O_EXCL)` 打开：文件名随机，正常不会冲突，同时避免覆盖已有文件或跟随符号链接。
- 落盘后 `stripExecBits` 强制移除可执行位（Unix 为 `Mode() & ^0o111`，保留读写位；Windows 无 Unix 执行位，为空操作）。剥离失败会删除该文件并返回错误，避免留下未知权限的文件。

返回 URL 为 `/uploads/<文件名>`。`maxBytes <= 0` 时默认 5 MB。调用方选择不同前缀与限制，例如封面 5 MB、壁纸与主题资源 8 MB、站点内容图片 5 MB。上传错误统一由调用方的 `abortUploadError` / `abortImageUploadError` 类辅助函数渲染：`ErrNoFile` 与各 `UploadError.Code` 被映射为带码信封（域内另有 `WAL0018`-`WAL0023`、`THM0078` 等更细的域级码），不再走裸 500。`ICN` 前缀的域级上传码已随图标子域删除（注册表留下空洞）。

`RemoveFile` 只接受上传目录下单层路径段。空字符串、`.`、`..`、含分隔符的名称以及包含 `..` 的名称都会被拒绝，防止被污染的数据库值删除目录外文件。文件不存在视为成功。

### 错误渲染

handler 把 `UploadError` 代码翻译为固定用户消息：超限返回 400 与大小提示，类型不符返回 400 与允许图片提示，魔数不符返回 400 “文件内容与类型不匹配”。部分旧 handler 对类型不符刻意返回 500；这一不一致属于既有响应契约。

### 静态服务

`GET`/`HEAD /uploads/*filepath` 注册在 `/api` 组之外，因此不受全局限流或 API 统计影响。handler 规范化路径、拒绝 `..`、对目录与缺失文件返回 404，并对存在文件设置：

- `Cache-Control: public, max-age=604800, immutable`
- `X-Content-Type-Options: nosniff`
- `X-Robots-Tag: noindex`
- `Content-Disposition: inline`
- `Content-Security-Policy: default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox`

只服务 `.jpg`、`.jpeg`、`.png`、`.gif`、`.webp`、`.svg` 六种扩展名，其他历史文件一律 404，避免上传目录中的 HTML/JS 被同源执行（`.svg` 自 2026-11 起只服务存量文件）。沙箱 CSP 进一步保证直接打开 SVG 时脚本不会运行。

由于文件名是内容不可变的随机名，替换图片会产生新 URL，旧 URL 可以无限缓存。

## SVG 上传已移除

`internal/upload/svg.go` 已在 2026-11（ADR-023）整文件删除：SVG 上传的扩展名/MIME/`<?xml` 开头/XML 结构化校验（禁 `script`、`foreignObject`、`on*` 事件、`javascript:` 等危险 URL、`DOCTYPE`/`ENTITY`）连同 `SaveSVG`/`SaveSVGHeader`/`SetIconsDir`/`IconsDir` 一起消失，`uploads/icons` 目录也不再由服务端创建。直接后果是同源服务用户上传 SVG 的存储型 XSS 面随功能一并消失：删除比 deny-list 清洗更彻底，而 SVG 清洗在 Go 生态没有成熟可替换库。

静态服务的扩展名白名单仍保留 `.svg`，仅用于**存量**图标文件的兼容读取；服务端已无任何写入 SVG 的代码路径。一旦存量文件清理完毕，可考虑把 `.svg` 从白名单移除。

## 用户名（登录名）改名

`PUT /api/users/login-name`（protect，PasswordResetSpec 限流）允许已登录用户修改用户名（即 `accountId` 字段），请求体 `{newLoginName, currentPassword}`，流程顺序固定：

1. **密码再认证**：中间件公开投影不含 password 哈希，服务重新带哈希加载后用 bcrypt 校验当前密码；
2. 与当前名相同（含折叠比较）返回 400；
3. **新名规则**（`ValidateLoginName`）：3–32 字符，正则 `^[A-Za-z_][A-Za-z0-9_-]{2,31}$`（首字符字母或下划线）；显式拒绝 `.`/`..`；内置黑名单子串匹配（admin/root/system/api 等，可与 `[security].username_blacklist` 词表合并）；保留名精确匹配（me/self/login/settings 等）；
4. **占用检查**按折叠小写比较：`accountIdLower` 唯一索引 + `loginnamereservations` 保留期（保留期豁免自己，大小写微调不被自己的旧名挡住）；
5. **改名冷却**：距上次改名不足 `[security].login_name_cooldown_days`（默认 7 天）时返回 400 与剩余天数（响应 `cooldownDays` 携带）；
6. **落库为两步定点写**：先把旧名的折叠小写写入 `loginnamereservations`（`login_name_reserve_days` 默认 90 天，期间他人不可注册或改名占用；集合带 `loginName_1` 唯一索引与 `reservedUntil_1` TTL 索引），再 `UpdateLoginName` 更新 `accountId`/`accountIdLower`/`loginNameChangedAt`；成功后写 `LOGIN_NAME_CHANGED` 审计事件，响应 `{message, accountId, cooldownDays}`。

大小写策略为 GitHub 式：存储保留原样，登录、唯一性与保留期一律按折叠小写判定，因此 `Admin` 与 `admin` 不可并存、登录不区分大小写。存量账号不做校验（grandfather，含旧规则遗留字符），规则只在注册与改名时生效。

`GET /api/users/check-login-name?name=`（protect）是改名前预检，返回 `{available, reason}`，复用同一套校验与占用/保留期检查。

## RSS

`GET /api/rss` 公开，返回以字符串拼接方式构建的 RSS 2.0 XML。订阅覆盖固定七天窗口，包含：

- 最近更新的剧集，标题带当前集数，链接到 `/episode/<id>`；
- 最近发布的单集，标题中的集数称呼经 `episodeRefText` 解析：单集自定义 `episodeLabel` 非空时用它（如「1（上）」），否则回退「第N集」，链接方式相同。

站点名与描述来自站点内容，缺失时回退默认值。标题与描述会做 XML 转义。`GET /api/rss/api-usage` 仅超管可访问，返回 API 调用统计。

## 翻译

`POST /api/translate` 与 `POST /api/translate/batch` 限流为每分钟 200 次，且刻意不要求认证。翻译流程分层：

1. `targetLang` 为 `zh` 时原样返回 key，并保留原始 JSON 类型。
2. 硬编码词典处理已知 UI 键，如 `twoFactor.*` 与 `report.*`；这些字符串是固定的。
3. 否则交给机器翻译：
   - 内存缓存上限 5000 条，TTL 24 小时；
   - 配置了 API key 时优先使用 Azure Translator；
   - 没有 Azure 时先试 MyMemory，再并行试 Google 与 Bing；
   - 结果通过合理性检查后才缓存。

超过 450 字符的文本会被切分。单请求 20 秒超时返回 504；批量请求 60 秒超时，端点上串行处理，内部非 Azure 路径使用 6 个并发 worker。不支持的目标语言返回 400。机器翻译为空时序列化为 `null`。

## 备份导出与导入

`/backup` 受双重保护：`Protect(creator, admin, superadmin)` 之后再内联要求 `superadmin`。因此两个端点对其他人一律 403。

导出遍历固定 14 个集合的白名单：`episodes`、`users`、`categories`、`banners`、`ratings`、`follows`、`favorites`、`histories`、`notifications`、`reports`、`sitecontents`、`singleepisodes`、`creatorprofiles`、`announcements`。单个集合失败会跳过而不中断整体导出。`users` 会脱敏：移除 `password`、`lastLoginIp`、`lastLoginRegion` 与 `deviceInfo`。响应是名为 `backup_<YYYY-MM-DD>.json` 的 JSON 附件。

导入接受 `{data, overwrite}` 并应用多项独立限制：

- 序列化数据最多 50 MB，按 UTF-16 码元计算，匹配旧实现的 JavaScript 字符串长度。
- 只处理白名单集合，其他集合报告为 `skipped: not allowed`。
- 每个集合在插入前按固定字段白名单清洗，白名单之外的字段会被丢弃。`episodes` 的白名单含 `extraVideos`，`singleepisodes` 的白名单含 `coverImage`（2026-12 随单集封面与附加视频功能补入）；handler 与 repository 各维护一份相同的白名单，新增字段须两处同步。
- 每个集合最多 10000 个文档，超出会被跳过并提示。
- `overwrite` 为真时，每个集合在事务内整体替换（先删全部再无序插入）；否则追加。
- 结果按集合报告插入数或错误/跳过字符串，并写入一条 `数据恢复` 审计记录。

HTTP 请求体限制对 `/api/backup/import` 单独放宽到 50 MB，且只对 JSON 请求体生效，不对表单编码生效。

## 分页

`internal/pagination` 提供追番、收藏夹、反馈等列表端点共用的契约：

- `page` 默认 1，必须为正；
- `limit` 默认 20，钳制到 `[1, 100]`；
- `Skip()` 为 `(page-1) * limit`；
- 空结果时 `TotalPages` 返回 0；
- 响应使用 `Result{list, page, limit, total, totalPages}`。

若干领域刻意偏离，未经兼容性决策不应统一：系列默认每页 50，剧集列表只有同时提供两个参数才分页，通知把负 limit 转为 1，部分管理列表没有上限钳制。

## 相关阅读

- [错误信封与错误码契约](error-envelope.md)：`{message, error, ref, status}` 响应体、UPL 上传错误映射与 BDP 请求体错误码。
- [请求生命周期与中间件管线](../architecture/request-lifecycle.md)：请求体大小限制与静态路由位置。
- [账号安全能力](../auth/account-security.md)：密码再认证与 2FA 策略。
- [内容目录 API](content-catalog.md)：上传调用点。
- [CMS 与站点内容 API](cms-and-site-content.md)：主题收敛为单壁纸槽、图标子域删除后的 API 形状。
- [部署与运行时](../operations/deployment-and-runtime.md)：上传目录配置与启动时创建的目录。
