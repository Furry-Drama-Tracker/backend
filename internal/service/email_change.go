package service

import (
	"context"
	stdhtml "html"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/code"
	"github.com/Furry-Drama-Tracker/backend/internal/email"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
)

// ChangeEmail PUT /api/auth/change-email（superAdminProtect，超管强制改邮箱）。
// 流程为固定契约，勿重排。
func (s *AuthService) ChangeEmail(c *gin.Context, userID interface{}, newEmail, password string) error {
	ctx := c.Request.Context()
	newEmail = strings.ToLower(strings.TrimSpace(newEmail))
	if !EmailRegex.MatchString(newEmail) {
		return errors.NewC("AUT0006", 400, "邮箱格式不正确")
	}
	// 预算占用（F-81cab092be）：比较前占用登录失败预算，与登录路径同源。
	if err := s.ReserveReauthBudget(ctx, userID); err != nil {
		return err
	}
	user, err := s.Repos.Users.FindByIDWithAuth(ctx, userID)
	if err != nil {
		return errors.NewC("AUT0007", 404, "用户不存在")
	}
	if !auth.Compare(user.Password, password) {
		return errors.NewC("AUT0008", 400, "密码不正确")
	}
	s.CompleteReauthBudget(ctx, userID)
	if exists, err := s.Repos.Users.ExistsByEmail(ctx, newEmail); err == nil && exists {
		return errors.NewC("AUT0009", 400, "该邮箱已被其他账号使用")
	}
	// 置新邮箱为未验证（定点 $set，勿整文档替换）：user 来自 FindByIDWithAuth，
	// 投影不含 2FA 密文，Save 会把 twoFactorSecret/twoFactorBackupCodes 清成零值，
	// twoFactorEnabled 仍为 true → 登录卡死在永远无法通过的 2FA 挑战上（超管锁死）。
	if err := s.Repos.Users.SetEmailPendingVerification(ctx, user.ID, newEmail); err != nil {
		return errors.NewC("AUT0010", 500, "服务器错误")
	}
	user.Email = newEmail
	user.IsEmailVerified = false
	s.EmailVerifyCodes.DeleteForUser(user.ID.Hex()) // 新码签发前作废旧码(X-7473bcea68)
	verifyCode := s.EmailVerifyCodes.Mint(code.Entry{
		UserID:    user.ID.Hex(),
		Email:     user.Email,
		ExpiresAt: time.Now().Add(CodeTTL),
		Attempts:  0,
	})
	if s.Mail != nil {
		go s.Mail.SendVerificationCodeEmail(context.Background(), user.Email, verifyCode, "changeEmail")
	}
	s.Audit(ctx, user, "CHANGE_EMAIL", "auth", "User change email", s.ClientIP(c))
	_ = s.Repos.Sessions.DeactivateAllByUser(ctx, user.ID, model.RevokeEmailChanged)
	auth.ClearAuthCookies(c, !s.Config.IsDev)
	return nil
}

// EmailNotificationPrefsKeys 是偏好白名单（固定集合，勿增删）。
var EmailNotificationPrefsKeys = []string{
	"episodeUpdate", "newDeviceLogin", "feedbackReply", "friendLinkStatus",
	"friendLinkApply", "announcement", "reviewResult",
}

// UpdateEmailNotificationPrefs PUT /api/auth/email-notification-prefs。
// 返回更新后的完整偏好。
func (s *AuthService) UpdateEmailNotificationPrefs(ctx context.Context, userID interface{}, prefs map[string]bool) (model.EmailNotificationPrefs, error) {
	if len(prefs) == 0 {
		return model.EmailNotificationPrefs{}, errors.NewC("AUT0011", 400, "没有可更新的偏好设置")
	}
	update := map[string]bool{}
	for _, k := range EmailNotificationPrefsKeys {
		if v, ok := prefs[k]; ok {
			update[k] = v
		}
	}
	if len(update) == 0 {
		return model.EmailNotificationPrefs{}, errors.NewC("AUT0012", 400, "没有可更新的偏好设置")
	}
	if err := s.Repos.Users.UpdateEmailNotificationPrefs(ctx, userID, update); err != nil {
		return model.EmailNotificationPrefs{}, errors.NewC("AUT0013", 500, "服务器错误")
	}
	user, err := s.Repos.Users.FindByID(ctx, userID)
	if err != nil {
		return model.EmailNotificationPrefs{}, errors.NewC("AUT0014", 500, "服务器错误")
	}
	return user.EmailNotificationPrefs, nil
}

// VerifyEmail POST /api/auth/verify-email（流程为固定契约）。
func (s *AuthService) VerifyEmail(ctx context.Context, verifyCode, emailOpt string) error {
	if verifyCode == "" {
		return errors.NewC("AUT0015", 400, "请输入验证码")
	}
	entry, ok := s.EmailVerifyCodes.Get(verifyCode)
	if !ok || time.Now().After(entry.ExpiresAt) {
		return errors.NewC("AUT0016", 400, "验证码无效或已过期，请重新获取")
	}
	entry.Attempts++
	if entry.Attempts > 5 {
		s.EmailVerifyCodes.Delete(verifyCode)
		return errors.NewC("AUT0017", 400, "尝试次数过多，验证码已作废，请重新获取")
	}
	s.EmailVerifyCodes.Set(verifyCode, entry)

	if emailOpt != "" && !strings.EqualFold(emailOpt, entry.Email) {
		return errors.NewC("AUT0018", 400, "验证码与邮箱不匹配")
	}
	user, err := s.Repos.Users.FindByID(ctx, entry.UserID)
	if err != nil {
		return errors.NewC("AUT0019", 404, "用户不存在")
	}
	if user.IsEmailVerified {
		return nil
	}
	if !strings.EqualFold(user.Email, entry.Email) {
		return errors.NewC("AUT0020", 400, "验证码已失效，请重新获取")
	}
	if err := s.Repos.Users.UpdateVerified(ctx, user.ID); err != nil {
		return errors.NewC("AUT0021", 500, "服务器错误")
	}
	s.EmailVerifyCodes.Delete(verifyCode)
	return nil
}

// ResendVerification POST /api/auth/resend-verification（protect）。
// 返回 (message, error)；邮件服务未配置时 message="邮件服务未配置，请联系管理员"。
func (s *AuthService) ResendVerification(ctx context.Context, user *model.User) (string, error) {
	if user.IsEmailVerified {
		return "邮箱已验证", nil
	}
	s.EmailVerifyCodes.DeleteForUser(user.ID.Hex()) // 新码签发前作废旧码(X-7473bcea68)
	verifyCode := s.EmailVerifyCodes.Mint(code.Entry{
		UserID:    user.ID.Hex(),
		Email:     user.Email,
		ExpiresAt: time.Now().Add(CodeTTL),
		Attempts:  0,
	})
	if s.Mail == nil || !s.Mail.SendVerificationCodeEmail(ctx, user.Email, verifyCode, "register") {
		return "邮件服务未配置，请联系管理员", nil
	}
	return "验证码已发送至您的邮箱", nil
}

// ResendVerificationByEmail POST /api/auth/resend-verification-by-email。
// 统一文案（不泄露账号是否存在），固定契约勿改。
func (s *AuthService) ResendVerificationByEmail(ctx context.Context, emailAddr, altcha, devToken string) (string, error) {
	unified := "如果该邮箱已注册且未验证，验证码已发送"
	if emailAddr == "" {
		return "", errors.NewC("AUT0022", 400, "请提供邮箱地址")
	}
	if !s.VerifyAltcha(altcha, devToken) {
		return "", errors.NewC("AUT0023", 400, "验证码错误或已过期")
	}
	if !EmailRegex.MatchString(emailAddr) {
		return "", errors.NewC("AUT0024", 400, "邮箱格式不正确")
	}
	user, err := s.Repos.Users.FindByEmail(ctx, strings.ToLower(strings.TrimSpace(emailAddr)))
	if err != nil || user.IsEmailVerified {
		return unified, nil
	}
	s.EmailVerifyCodes.DeleteForUser(user.ID.Hex()) // 新码签发前作废旧码(X-7473bcea68)
	verifyCode := s.EmailVerifyCodes.Mint(code.Entry{
		UserID:    user.ID.Hex(),
		Email:     user.Email,
		ExpiresAt: time.Now().Add(CodeTTL),
		Attempts:  0,
	})
	if s.Mail != nil {
		go s.Mail.SendVerificationCodeEmail(context.Background(), user.Email, verifyCode, "login")
	}
	return unified, nil
}

// RequestEmailChange POST /api/auth/request-email-change（protect）。
	// 锁定感知 + 发确认邮件（链接 1h 有效），流程为固定契约。
func (s *AuthService) RequestEmailChange(c *gin.Context, userID interface{}, password, newEmail, altcha string) error {
	ctx := c.Request.Context()
	if password == "" || newEmail == "" {
		return errors.NewC("AUT0025", 400, "请填写密码和新邮箱")
	}
	if !s.VerifyAltcha(altcha, c.GetHeader("x-dev-token")) {
		return errors.NewC("AUT0026", 400, "验证码错误或已过期")
	}
	newEmail = strings.ToLower(strings.TrimSpace(newEmail))
	if !EmailRegex.MatchString(newEmail) {
		return errors.NewC("AUT0027", 400, "邮箱格式不正确")
	}
	// 预算占用（F-81cab092be）：锁定门禁 + 比较前占用登录失败预算，与登录路径
	// 同源（原实现的 IsLocked + Inc 组合从不在比较前强制，语义见 service/reauth.go）。
	if err := s.ReserveReauthBudget(ctx, userID); err != nil {
		return err
	}
	user, err := s.Repos.Users.FindByIDWithAuth(ctx, userID)
	if err != nil {
		return errors.NewC("AUT0028", 404, "用户不存在")
	}
	if !auth.Compare(user.Password, password) {
		return errors.NewC("AUT0030", 400, "密码不正确")
	}
	s.CompleteReauthBudget(ctx, userID)
	// 2FA 账户改绑邮箱要求第二因素复核（X-a677b815ac）：会话+密码攻击者
	// 原本可把 2FA 账户的邮箱改到自己的地址，等价于抢走全部恢复通道。
	// 令牌经 x-2fa-token 头传入（TOTP 或备份码）。
	if user.TwoFactorEnabled {
		if err := s.verifyTwoFactorStepUp(ctx, userID, c.GetHeader("x-2fa-token")); err != nil {
			return err
		}
	}
	if strings.EqualFold(user.Email, newEmail) {
		return errors.NewC("AUT0031", 400, "新邮箱与当前邮箱相同")
	}
	if exists, err := s.Repos.Users.ExistsByEmail(ctx, newEmail); err == nil && exists {
		return errors.NewC("AUT0032", 400, "该邮箱已被其他账号使用")
	}
	if s.Mail == nil {
		return errors.New(503, "邮件服务暂不可用，请稍后再试")
	}
	token, err := s.Signer.Sign(user.ID.Hex(), "email-change", time.Hour, map[string]string{
		"newEmail": newEmail,
		"type":     "email-change",
	})
	if err != nil {
		return errors.NewC("AUT0033", 500, "服务器错误")
	}
	siteURL := s.Config.Server.FrontendURL
	if siteURL == "" {
		siteURL = s.Config.Server.SiteURL
	}
	if siteURL == "" {
		siteURL = "http://localhost:3000"
	}
	confirmURL := siteURL + "/verify-email-change?token=" + token
	html := `<h2 style="margin:0 0 16px;color:#1e293b;font-size:22px;font-weight:700;">确认修改邮箱</h2>` +
		`<p style="margin:0 0 16px;color:#475569;font-size:14px;">您正在将账号绑定邮箱修改为：<strong>` + stdhtml.EscapeString(newEmail) + `</strong></p>` +
		`<p style="margin:20px 0;">` + email.EmailButton("确认修改邮箱", confirmURL, "primary") + `</p>` +
		email.EmailInfoBox("此链接 1 小时内有效。如非本人操作，请忽略此邮件。", "info")
	if !s.Mail.SendNotificationEmail(ctx, newEmail, "确认修改邮箱 - 兽剧聚合平台", html, "确认修改邮箱") {
		return errors.New(503, "邮件服务暂不可用，请稍后再试")
	}
	return nil
}

// VerifyEmailChange POST /api/auth/verify-email-change（流程为固定契约）。
func (s *AuthService) VerifyEmailChange(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", errors.NewC("AUT0034", 400, "缺少验证令牌")
	}
	claims, err := s.Signer.Verify(token)
	if err != nil || (claims.Type != "email-change" && claims.Purpose != "email-change") {
		return "", errors.NewC("AUT0035", 400, "无效的验证令牌")
	}
	tokenHash := auth.HashToken(token)
	if used, err := s.Repos.UsedTokens.IsUsed(ctx, tokenHash); err == nil && used {
		return "", errors.NewC("AUT0036", 400, "该验证链接已使用，请重新申请")
	}
	user, err := s.Repos.Users.FindByID(ctx, claims.ID)
	if err != nil {
		return "", errors.NewC("AUT0037", 404, "用户不存在")
	}
	// 密码修改后，旧的换绑邮箱链接立即失效。
	if user.PasswordChangedAt != nil && claims.IssuedAt != nil && claims.IssuedAt.Time.Before(*user.PasswordChangedAt) {
		return "", errors.NewC("AUT0038", 400, "该验证链接已失效，请重新申请")
	}
	newEmail := strings.ToLower(claims.NewEmail)
	if exists, err := s.Repos.Users.ExistsByEmail(ctx, newEmail); err == nil && exists {
		return "", errors.NewC("AUT0039", 400, "该邮箱已被其他账号使用")
	}
	_ = s.Repos.UsedTokens.MarkUsed(ctx, tokenHash, "email-change", time.Hour)
	// passwordChangedAt 同步推进（X-693826fc67）：失效一切 userID 绑定的
	// 旧重置链接与邮箱敏感令牌（见 repository.SetEmailVerifiedAndEmail）。
	if err := s.Repos.Users.SetEmailVerifiedAndEmail(ctx, user.ID, newEmail, time.Now()); err != nil {
		return "", errors.NewC("AUT0040", 500, "服务器错误")
	}
	_ = s.Repos.Sessions.DeactivateAllByUser(ctx, user.ID, model.RevokeEmailChanged)
	return newEmail, nil
}
