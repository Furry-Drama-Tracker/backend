package handler

import (
	"net/url"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/middleware"
)

// twoFactorKeyHex 派生 2FA 字段加密密钥（ENCRYPTION_KEY 或 JWT_SECRET）。
func (h *Auth) twoFactorKeyHex() string {
	return auth.FieldKey(h.Config.JWT.EncryptionKey, h.Config.JWT.Secret)
}

// Enable2FA POST /api/2fa/enable（protect）：生成 TOTP secret + 备份码并加密存储。
// 已启用时直接拒绝——否则一次带有效会话的请求就能把 2FA 静默关掉（twoFactorEnabled=false）。
// 角色门控：普通用户禁开（2FA 是创作者及以上才开放的能力）；创作者可选。
// @Summary 开启 2FA（生成密钥）
// @Tags 2FA
// @Security bearerAuth
// @Produce json
// @Success 200 {object} map[string]any "secret/backupCodes/otpauthUrl"
// @Router /2fa/enable [post]
func (h *Auth) Enable2FA(c *gin.Context) {
	// 密码再认证：2FA 注册是凭据生命周期写入——植入一个新的持久凭据
	// （TOTP secret + 10 个备份码，且响应明文下发）。仅持有效会话不应
	// 授权该写入：被窃会话（XSS、令牌泄露、无人值守浏览器）若能植入
	// 自有第二因素，将获得跨密码轮换存续、所有者无法自助移除的持久
	// 凭据。与 passkey 注册/删除、登录名与邮箱修改一致要求当前密码
	// （前端需同步在开启 2FA 入口采集 currentPassword，复用 passkey
	// 流程的 PAS0016/PAS0017 提示交互）。
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	_ = c.ShouldBindJSON(&req)
	if !h.reauthPassword(c, req.CurrentPassword) {
		return
	}
	user, _ := middleware.GetUser(c)
	if user.Role == middleware.RoleUser {
		errors.AbortCoded(c, 403, "TFA0001", "普通用户不可开启两步验证", h.Config.IsDev)
		return
	}
	u, err := h.Svc.Repos.Users.FindByIDWithAllSecrets(c.Request.Context(), user.ID)
	if err != nil {
		errors.Abort500C(c, "TFA0002", "服务器错误", err, h.Config.IsDev)
		return
	}
	// 已启用：不允许用 enable 覆盖既有 secret（那等价于无验证关闭 2FA）。
	// 需要重置请先走 /2fa/disable（要求 TOTP 或备份码）。
	if u.TwoFactorEnabled {
		errors.AbortCoded(c, 400, "TFA0003", "2FA already enabled; disable it before re-enrolling", h.Config.IsDev)
		return
	}
	secret := auth.GenerateSecret()
	backup := auth.GenerateBackupCodes()
	keyHex := h.twoFactorKeyHex()
	// secret 需要可逆（要复算 TOTP），备份码只需单向验证 → 只存哈希。
	// 加密 fail-closed（ADR-024）：失败返回错误，绝不静默存明文。
	encSecret, err := auth.EncryptField(secret, keyHex)
	if err != nil {
		errors.Abort500C(c, "TFA0017", "服务器错误", err, h.Config.IsDev)
		return
	}
	if err := h.Svc.Repos.Users.SetTwoFactorSetup(c.Request.Context(), user.ID,
		encSecret, auth.HashBackupCodes(backup), false); err != nil {
		errors.Abort500C(c, "TFA0004", "服务器错误", err, h.Config.IsDev)
		return
	}
	h.Svc.Audit(c.Request.Context(), u, "2FA_SETUP_INITIATED", "auth", "User initiated 2FA setup", h.clientIP(c))
	// otpauth 的 secret 参数按 otpauth:// 规范必须是 RFC 4648 Base32（无填充大写）；
	// 内部存储格式是标准 base64（既有格式勿改），此处转换供 2FA 工具识别二维码与手动密钥。
	secretBase32, derr := auth.SecretBase32(secret)
	if derr != nil {
		errors.Abort500C(c, "TFA0005", "服务器错误", err, h.Config.IsDev)
		return
	}
	otpauthURL := "otpauth://totp/" + url.PathEscape("FurryDrama:"+u.AccountID) + "?secret=" + secretBase32 + "&issuer=FurryDrama"
	c.JSON(200, gin.H{
		"secret":       secret,       // 内部 base64 格式（既有响应字段，保持兼容）
		"secretBase32": secretBase32, // 2FA 工具识别的格式（二维码/手动输入）
		"backupCodes":  backup,
		"otpauthUrl":   otpauthURL,
	})
}

// VerifyEnable2FA POST /api/2fa/verify-enable（protect）：TOTP 校验后启用 2FA。
// @Summary 确认开启 2FA
// @Tags 2FA
// @Security bearerAuth
// @Accept json
// @Param body body object true "TOTP 码"
// @Success 200 {object} map[string]string
// @Router /2fa/verify-enable [post]
func (h *Auth) VerifyEnable2FA(c *gin.Context) {
	var req struct {
		Token string `json:"token"`
	}
	_ = c.ShouldBindJSON(&req)
	user, _ := middleware.GetUser(c)
	if user.Role == middleware.RoleUser {
		errors.AbortCoded(c, 403, "TFA0006", "普通用户不可开启两步验证", h.Config.IsDev)
		return
	}
	u, err := h.Svc.Repos.Users.FindByIDWithAllSecrets(c.Request.Context(), user.ID)
	if err != nil || u.TwoFactorSecret == "" {
		errors.AbortCoded(c, 400, "TFA0007", "2FA not set up", h.Config.IsDev)
		return
	}
	secret, err := auth.DecryptField(u.TwoFactorSecret, h.twoFactorKeyHex())
	if err != nil {
		errors.Abort500C(c, "TFA0018", "服务器错误", err, h.Config.IsDev)
		return
	}
	if !auth.VerifyTOTP(secret, req.Token) {
		errors.AbortCoded(c, 400, "TFA0008", "Invalid verification code", h.Config.IsDev)
		return
	}
	if err := h.Svc.Repos.Users.EnableTwoFactor(c.Request.Context(), user.ID); err != nil {
		errors.Abort500C(c, "TFA0009", "服务器错误", err, h.Config.IsDev)
		return
	}
	h.Svc.Audit(c.Request.Context(), u, "2FA_ENABLED", "auth", "User enabled 2FA", h.clientIP(c))
	c.JSON(200, gin.H{"message": "2FA enabled successfully"})
}

// Disable2FA POST /api/2fa/disable（protect）：TOTP/备份码校验后关闭 2FA。
// @Summary 关闭 2FA
// @Tags 2FA
// @Security bearerAuth
// @Accept json
// @Param body body object true "TOTP 或备份码"
// @Success 200 {object} map[string]string
// @Router /2fa/disable [post]
func (h *Auth) Disable2FA(c *gin.Context) {
	var req struct {
		Token string `json:"token"`
	}
	_ = c.ShouldBindJSON(&req)
	user, _ := middleware.GetUser(c)
	// 管理员/超管强制开启 2FA：不允许自行关闭（解锁走 useradmin CLI 的 clear-2fa，
	// CLI 会吊销全部会话并要求重新走强制设置流程）。
	if user.Role == middleware.RoleAdmin || user.Role == middleware.RoleSuperAdmin {
		errors.AbortCoded(c, 403, "TFA0010", "管理员账号强制开启两步验证，不可自行关闭", h.Config.IsDev)
		return
	}
	// 账户级预算（X-8c4539699f/X-366fdd0a55）：TOTP/备份码比较前占用登录
	// 失败预算并执行锁定门禁——本路径原先只受 IP 键限流，轮换源 IP 即可
	// 无限猜测第二因素。与登录路径同源，语义见 service/reauth.go。
	if err := h.Svc.ReserveReauthBudget(c.Request.Context(), user.ID); err != nil {
		errors.AbortWithAppError(c, err, h.Config.IsDev)
		return
	}
	u, err := h.Svc.Repos.Users.FindByIDWithAllSecrets(c.Request.Context(), user.ID)
	if err != nil || !u.TwoFactorEnabled {
		errors.AbortCoded(c, 400, "TFA0011", "2FA not enabled", h.Config.IsDev)
		return
	}
	keyHex := h.twoFactorKeyHex()
	secret, err := auth.DecryptField(u.TwoFactorSecret, keyHex)
	if err != nil {
		errors.Abort500C(c, "TFA0019", "服务器错误", err, h.Config.IsDev)
		return
	}
	// 配置完整性兜底（ADR-019）：密钥与备份码均已丢失（如历史版本对投影加载的
	// user 做整文档 Save 把 twoFactorSecret 清空）时，2FA 已不存在任何可验证
	// 凭据——继续要求验证码会把账户永久锁死（登录侧 Login2FA 对空 secret 同样
	// 不尝试校验）。此时允许持有效会话的账户所有者直接关闭 2FA 重新设置；
	// 正常账户（secret 或备份码非空）行为不变，仍必须通过 TOTP/备份码校验。
	if secret == "" && len(u.TwoFactorBackupCodes) == 0 {
		if err := h.Svc.Repos.Users.DisableTwoFactor(c.Request.Context(), user.ID); err != nil {
			errors.Abort500C(c, "TFA0012", "服务器错误", err, h.Config.IsDev)
			return
		}
		h.Svc.Audit(c.Request.Context(), u, "2FA_DISABLED", "auth", "User disabled 2FA (no verifiable credential stored)", h.clientIP(c))
		c.JSON(200, gin.H{"message": "2FA disabled successfully"})
		return
	}
	// 备份码命中即视为消费（命中旧格式时一并升级为哈希）；随后 DisableTwoFactor
	// 会清空全部备份码，故无需另行写回。
	_, backupHit := auth.ConsumeBackupCode(u.TwoFactorBackupCodes, req.Token, keyHex)
	if !auth.VerifyTOTP(secret, req.Token) && !backupHit {
		errors.AbortCoded(c, 400, "TFA0013", "Invalid verification code", h.Config.IsDev)
		return
	}
	h.Svc.CompleteReauthBudget(c.Request.Context(), user.ID)
	if err := h.Svc.Repos.Users.DisableTwoFactor(c.Request.Context(), user.ID); err != nil {
		errors.Abort500C(c, "TFA0014", "服务器错误", err, h.Config.IsDev)
		return
	}
	h.Svc.Audit(c.Request.Context(), u, "2FA_DISABLED", "auth", "User disabled 2FA", h.clientIP(c))
	c.JSON(200, gin.H{"message": "2FA disabled successfully"})
}

// Verify2FA POST /api/2fa/verify（protect）：校验 TOTP/备份码。
// @Summary 校验 2FA 码
// @Tags 2FA
// @Security bearerAuth
// @Accept json
// @Param body body object true "TOTP 或备份码"
// @Success 200 {object} map[string]bool "verified"
// @Router /2fa/verify [post]
func (h *Auth) Verify2FA(c *gin.Context) {
	var req struct {
		Token string `json:"token"`
	}
	_ = c.ShouldBindJSON(&req)
	user, _ := middleware.GetUser(c)
	// 账户级预算（X-8c4539699f/X-366fdd0a55）：同 Disable2FA，比较前占用。
	if err := h.Svc.ReserveReauthBudget(c.Request.Context(), user.ID); err != nil {
		errors.AbortWithAppError(c, err, h.Config.IsDev)
		return
	}
	u, err := h.Svc.Repos.Users.FindByIDWithAllSecrets(c.Request.Context(), user.ID)
	if err != nil || !u.TwoFactorEnabled {
		errors.AbortCoded(c, 400, "TFA0015", "2FA not enabled for this account", h.Config.IsDev)
		return
	}
	keyHex := h.twoFactorKeyHex()
	secret, err := auth.DecryptField(u.TwoFactorSecret, keyHex)
	if err != nil {
		errors.Abort500C(c, "TFA0020", "服务器错误", err, h.Config.IsDev)
		return
	}
	remaining, backupHit := auth.ConsumeBackupCode(u.TwoFactorBackupCodes, req.Token, keyHex)
	if !auth.VerifyTOTP(secret, req.Token) && !backupHit {
		errors.AbortCoded(c, 400, "TFA0016", "Invalid verification code", h.Config.IsDev)
		return
	}
	h.Svc.CompleteReauthBudget(c.Request.Context(), user.ID)
	// 备份码命中 → 消费该码（remaining 已是哈希格式，直接落库）。
	if backupHit {
		_ = h.Svc.Repos.Users.SetTwoFactorSetup(c.Request.Context(), user.ID,
			u.TwoFactorSecret, remaining, true)
	}
	c.JSON(200, gin.H{"verified": true})
}
