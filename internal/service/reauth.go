package service

import (
	"context"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// 密码再认证预算（审计 F-81cab092be / X-69c1b93830 / F-8f01f4a3e8 / X-8c4539699f）：
// 全部需要 auth.Compare 的敏感操作（改名/改密/注销/改邮/2FA 开关/passkey 管理 /
// admin verify-password）在比较之前必须原子占用与登录路径同源的失败预算——
// 否则一个被窃会话就拿到无预算的密码猜测神谕（区分性 200/400 响应）。
//
// 语义与 login.go 完全一致：
//   - ReserveReauthBudget：IsLocked → 423；TryIncLoginAttempts 占不到名额 → 423。
//     名额在比较前占用，并发请求的可用猜测预算恒为 LoginMaxAttempts。
//   - 比较失败：名额保留（计入失败次数，达到阈值自动锁定登录）。
//   - CompleteReauthBudget：比较通过后调用，清零失败计数。

// ReauthLockedError 是再认证路径的锁定/配额耗尽统一响应（423，如实告知——
// 调用方已持有效会话，不存在登录路径的防枚举掩码诉求）。
func ReauthLockedError() error {
	return errors.NewC("AUT0111", 423, "尝试过于频繁，账号已被锁定，请30分钟后再试")
}

// ReserveReauthBudget 在密码比较之前占用登录失败预算。
func (s *AuthService) ReserveReauthBudget(ctx context.Context, userID any) error {
	u, err := s.Repos.Users.FindByID(ctx, userID)
	if err != nil {
		return errors.NewC("AUT0112", 500, "服务器错误")
	}
	if repository.IsLocked(u) {
		return ReauthLockedError()
	}
	if !s.Repos.Users.TryIncLoginAttempts(ctx, userID) {
		return ReauthLockedError()
	}
	return nil
}

// CompleteReauthBudget 在再认证密码比较通过后清零失败计数。
func (s *AuthService) CompleteReauthBudget(ctx context.Context, userID any) {
	_ = s.Repos.Users.ResetLoginAttempts(ctx, userID)
}

// verifyTwoFactorStepUp 2FA 账户敏感操作的第二因素复核（X-a677b815ac）：
// 语义对齐 Disable2FA/Login2FA——TOTP 或备份码任一命中即通过，备份码命中即消费。
func (s *AuthService) verifyTwoFactorStepUp(ctx context.Context, userID any, token string) error {
	if token == "" {
		return errors.NewC("AUT0113", 401, "该账户已开启两步验证，请提供当前验证码")
	}
	u, err := s.Repos.Users.FindByIDWithAllSecrets(ctx, userID)
	if err != nil {
		return errors.NewC("AUT0114", 500, "服务器错误")
	}
	keyHex := auth.FieldKey(s.Config.JWT.EncryptionKey, s.Config.JWT.Secret)
	secret, derr := auth.DecryptField(u.TwoFactorSecret, keyHex)
	if derr != nil {
		// 密钥不符/密文损坏如实 500（ADR-024 fail-closed）。
		return errors.NewC("AUT0117", 500, "服务器错误")
	}
	remaining, backupHit := auth.ConsumeBackupCode(u.TwoFactorBackupCodes, token, keyHex)
	totpOK := false
	if secret != "" {
		totpOK = auth.VerifyTOTP(secret, token)
	}
	if !totpOK && !backupHit {
		return errors.NewC("AUT0116", 401, "验证码无效")
	}
	if backupHit {
		_ = s.Repos.Users.SetTwoFactorSetup(ctx, userID, u.TwoFactorSecret, remaining, true)
	}
	return nil
}
