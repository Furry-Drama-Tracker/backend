// Package service 承载认证与用户域的领域逻辑（登录分支流、refresh 轮换、
// 设备登录码链、2FA、导出）。handler 层负责 HTTP 解析与响应组装。
package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"

	altchalib "github.com/altcha-org/altcha-lib-go/v2"
	"github.com/gin-gonic/gin"
	webauthnlib "github.com/go-webauthn/webauthn/webauthn"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/authlog"
	"github.com/Furry-Drama-Tracker/backend/internal/code"
	"github.com/Furry-Drama-Tracker/backend/internal/config"
	"github.com/Furry-Drama-Tracker/backend/internal/email"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/ipregion"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// DefaultSuperAdminEmail 是超管默认邮箱（requireEmailChanged 判定）。
const DefaultSuperAdminEmail = "admin@furry09.com"

// DeletionGraceDays 是注销宽限期（对齐 7 天）。
const DeletionGraceDays = 7

// CodeTTL 是验证码有效期（对齐 10 分钟）。
const CodeTTL = 10 * time.Minute

// AuthService 是认证域服务，聚合认证所需的全部依赖。
type AuthService struct {
	Repos    *repository.Repos
	Signer   *auth.Signer
	Mail     *email.Client
	IPRegion *ipregion.Client
	Config   *config.Config

	EmailVerifyCodes *code.Store
	// EmailOTPCodes 是 2FA 邮件 OTP 第二因素验证码存储（独立于注册/登录验证码，
	// 避免同码跨流程误消费）。
	EmailOTPCodes *code.Store

	// Passkey（WebAuthn）：引擎实例（构造失败为 nil → 路由 503）与仪式会话存储。
	passkeyWA        *webauthnlib.WebAuthn
	passkeyCeremonies *ceremonyStore

	// QQ 是外部身份 provider（预留；未配置凭据时为 disabled 占位实现）。
	QQ OAuthProvider

	// Rec 是认证诊断事件记录器（可选，nil 时静默）。
	Rec *authlog.Recorder
}

// NewAuthService 构造认证服务并初始化验证码内存存储。
func NewAuthService(cfg *config.Config, repos *repository.Repos, signer *auth.Signer, mail *email.Client, ipr *ipregion.Client) *AuthService {
	// WebAuthn 引擎：配置缺失/非法时仅告警不致命（Passkey 路由会回 503，
	// 其余认证方式不受影响）。RPID/Origins 由 config.Load 兜底推导，此处一般不会失败。
	wa, waErr := webauthnlib.New(&webauthnlib.Config{
		RPID:          cfg.WebAuthn.RPID,
		RPDisplayName: cfg.WebAuthn.RPName,
		RPOrigins:     cfg.WebAuthn.Origins,
	})
	if waErr != nil {
		slog.Warn("WebAuthn 引擎初始化失败，Passkey 功能将不可用", "err", waErr)
		wa = nil
	}
	if wa != nil && (cfg.WebAuthn.RPID == "" || len(cfg.WebAuthn.Origins) == 0) {
		slog.Warn("WebAuthn 配置不完整（rp_id/origins 为空），Passkey 功能将不可用")
		wa = nil
	}
	return &AuthService{
		Repos:             repos,
		Signer:            signer,
		Mail:              mail,
		IPRegion:          ipr,
		Config:            cfg,
		EmailVerifyCodes:  code.NewStore(CodeTTL),
		EmailOTPCodes:     code.NewStore(CodeTTL),
		passkeyWA:         wa,
		passkeyCeremonies: newCeremonyStore(),
		QQ:                NewQQProvider(cfg.OAuth.QQAppID, cfg.OAuth.QQAppKey),
	}
}

// AltchaHMACSecret 派生 altcha HMAC 签名密钥字符串：优先配置，
// 缺省 sha256("altcha-"+JWT_SECRET) 的 hex（固定派生规则，勿改）。
func (s *AuthService) AltchaHMACSecret() string {
	if k := s.Config.JWT.AltchaHMACKey; k != "" {
		return k
	}
	sum := sha256.Sum256([]byte("altcha-" + s.Config.JWT.Secret))
	return hex.EncodeToString(sum[:])
}

// VerifyAltcha 校验 altcha payload（官方 altcha-lib-go）；DEV_API_TOKEN 配置且
// x-dev-token 匹配时直接通过（固定行为）。
// derive key 按挑战携带的 algorithm 分派：Argon2id（当前算法）走 argon2id KDF，
// SHA 系列保留以兼容发布过渡期（≤5min）在途的旧 SHA-256 挑战。
func (s *AuthService) VerifyAltcha(payload, devToken string) bool {
	if s.Config.JWT.DevAPIToken != "" && devToken == s.Config.JWT.DevAPIToken {
		return true
	}
	if payload == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	var p altchalib.Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return false
	}
	res, err := altchalib.VerifySolution(altchalib.VerifySolutionOptions{
		Challenge:           p.Challenge,
		Solution:            p.Solution,
		DeriveKey:           altchaDeriveKey(p.Challenge.Parameters.Algorithm),
		HMACSignatureSecret: s.AltchaHMACSecret(),
	})
	return err == nil && res.Verified
}

// altchaDeriveKey 按挑战 algorithm 选择 KDF。未知算法落到 SHA 分支并因
// "unsupported SHA algorithm" 校验失败（fail-closed）。
func altchaDeriveKey(algorithm string) altchalib.DeriveKeyFunc {
	if algorithm == "Argon2id" {
		return altchalib.DeriveKeyArgon2id()
	}
	return altchalib.DeriveKeySHA()
}

// CreateCaptcha 生成 altcha 挑战（官方库；Argon2id, cost 1, memoryCost 16384 KiB,
// parallelism 1, keyLength 32, 5min 过期）。
//
// 难度模型：keyPrefix 取 counter=0 派生键的前 16 字节（确定性 counter 模式），
// 求解恰好等于 1 次 Argon2id 运算——内存困难（16 MiB）抵抗 GPU/ASIC 加速，
// 且对老设备是可承受的最小工作量（无 WebCrypto 依赖，纯 WASM）。
// memoryCost/parallelism 必须显式携带：Go 库缺省 64 MiB 与前端 widget 缺省
// 16 MiB 不一致，缺字段会导致两端 KDF 参数错位、验证恒失败。
// cost/memoryCost/parallelism 为固定契约，勿改（前端求解 worker 按同参数求解）。
func (s *AuthService) CreateCaptcha() (altchalib.Challenge, error) {
	expires := time.Now().Add(5 * time.Minute)
	counter := 0
	return altchalib.CreateChallenge(altchalib.CreateChallengeOptions{
		Algorithm:           "Argon2id",
		DeriveKey:           altchalib.DeriveKeyArgon2id(),
		Cost:                1,
		MemoryCost:          16384,
		Parallelism:         1,
		KeyLength:           32,
		Counter:             &counter,
		HMACSignatureSecret: s.AltchaHMACSecret(),
		ExpiresAt:           &expires,
	})
}

// SkipVerification 判断是否跳过邮箱/设备验证：仅非生产且邮箱在 DEMO_EMAILS 中
// （固定行为）。
func (s *AuthService) SkipVerification(u *model.User) bool {
	if s.Config.IsDev && containsFoldSlice(s.Config.JWT.DemoEmails, strings.ToLower(u.Email)) {
		return true
	}
	return false
}

// ForceEmailChange 判断超管是否未改默认邮箱（响应中的 forceEmailChange 字段）。
func (s *AuthService) ForceEmailChange(u *model.User) bool {
	return u.Role == "superadmin" && u.Email == DefaultSuperAdminEmail
}

// SessionUserJSON 组装登录/refresh 响应的用户对象（字段集为固定契约，勿增删）。
// 本期扩展：新增 uid（数字用户锚）、force2FASetup（管理员未开 2FA 的强制设置标记）
// 与 twoFactorEnabled（前端 2FA 状态展示的权威来源——此前缺失导致
// account-security/two-factor 页面刷新后无法检测状态）。
func (s *AuthService) SessionUserJSON(u *model.User) gin.H {
	return gin.H{
		"_id":                u.ID.Hex(),
		"uid":                u.UID,
		"accountId":          u.AccountID,
		"username":           u.Username,
		"email":              u.Email,
		"isEmailVerified":    u.IsEmailVerified,
		"role":               u.Role,
		"twoFactorEnabled":   u.TwoFactorEnabled,
		"forceEmailChange":   s.ForceEmailChange(u),
		"force2FASetup":      requiresTwoFactorSetup(u),
		"backgroundPrefs":    u.BackgroundPrefs,
		"personalWallpapers": nonNilWallpapers(u.PersonalWallpapers),
	}
}

// MeJSON 组装 /me 响应（字段集为固定契约，勿增删）。
// 本期扩展：新增 uid、force2FASetup 与 twoFactorEnabled（同上）。
func (s *AuthService) MeJSON(u *model.User) gin.H {
	return gin.H{
		"_id":                    u.ID.Hex(),
		"uid":                    u.UID,
		"accountId":              u.AccountID,
		"username":               u.Username,
		"email":                  u.Email,
		"isEmailVerified":        u.IsEmailVerified,
		"role":                   u.Role,
		"avatar":                 u.Avatar,
		"emailNotificationPrefs": u.EmailNotificationPrefs,
		"twoFactorEnabled":       u.TwoFactorEnabled,
		"force2FASetup":          requiresTwoFactorSetup(u),
		"backgroundPrefs":        u.BackgroundPrefs,
		"personalWallpapers":     nonNilWallpapers(u.PersonalWallpapers),
	}
}

// requiresTwoFactorSetup 判断是否应向响应附加 force2FASetup 标记
// （admin/superadmin 角色且 2FA 未开启）。
func requiresTwoFactorSetup(u *model.User) bool {
	return (u.Role == "admin" || u.Role == "superadmin") && !u.TwoFactorEnabled
}

// nonNilWallpapers 把 nil 墙纸数组归一化为空数组（输出恒为数组，固定契约）。
func nonNilWallpapers(w []model.Wallpaper) []model.Wallpaper {
	if w == nil {
		return []model.Wallpaper{}
	}
	return w
}

// IssueSession 签发双 token、创建会话、设置 cookie 并写审计日志（登录成功路径）。
// credCheckedAt 是调用方凭据校验的起点：插入会话后复核 passwordChangedAt /
// revocationEpoch，若期间发生过全量吊销（改密/重置/改邮/管理员下线/重用检测），
// 立即作废刚插入的会话——否则与吊销竞态的登录会逃脱吊销
// （审计 X-21f6aa2c74 / X-23bf32c411）。
func (s *AuthService) IssueSession(c *gin.Context, u *model.User, deviceInfo model.DeviceInfo, ip string, action string, credCheckedAt time.Time) error {
	accessToken, err := s.Signer.Sign(u.ID.Hex(), "access", s.Config.JWT.AccessTTL, map[string]string{"jti": auth.RandomHex(24)})
	if err != nil {
		return err
	}
	// refresh 带随机 jti（固定规则，勿改——jti 用于会话轮换标识），保证每次轮换生成唯一令牌。
	refreshToken, err := s.Signer.Sign(u.ID.Hex(), "refresh", s.Config.JWT.RefreshTTL, map[string]string{"jti": auth.RandomHex(24)})
	if err != nil {
		return err
	}
	// 设备令牌：优先复用请求携带的 fdt-device cookie；缺失（首次登录/清 cookie/
	// 换设备）则新签发。哈希随会话落库，cookie 下发浏览器（只认哈希，不认明文）。
	// "已知设备"判定只认此哈希（login.go），User-Agent 不再作为信任依据。
	deviceToken := auth.GetDeviceToken(c)
	if deviceToken == "" {
		deviceToken = auth.RandomHex(32)
	}
	session := &model.UserSession{
		UserID:           u.ID,
		TokenHash:        auth.HashToken(accessToken),
		RefreshTokenHash: auth.HashToken(refreshToken),
		DeviceTokenHash:  auth.HashToken(deviceToken),
		DeviceInfo:       deviceInfo,
		IP:               ip,
		IsActive:         true,
		LoginAt:          time.Now(),
		LastActiveAt:     time.Now(),
	}
	if err := s.Repos.Sessions.Create(c.Request.Context(), session); err != nil {
		return err
	}
	// 签发后栅栏：凭据校验开始后若发生过全量吊销，本会话立即作废。
	if fresh, ferr := s.Repos.Users.FindByID(c.Request.Context(), u.ID); ferr == nil {
		epoch := fresh.RevocationEpoch != nil && fresh.RevocationEpoch.After(credCheckedAt)
		pwChanged := fresh.PasswordChangedAt != nil && fresh.PasswordChangedAt.After(credCheckedAt)
		if epoch || pwChanged {
			_ = s.Repos.Sessions.DeactivateByTokenHash(c.Request.Context(), session.TokenHash, model.RevokeSecurityFence)
			s.Rec.Record(model.AuthEvent{
				Event:  model.AuthEventSessionRevoked,
				UserID: &u.ID,
				Reason: model.RevokeSecurityFence,
				Detail: "session issued concurrently with global revocation; deactivated by post-issue fence",
			})
			return errors.NewKeyC("AUT0115", 401, "登录状态已失效，请重新登录", "auth.sessionSuperseded")
		}
	}
	auth.SetAuthCookies(c, accessToken, refreshToken, !s.Config.IsDev)
	auth.SetDeviceCookie(c, deviceToken, !s.Config.IsDev)
	// 审计（失败静默）。
	go s.Audit(c.Request.Context(), u, action, "auth", "User "+strings.ToLower(action)+" success", ip)
	return nil
}

// Audit 写审计日志（失败静默，对齐 logManual 的 catch(()=>{})）。
func (s *AuthService) Audit(ctx context.Context, u *model.User, action, target, details, ip string) {
	userID := u.ID
	userName := u.Username
	if userName == "" {
		userName = u.AccountID
	}
	_ = s.Repos.AuditLogs.Create(ctx, &model.AuditLog{
		UserID:   &userID,
		UserName: userName,
		Action:   action,
		Target:   target,
		Details:  details,
		IP:       ip,
	})
}

// ClientIP 返回客户端 IP。解析规则由引擎级代理标头配置统一决定
// （server/app.go 按 [server] 配置装配：标头清单、信任开关、受信代理来源校验），
// 本层不再手写解析。
func (s *AuthService) ClientIP(c *gin.Context) string {
	return c.ClientIP()
}

// EmailRegex 是邮箱格式校验（对齐 register L169）。
var EmailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// AccountIDRegex 是 accountId 校验（对齐 register L172）。
var AccountIDRegex = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

func containsFoldSlice(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}
