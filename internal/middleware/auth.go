package middleware

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/authlog"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// ContextUserKey 是 gin.Context 中登录用户的键。
const ContextUserKey = "auth.user"

// ContextAuthTokenKey 是 gin.Context 中原始 access token 的键。
const ContextAuthTokenKey = "auth.token"

// 并发刷新宽限期（ConcurrentRefreshGrace）定义在 service 包：
// service.ConcurrentRefreshGrace = 2 分钟。本包不再重复定义数值，
// 避免两处常量漂移（历史上曾出现 middleware/service 各有一份 30s 的重复定义）。

// Role 常量（与既有 User 模型 enum 一致，勿改）。
const (
	RoleUser       = "user"
	RoleCreator    = "creator"
	RoleAdmin      = "admin"
	RoleSuperAdmin = "superadmin"
)

// Auth 是认证中间件容器，持有仓储与签名器。
type Auth struct {
	Repos  *repository.Repos
	Signer *auth.Signer
	// Rec 是可选的认证事件记录器（nil 时静默，便于测试与最小装配）。
	Rec *authlog.Recorder
}

// NewAuth 构造认证容器。
func NewAuth(repos *repository.Repos, signer *auth.Signer) *Auth {
	return &Auth{Repos: repos, Signer: signer}
}

// Protect 构造鉴权中间件：校验 JWT + 用户 + 角色（响应契约为固定值，勿改）。
//   - 无 token → 401 {"message":"Not authorized, no token","messageKey":"auth.noToken"}
//   - 过期 → 419 {"message":"Access token expired","messageKey":"auth.accessTokenExpired"}
//   - 其它非法 / purpose 非 access → 401 {"message":"...","messageKey":"auth.invalidToken"}
//   - 用户不存在 → 401 {"message":"Not authorized, user not found","messageKey":"auth.userNotFound"}
//   - 角色不符 → 403 {"message":"Not authorized","messageKey":"auth.forbidden"}
func (a *Auth) Protect(allowedRoles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := auth.GetAccessToken(c)
		if token == "" {
			c.AbortWithStatusJSON(401, codedBody(c, 401, "AUT0100", gin.H{"message": "Not authorized, no token", "messageKey": "auth.noToken"}))
			return
		}
		claims, err := a.Signer.Verify(token)
		if err != nil {
			if err == auth.ErrTokenExpired {
				c.AbortWithStatusJSON(419, codedBody(c, 419, "AUT0101", gin.H{"message": "Access token expired", "messageKey": "auth.accessTokenExpired"}))
				return
			}
			c.AbortWithStatusJSON(401, codedBody(c, 401, "AUT0102", gin.H{"message": "Not authorized, token failed", "messageKey": "auth.invalidToken"}))
			return
		}
		// refresh/verify/2fa 等其它 purpose 不可用于访问（兼容历史无 purpose 令牌）。
		if claims.Purpose != "" && claims.Purpose != "access" {
			c.AbortWithStatusJSON(401, codedBody(c, 401, "AUT0103", gin.H{"message": "Invalid token type", "messageKey": "auth.invalidToken"}))
			return
		}
		user, err := a.Repos.Users.FindByID(c.Request.Context(), claims.ID)
		if err != nil {
			c.AbortWithStatusJSON(401, codedBody(c, 401, "AUT0104", gin.H{"message": "Not authorized, user not found", "messageKey": "auth.userNotFound"}))
			return
		}
		// 新签发的 access token 带 jti，且对应 session 记录 access token 哈希。
		// 登出、改密、管理员下线后 session 立即失效，access token 也随之失效。
		// 历史无 jti 的旧令牌最多再存活 15 分钟（AccessTTL），用于平滑过渡。
		if claims.JTI != "" {
			sess, serr := a.Repos.Sessions.FindByTokenHash(c.Request.Context(), auth.HashToken(token))
			if serr != nil || !sess.IsActive || sess.UserID != user.ID {
				// 记录"为什么这个会话不工作了"——排障的核心证据。
				reason, detail := "", ""
				if serr != nil {
					detail = "session lookup failed"
				} else if !sess.IsActive {
					reason = sess.RevokeReason
					if reason == "" {
						detail = "revoked with unknown reason"
					}
				} else {
					detail = "session user mismatch"
				}
				uid := user.ID
				a.Rec.Record(model.AuthEvent{
					Event:  model.AuthEventSessionRevoked,
					UserID: &uid,
					Email:  user.Email,
					IP:     c.ClientIP(),
					UA:     c.Request.UserAgent(),
					Path:   c.Request.URL.Path,
					Reason: reason,
					Detail: detail,
				})
				c.AbortWithStatusJSON(401, codedBody(c, 401, "AUT0105", gin.H{"message": "Not authorized, token revoked", "messageKey": "auth.invalidToken"}))
				return
			}
		}
		if len(allowedRoles) > 0 && !containsRole(allowedRoles, user.Role) {
			c.AbortWithStatusJSON(403, codedBody(c, 403, "AUT0106", gin.H{"message": "Not authorized", "messageKey": "auth.forbidden"}))
			return
		}
		// 角色化 2FA：管理员/超管必须开启两步验证（policy gate）。
		// 未开启时拦截其非 GET 写操作，把账号锁定在 2FA 设置流程中
		// （放行 /api/2fa/* 开启流程与 logout）。响应带 force2FASetup 供前端呈现阻断页。
		if requiresTwoFactor(user) && !user.TwoFactorEnabled {
			if a.blockedBy2FASetup(c.Request.Method, c.Request.URL.Path) {
				c.AbortWithStatusJSON(403, codedBody(c, 403, "AUT0109", gin.H{
					"message":       "管理员账号必须开启两步验证后才能继续操作",
					"force2FASetup": true,
				}))
				return
			}
		}
		c.Set(ContextUserKey, user)
		c.Set(ContextAuthTokenKey, token)
		// fire-and-forget 更新 lastActiveAt（失败静默，固定行为）。
		go func() {
			_ = a.Repos.Sessions.UpdateLastActiveByRefresh(c.Request.Context(), user.ID, time.Now())
		}()
		c.Next()
	}
}

// RequireEmailChanged 拦截超管未改默认邮箱时的写操作（固定行为，勿改）。
// 放行 GET、change-email、logout、verify 路径；其余 403 {"forceEmailChange":true}。
func (a *Auth) RequireEmailChanged() gin.HandlerFunc {
	return func(c *gin.Context) {
		if u, ok := GetUser(c); ok && u.Role == RoleSuperAdmin && u.Email == "admin@furry09.com" {
			path := c.Request.URL.Path
			method := c.Request.Method
			if method == "GET" || containsFold(path, "change-email") || containsFold(path, "logout") || containsFold(path, "verify") {
				c.Next()
				return
			}
			c.AbortWithStatusJSON(403, codedBody(c, 403, "AUT0107", gin.H{"message": "请先修改管理员邮箱后再进行操作", "forceEmailChange": true}))
			return
		}
		c.Next()
	}
}

// requiresTwoFactor 判断该角色是否强制开启 2FA（admin/superadmin 强制，
// creator 可选，user 禁开——开/关的入口门控在 /api/2fa handler）。
func requiresTwoFactor(u *model.User) bool {
	return u.Role == RoleAdmin || u.Role == RoleSuperAdmin
}

// twoFactorSetupAllowlist 是"尚未完成 2FA 设置"的会话唯一放行的路径（精确匹配）。
// 这类会话被锁在设置流程里：除自证身份、退出、开 2FA 所需的最小集合，其余
// 读写一律拒绝。历史上按 HTTP 方法放行 GET，导致未开 2FA 的超管仍能读取
// 用户列表、导出全库备份（审计 FDT-02）。
var twoFactorSetupAllowlist = []string{
	"/api/auth/me",
	"/api/auth/logout",
	"/api/auth/verify-email",
	"/api/auth/resend-verification",
	"/api/csrf-token",
	"/api/health",
	"/api/ping",
}

// blockedBy2FASetup 判断请求是否应被 force2FASetup 门禁拦截：
// 只放行 twoFactorSetupAllowlist 与 /api/2fa/*（开启流程），其余全部拦截
// （读写一视同仁——敏感读取与写入同等危险）。
func (a *Auth) blockedBy2FASetup(method, path string) bool {
	_ = method // 门禁不再按方法区分；保留参数以兼容调用点。
	p := strings.TrimRight(path, "/")
	if p == "/api/2fa" || strings.HasPrefix(p, "/api/2fa/") {
		return false
	}
	for _, allow := range twoFactorSetupAllowlist {
		if p == allow {
			return false
		}
	}
	return true
}

// GetUser 从 gin.Context 取当前登录用户。
func GetUser(c *gin.Context) (*model.User, bool) {
	v, ok := c.Get(ContextUserKey)
	if !ok {
		return nil, false
	}
	u, ok := v.(*model.User)
	return u, ok
}

func containsRole(roles []string, r string) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

func containsFold(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	lower := func(b byte) byte {
		if b >= 'A' && b <= 'Z' {
			return b + 'a' - 'A'
		}
		return b
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			if lower(s[i+j]) != lower(sub[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
