package service

import (
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
)

// ChangePassword PUT /api/auth/change-password（protect）。
// 流程固定：校验新密码 → 匹配当前 → 更新 → 吊销全部会话 → 清 cookie，勿重排。
func (s *AuthService) ChangePassword(c *gin.Context, userID interface{}, currentPassword, newPassword string) error {
	if msg := ValidatePassword(newPassword); msg != "" {
		return errors.NewC("AUT0060", 400, msg)
	}
	// 预算占用（F-81cab092be）：比较前占用登录失败预算，与登录路径同源。
	if err := s.ReserveReauthBudget(c.Request.Context(), userID); err != nil {
		return err
	}
	user, err := s.Repos.Users.FindByIDWithAuth(c.Request.Context(), userID)
	if err != nil {
		return errors.NewC("AUT0061", 404, "用户不存在")
	}
	if !auth.Compare(user.Password, currentPassword) {
		return errors.NewC("AUT0062", 400, "当前密码不正确")
	}
	s.CompleteReauthBudget(c.Request.Context(), userID)
	hash, err := auth.Hash(newPassword)
	if err != nil {
		return errors.NewC("AUT0063", 500, "服务器错误")
	}
	if err := s.Repos.Users.UpdatePassword(c.Request.Context(), userID, hash, time.Now()); err != nil {
		return errors.NewC("AUT0064", 500, "服务器错误")
	}
	// 改密即驱逐 WebAuthn 凭据（X-b8dfed85ed）：改密语义是"旧凭据全部作废"，
	// 会话已全量吊销，passkey 若不删，凭据持有人仍可用其登录绕过驱逐。
	_ = s.Repos.Passkeys.DeleteByUser(c.Request.Context(), userID)
	_ = s.Repos.Sessions.DeactivateAllByUser(c.Request.Context(), userID, model.RevokePasswordChanged)
	s.Audit(c.Request.Context(), user, "CHANGE_PASSWORD", "auth", "User change password", s.ClientIP(c))
	auth.ClearAuthCookies(c, !s.Config.IsDev)
	return nil
}

// ForgotPassword POST /api/auth/forgot-password。
// altcha 后统一文案（不泄露账号是否存在），固定契约勿改。
func (s *AuthService) ForgotPassword(ctx context.Context, emailAddr, altcha, devToken string) (string, error) {
	unified := "如果该邮箱已注册，重置链接已发送至邮箱"
	if !s.VerifyAltcha(altcha, devToken) {
		return "", errors.NewC("AUT0065", 400, "验证码错误或已过期")
	}
	user, err := s.Repos.Users.FindByEmail(ctx, strings.ToLower(strings.TrimSpace(emailAddr)))
	if err != nil {
		// 用户不存在：仍返回统一文案（不泄露）。
		return unified, nil
	}
	token, err := s.Signer.Sign(user.ID.Hex(), "reset-password", time.Hour, nil)
	if err != nil {
		return unified, nil
	}
	if s.Mail != nil {
		go s.Mail.SendPasswordResetEmail(context.Background(), user.Email, token)
	}
	return unified, nil
}

// ResetPassword POST /api/auth/reset-password。
// 一次性令牌 + 更新密码 + 吊销会话，流程为固定契约。
func (s *AuthService) ResetPassword(ctx context.Context, token, newPassword string) error {
	if msg := ValidatePassword(newPassword); msg != "" {
		return errors.NewC("AUT0066", 400, msg)
	}
	claims, err := s.Signer.Verify(token)
	if err != nil {
		if err == auth.ErrTokenExpired {
			return errors.NewC("AUT0067", 400, "重置链接已过期，请重新获取")
		}
		return errors.NewC("AUT0068", 400, "无效的重置令牌")
	}
	if claims.Purpose != "reset-password" {
		return errors.NewC("AUT0069", 400, "无效的重置令牌")
	}
	tokenHash := auth.HashToken(token)
	if used, err := s.Repos.UsedTokens.IsUsed(ctx, tokenHash); err == nil && used {
		return errors.NewC("AUT0070", 400, "该重置链接已使用，请重新获取")
	}
	user, err := s.Repos.Users.FindByIDWithAuth(ctx, claims.ID)
	if err != nil {
		return errors.NewC("AUT0071", 404, "用户不存在")
	}
	// 密码修改后，旧的重置令牌立即失效。
	if user.PasswordChangedAt != nil && claims.IssuedAt != nil && claims.IssuedAt.Time.Before(*user.PasswordChangedAt) {
		return errors.NewC("AUT0072", 400, "该重置链接已失效，请重新获取")
	}
	hash, err := auth.Hash(newPassword)
	if err != nil {
		return errors.NewC("AUT0073", 500, "服务器错误")
	}
	_ = s.Repos.UsedTokens.MarkUsed(ctx, tokenHash, "reset-password", time.Hour)
	if err := s.Repos.Users.UpdatePassword(ctx, user.ID, hash, time.Now()); err != nil {
		return errors.NewC("AUT0074", 500, "服务器错误")
	}
	// 重置密码即驱逐 WebAuthn 凭据（X-b8dfed85ed）：同 ChangePassword——
	// 改密语义是"旧凭据全部作废"，被植入的 passkey 不得存续。
	_ = s.Repos.Passkeys.DeleteByUser(ctx, user.ID)
	_ = s.Repos.Sessions.DeactivateAllByUser(ctx, user.ID, model.RevokePasswordReset)
	s.Audit(ctx, user, "PASSWORD_RESET", "auth", "User password reset", "")
	return nil
}

// DeactivateAllSessions 吊销用户全部会话（change-email 等场景复用）。
func (s *AuthService) DeactivateAllSessions(ctx context.Context, userID interface{}, reason string) error {
	return s.Repos.Sessions.DeactivateAllByUser(ctx, userID, reason)
}
