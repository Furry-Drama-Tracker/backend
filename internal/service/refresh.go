package service

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// ConcurrentRefreshGrace 是 refresh 轮换的并发宽限期：旧 token 在轮换后这么多
// 时间内再次提交，判定为并发刷新（多标签页/弱网重发）而非重用攻击 → 409（不吊销）。
//
// 取值 2 分钟：30s 的旧值会把"移动端后台挂起后迟到的请求"误判为 token 重用，
// 进而吊销该用户全部会话（表现为用户莫名掉登录）。上限受 access TTL（15min）约束，
// 宽限期远小于 TTL，不影响"真实重用必须吊销"的语义。
const ConcurrentRefreshGrace = 2 * time.Minute

// RefreshResult 是 refresh 校验通过后的结果。
type RefreshResult struct {
	User    *model.User
	Session *model.UserSession
	// StartedAt 记录本次校验起点（原子取用旧会话之前）。RotateRefresh 插入
	// 新会话后复核 passwordChangedAt，堵住"吊销扫不到尚未插入的新会话"的竞态。
	StartedAt time.Time
}

// VerifyRefreshToken 校验 refresh token 并原子"取用并作废"（轮换语义为固定契约，勿改）。
// 返回 *errors.AppError（带 messageKey），handler 依状态码渲染。
func (s *AuthService) VerifyRefreshToken(ctx context.Context, refreshToken string) (*RefreshResult, error) {
	startedAt := time.Now()
	if refreshToken == "" {
		return nil, errors.NewKeyC("AUT0075", 401, "No refresh token", "auth.noRefreshToken")
	}
	claims, err := s.Signer.Verify(refreshToken)
	if err != nil {
		if err == auth.ErrTokenExpired {
			return nil, errors.NewKeyC("AUT0076", 401, "Refresh token expired", "auth.refreshTokenExpired")
		}
		return nil, errors.NewKeyC("AUT0077", 401, "Invalid refresh token", "auth.invalidToken")
	}
	if claims.Purpose != "refresh" {
		return nil, errors.NewKeyC("AUT0078", 401, "Invalid token type", "auth.invalidToken")
	}

	hash := auth.HashToken(refreshToken)
	// 原子取用并作废：并发刷新时只有一个请求抢到 active session。
	session, err := s.Repos.Sessions.FindAndDeactivateRefresh(ctx, hash)
	if err != nil {
		if repository.IsNotFound(err) {
			return s.handleRefreshMiss(ctx, hash, claims.ID)
		}
		return nil, errors.NewKeyC("AUT0079", 500, "服务器错误", "")
	}

	user, err := s.Repos.Users.FindByID(ctx, session.UserID)
	if err != nil {
		return nil, errors.NewKeyC("AUT0080", 401, "User not found", "auth.userNotFound")
	}
	return &RefreshResult{User: user, Session: session, StartedAt: startedAt}, nil
}

// handleRefreshMiss 处理未抢到 session：并发宽限内 → 409，否则吊销全部 → 401 reuse。
func (s *AuthService) handleRefreshMiss(ctx context.Context, hash, claimsID string) (*RefreshResult, error) {
	existing, err := s.Repos.Sessions.FindByRefreshTokenHash(ctx, hash)
	if err == nil && existing.LogoutAt != nil {
		if time.Since(*existing.LogoutAt) < ConcurrentRefreshGrace {
			// 同一 refresh token 刚被另一请求轮换（并发刷新，非重用攻击）。
			uid := existing.UserID
			s.Rec.Record(model.AuthEvent{
				Event:  model.AuthEventRefreshGrace,
				UserID: &uid,
				Reason: model.RevokeRotated,
				Detail: "old token reused within grace window",
			})
			return nil, errors.NewKeyC("AUT0081", 409, "Concurrent refresh", "auth.concurrentRefresh")
		}
	}
	// 真实重用：吊销该用户全部 active session。
	userIDHex := claimsID
	if existing != nil {
		userIDHex = existing.UserID.Hex()
	}
	if userIDHex != "" {
		if oid, err := primitive.ObjectIDFromHex(userIDHex); err == nil {
			_ = s.Repos.Sessions.DeactivateAllByUser(ctx, oid, model.RevokeRefreshReuse)
			s.Rec.Record(model.AuthEvent{
				Event:  model.AuthEventRefreshReuse,
				UserID: &oid,
				Reason: model.RevokeRefreshReuse,
				Detail: "all sessions revoked",
			})
		}
	}
	return nil, errors.NewKeyC("AUT0082", 401, "Refresh token reuse detected", "auth.refreshTokenReuse")
}

// RotateRefresh 轮换双 token：旧 session 已作废（VerifyRefreshToken 已做），
// 新建 session（继承 deviceInfo/ip/loginAt），设新 cookie（流程为固定契约）。
// startedAt 是本次轮换校验的起点，用于插入后复核 passwordChangedAt。
func (s *AuthService) RotateRefresh(c *gin.Context, user *model.User, old *model.UserSession, startedAt time.Time) error {
	accessToken, err := s.Signer.Sign(user.ID.Hex(), "access", s.Config.JWT.AccessTTL, map[string]string{"jti": auth.RandomHex(24)})
	if err != nil {
		return err
	}
	refreshToken, err := s.Signer.Sign(user.ID.Hex(), "refresh", s.Config.JWT.RefreshTTL, map[string]string{"jti": auth.RandomHex(24)})
	if err != nil {
		return err
	}
	now := time.Now()
	newSession := &model.UserSession{
		UserID:           user.ID,
		TokenHash:        auth.HashToken(accessToken),
		RefreshTokenHash: auth.HashToken(refreshToken),
		// 设备令牌哈希随旧会话延续：轮换不换设备，浏览器仍持同一 fdt-device
		// cookie，下次登录据此继续判定为已知设备。
		DeviceTokenHash: old.DeviceTokenHash,
		DeviceInfo:      old.DeviceInfo,
		IP:              old.IP,
		IsActive:        true,
		LoginAt:         old.LoginAt,
		LastActiveAt:    now,
	}
	if err := s.Repos.Sessions.Create(c.Request.Context(), newSession); err != nil {
		return err
	}
	// 轮换防栅：原子取用（VerifyRefreshToken）与插入新会话之间存在窗口，
	// 全量吊销（改密/重置/改邮/管理员下线/重用检测）可能已提交却扫不到
	// 尚未插入的新会话。插入后复核两个信号：passwordChangedAt（改密/重置/
	// 改邮，X-693826fc67）与 revocationEpoch（每次 DeactivateAllByUser 推进的
	// 吊销纪元，覆盖管理员强制下线等非改密类，X-a3b1f5f82e）——任一在本次
	// 轮换开始后被更新，立即作废刚插入的会话，不让它逃脱吊销。
	if fresh, ferr := s.Repos.Users.FindByID(c.Request.Context(), user.ID); ferr == nil {
		epoch := fresh.RevocationEpoch != nil && fresh.RevocationEpoch.After(startedAt)
		pwChanged := fresh.PasswordChangedAt != nil && fresh.PasswordChangedAt.After(startedAt)
		if epoch || pwChanged {
			reason := model.RevokeSecurityFence
			if pwChanged {
				reason = model.RevokePasswordChanged
			}
			_ = s.Repos.Sessions.DeactivateByTokenHash(c.Request.Context(), auth.HashToken(accessToken), reason)
			return errors.NewKeyC("AUT0110", 401, "Refresh token expired", "auth.refreshTokenExpired")
		}
	}
	auth.SetAuthCookies(c, accessToken, refreshToken, !s.Config.IsDev)
	return nil
}

// DeactivateForLogout 登出吊销：双路置废（refresh hash + access/token hash）并清 cookie
// （双路吊销为固定契约，勿删任一路径）。
func (s *AuthService) DeactivateForLogout(c *gin.Context, refreshToken, accessToken string) {
	if refreshToken != "" {
		hash := auth.HashToken(refreshToken)
		if sess, err := s.Repos.Sessions.FindByRefreshTokenHash(c.Request.Context(), hash); err == nil {
			if !sess.IsActive {
				// 登出携带已消费（已轮换/已吊销）的 refresh token = 令牌重用信号：
				// 该令牌已被他人先行轮换。按 handleRefreshMiss 的同款语义吊销该用户
				// 全部 active 会话，防止先行轮换的窃贼会话在受害者登出后继续存活。
				_ = s.Repos.Sessions.DeactivateAllByUser(c.Request.Context(), sess.UserID, model.RevokeRefreshReuse)
				s.Rec.Record(model.AuthEvent{
					Event:  model.AuthEventRefreshReuse,
					UserID: &sess.UserID,
					Reason: model.RevokeRefreshReuse,
					Detail: "spent refresh token presented at logout; all sessions revoked",
				})
			} else {
				_ = s.Repos.Sessions.DeactivateByID(c.Request.Context(), sess.ID, model.RevokeLogout)
			}
		}
	}
	if accessToken != "" {
		hash := auth.HashToken(accessToken)
		_ = s.Repos.Sessions.DeactivateByTokenHash(c.Request.Context(), hash, model.RevokeLogout)
	}
	auth.ClearAuthCookies(c, !s.Config.IsDev)
}
