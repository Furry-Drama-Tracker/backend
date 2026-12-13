// Package model 定义 MongoDB 文档的 struct 映射（无 ODM，官方驱动直接读写）。
//
// 字段名与既有集合数据形态一致（勿改 bson 标签），collection 名取 Mongo 默认
// 小写复数（users / usersessions / usedtokens / notifications / auditlogs /
// apiusages / sitecontents / settings）。
//
// 说明：
//   - password / twoFactorSecret / twoFactorBackupCodes 仅用于写读，JSON 响应
//     中永不输出（handler 层用 DTO 组装，这里用 json:"-" 双保险）。
//   - primitive.ObjectID 的 JSON 序列化自动输出 24 位 hex 字符串，消费方依赖
//     此 _id 输出格式。
package model

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// User 对应用户文档（users 集合）。
type User struct {
	ID primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	// UID 是不可变的数字用户锚（首个用户/seed 账号 = 0，仅表示注册顺序，无角色语义）。
	// 权限判定只看 Role；uid 由 counters 集合原子发号，注册后永不变更。
	UID int64 `bson:"uid" json:"uid"`
	AccountID string `bson:"accountId" json:"accountId"`
	// AccountIDLower 是 accountId 的折叠小写（GitHub 式大小写策略）：登录查找、
	// 唯一性判定一律走它（accountIdLower_1 唯一索引）；存储保留原样大小写。
	AccountIDLower        string             `bson:"accountIdLower" json:"-"`
	Username               string             `bson:"username" json:"username"`
	// Email 是可选字段（omitempty，email_unique_sparse_v1 迁移起）：无邮箱用户
	//（如外部登录直接发号）文档不含该字段，稀疏唯一索引 email_1 不对其计唯一性。
	// 写入口径不得写 email:""——空串是"字段存在"，仍占唯一性槽；有无邮箱以字段缺省为准。
	Email                  string             `bson:"email,omitempty" json:"email"`
	Password               string             `bson:"password" json:"-"`
	Avatar                 string             `bson:"avatar" json:"avatar"`
	// LoginNameChangedAt 是最近一次用户名（accountId）改名时间（nil=从未改过），
	// 改名冷却检查使用。
	LoginNameChangedAt     *time.Time         `bson:"loginNameChangedAt,omitempty" json:"loginNameChangedAt,omitempty"`
	DeviceInfo             DeviceInfo             `bson:"deviceInfo" json:"deviceInfo"`
	LastLoginAt            *time.Time             `bson:"lastLoginAt" json:"lastLoginAt"`
	LastLoginIP            string                 `bson:"lastLoginIp" json:"lastLoginIp"`
	LastLoginRegion        string                 `bson:"lastLoginRegion" json:"lastLoginRegion"`
	DeletionRequestedAt    *time.Time             `bson:"deletionRequestedAt" json:"deletionRequestedAt"`
	IsEmailVerified        bool                   `bson:"isEmailVerified" json:"isEmailVerified"`
	Role                   string                 `bson:"role" json:"role"`
	PasswordChangedAt      *time.Time             `bson:"passwordChangedAt" json:"passwordChangedAt"`
	// RevocationEpoch 是会话吊销纪元：每次 DeactivateAllByUser（管理员下线/
	// 改邮/重用检测/改密/重置等）刷新。refresh 插入后栅栏与登录签发栅栏
	// 以它覆盖"非改密类"全量吊销（审计 X-a3b1f5f82e / X-21f6aa2c74）。
	RevocationEpoch        *time.Time             `bson:"revocationEpoch,omitempty" json:"-"`
	TwoFactorEnabled       bool                   `bson:"twoFactorEnabled" json:"twoFactorEnabled"`
	TwoFactorSecret        string                 `bson:"twoFactorSecret" json:"-"`
	TwoFactorBackupCodes   []string               `bson:"twoFactorBackupCodes" json:"-"`
	TwoFactorLastStep      int64                  `bson:"twoFactorLastStep" json:"-"` // 最近被接受的 TOTP 时间步（Unix 秒/30），用于拒绝同一步重放
	EmailNotificationPrefs EmailNotificationPrefs `bson:"emailNotificationPrefs" json:"emailNotificationPrefs"`
	BackgroundPrefs        BackgroundPrefs        `bson:"backgroundPrefs" json:"backgroundPrefs"`
	PersonalWallpapers     []Wallpaper            `bson:"personalWallpapers" json:"personalWallpapers"`
	// ThemeID 是旧版单主题选择（遗留字段）：读取时按 ThemeApplyWallpaper
	// 拆分到背景槽；新写入统一落到背景槽字段。
	ThemeID primitive.ObjectID `bson:"themeId,omitempty" json:"themeId"`
	// ThemeApplyWallpaper 是旧版应用组合（遗留字段；themeApplyIcons 已随
	// SVG 图标功能移除，存量文档中的该字段被忽略）。
	ThemeApplyWallpaper *bool `bson:"themeApplyWallpaper,omitempty" json:"themeApplyWallpaper"`
	// ThemeWallpaperID 是背景槽的当前主题（零值表示未设置，
	// 回退站点默认主题的壁纸部分）。
	ThemeWallpaperID primitive.ObjectID `bson:"themeWallpaperId,omitempty" json:"themeWallpaperId"`
	LoginAttempts          int                    `bson:"loginAttempts" json:"-"`
	LockUntil              int64                  `bson:"lockUntil" json:"-"`
	CreatedAt              time.Time              `bson:"createdAt" json:"createdAt"`
	// VersionKey 是文档版本键 __v。
	VersionKey int `bson:"__v,omitempty" json:"__v"`
}

// DeviceInfo 设备信息子文档（User 与 UserSession 共用）。
type DeviceInfo struct {
	Browser        string `bson:"browser" json:"browser"`
	BrowserVersion string `bson:"browserVersion" json:"browserVersion"`
	OS             string `bson:"os" json:"os"`
	OSVersion      string `bson:"osVersion" json:"osVersion"`
	DeviceType     string `bson:"deviceType" json:"deviceType"`
	DeviceModel    string `bson:"deviceModel" json:"deviceModel"`
	ScreenWidth    int    `bson:"screenWidth" json:"screenWidth"`
	ScreenHeight   int    `bson:"screenHeight" json:"screenHeight"`
	Language       string `bson:"language" json:"language"`
	UserAgent      string `bson:"userAgent" json:"userAgent"`
	Carrier        string `bson:"carrier" json:"carrier"`
	DeviceName     string `bson:"deviceName,omitempty" json:"deviceName,omitempty"`
}

// EmailNotificationPrefs 邮件通知偏好（7 键全默认 true）。
type EmailNotificationPrefs struct {
	EpisodeUpdate    bool `bson:"episodeUpdate" json:"episodeUpdate"`
	NewDeviceLogin   bool `bson:"newDeviceLogin" json:"newDeviceLogin"`
	FeedbackReply    bool `bson:"feedbackReply" json:"feedbackReply"`
	FriendLinkStatus bool `bson:"friendLinkStatus" json:"friendLinkStatus"`
	FriendLinkApply  bool `bson:"friendLinkApply" json:"friendLinkApply"`
	Announcement     bool `bson:"announcement" json:"announcement"`
	ReviewResult     bool `bson:"reviewResult" json:"reviewResult"`
}

// DefaultEmailNotificationPrefs 返回 7 键全 true 的默认偏好。
func DefaultEmailNotificationPrefs() EmailNotificationPrefs {
	return EmailNotificationPrefs{true, true, true, true, true, true, true}
}

// BackgroundPrefs 背景偏好子文档（默认 image:” enabled:false opacity:30 blur:0）。
type BackgroundPrefs struct {
	Image   string `bson:"image" json:"image"`
	Enabled bool   `bson:"enabled" json:"enabled"`
	Opacity int    `bson:"opacity" json:"opacity"`
	Blur    int    `bson:"blur" json:"blur"`
}

// DefaultBackgroundPrefs 返回默认背景偏好。
func DefaultBackgroundPrefs() BackgroundPrefs {
	return BackgroundPrefs{Image: "", Enabled: false, Opacity: 30, Blur: 0}
}

// Wallpaper 个人壁纸项。
type Wallpaper struct {
	URL     string    `bson:"url" json:"url"`
	Name    string    `bson:"name" json:"name"`
	AddedAt time.Time `bson:"addedAt" json:"addedAt"`
}

// UserSession 对应用户会话文档（usersessions 集合）。
type UserSession struct {
	ID               primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	UserID           primitive.ObjectID `bson:"userId" json:"userId"`
	TokenHash        string             `bson:"tokenHash,omitempty" json:"tokenHash,omitempty"`
	RefreshTokenHash string             `bson:"refreshTokenHash,omitempty" json:"refreshTokenHash,omitempty"`
	DeviceInfo       DeviceInfo         `bson:"deviceInfo" json:"deviceInfo"`
	// DeviceTokenHash 是设备令牌（fdt-device cookie）的 sha256 哈希：
	// "已知设备"识别的唯一信任依据；User-Agent 客户端完全可控、可枚举重放，
	// 仅作展示字段。旧会话无此字段 → 不匹配（fail-closed），
	// 下次登录走一次设备验证码后写入。
	DeviceTokenHash string     `bson:"deviceTokenHash,omitempty" json:"-"`
	IP              string     `bson:"ip" json:"ip"`
	IsActive        bool       `bson:"isActive" json:"isActive"`
	LoginAt         time.Time  `bson:"loginAt" json:"loginAt"`
	LastActiveAt    time.Time  `bson:"lastActiveAt" json:"lastActiveAt"`
	LogoutAt        *time.Time `bson:"logoutAt" json:"logoutAt"`
	// RevokeReason 是会话被置为 inactive 的原因（取值见 Revoke* 常量）。
	// 排障用：用户报"掉登录"时据此判断是用户登出、改密、重用检测还是 cron 过期。
	RevokeReason string `bson:"revokeReason,omitempty" json:"revokeReason,omitempty"`
}

// UsedToken 一次性令牌去重表（usedtokens 集合，expiresAt 建 TTL 索引自动删除）。
type UsedToken struct {
	ID        primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	TokenHash string             `bson:"tokenHash" json:"tokenHash"`
	Purpose   string             `bson:"purpose" json:"purpose"`
	ExpiresAt time.Time          `bson:"expiresAt" json:"expiresAt"`
}

// Notification 通知文档（notifications 集合）。
type Notification struct {
	ID             primitive.ObjectID  `bson:"_id,omitempty" json:"_id"`
	UserID         primitive.ObjectID  `bson:"userId" json:"userId"`
	EpisodeID      *primitive.ObjectID `bson:"episodeId" json:"episodeId,omitempty"`
	EpisodeTitle   string              `bson:"episodeTitle" json:"episodeTitle"`
	EpisodeTitleEn string              `bson:"episodeTitleEn" json:"episodeTitleEn"`
	Type           string              `bson:"type" json:"type"`
	Link           string              `bson:"link" json:"link"`
	Message        string              `bson:"message" json:"message"`
	Metadata       primitive.M         `bson:"metadata" json:"metadata"`
	IsRead         bool                `bson:"isRead" json:"isRead"`
	CreatedAt      time.Time           `bson:"createdAt" json:"createdAt"`
}

// AuditLog 审计日志文档（auditlogs 集合）。
type AuditLog struct {
	ID        primitive.ObjectID  `bson:"_id,omitempty" json:"_id"`
	AdminID   *primitive.ObjectID `bson:"adminId" json:"adminId"`
	AdminName string              `bson:"adminName" json:"adminName"`
	UserID    *primitive.ObjectID `bson:"userId" json:"userId"`
	UserName  string              `bson:"userName" json:"userName"`
	Action    string              `bson:"action" json:"action"`
	Target    string              `bson:"target" json:"target"`
	Details   string              `bson:"details" json:"details"`
	IP        string              `bson:"ip" json:"ip"`
	UserAgent string              `bson:"userAgent" json:"userAgent"`
	CreatedAt time.Time           `bson:"createdAt" json:"createdAt"`
}

// ApiUsage 接口调用统计（apiusages 集合，endpoint+date 唯一）。
type ApiUsage struct {
	ID       primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	Endpoint string             `bson:"endpoint" json:"endpoint"`
	Method   string             `bson:"method" json:"method"`
	Count    int64              `bson:"count" json:"count"`
	Date     string             `bson:"date" json:"date"`
}

// SiteContent 站点内容（sitecontents 集合，key 唯一；email 键存 SMTP 配置 JSON）。
type SiteContent struct {
	ID        primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	Key       string             `bson:"key" json:"key"`
	Title     string             `bson:"title" json:"title"`
	Content   string             `bson:"content" json:"content"`
	UpdatedAt time.Time          `bson:"updatedAt" json:"updatedAt"`
	// VersionKey 是文档版本键 __v。
	VersionKey int `bson:"__v,omitempty" json:"__v"`
}

// Setting 迁移标记集合（settings；以原生 db.collection 方式直接读写，不走模型映射）。
type Setting struct {
	ID    primitive.ObjectID `bson:"_id,omitempty" json:"_id"`
	Key   string             `bson:"key" json:"key"`
	Value primitive.M        `bson:"value" json:"value"`
}
