package handler

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/config"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/middleware"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/service"
)

// Auth 是认证/用户域 handler 容器。
type Auth struct {
	Svc    *service.AuthService
	AuthMW *middleware.Auth
	Config *config.Config
}

// NewAuth 构造 handler 容器。
func NewAuth(svc *service.AuthService, amw *middleware.Auth, cfg *config.Config) *Auth {
	return &Auth{Svc: svc, AuthMW: amw, Config: cfg}
}

// clientIP 提取请求 IP。
func (h *Auth) clientIP(c *gin.Context) string {
	return h.Svc.ClientIP(c)
}

// devToken 读取 x-dev-token 头。
func (h *Auth) devToken(c *gin.Context) string {
	return c.GetHeader("x-dev-token")
}

// ---- captcha ----

// Captcha GET /api/auth/captcha：生成 altcha 挑战。
// @Summary 获取验证码挑战
// @Tags 认证
// @Produce json
// @Success 200 {object} map[string]any "挑战参数与签名"
// @Router /auth/captcha [get]
func (h *Auth) Captcha(c *gin.Context) {
	ch, err := h.Svc.CreateCaptcha()
	if err != nil {
		errors.Abort500C(c, "AUT0001", "服务器错误", err, h.Config.IsDev)
		return
	}
	c.JSON(200, ch)
}

// ---- check-accountId ----

// CheckAccountID GET /api/auth/check-accountId?accountId=：返回账号ID是否可用。
// 响应附带 reason（不可用时的原因文案，前端直接展示）。
// @Summary 检查账号ID是否可用
// @Tags 认证
// @Param accountId query string true "账号ID"
// @Success 200 {object} map[string]any "available/reason"
// @Router /auth/check-accountId [get]
func (h *Auth) CheckAccountID(c *gin.Context) {
	accountID := c.Query("accountId")
	if accountID == "" {
		errors.AbortCoded(c, 400, "AUT0002", "accountId is required", h.Config.IsDev)
		return
	}
	available, reason := h.Svc.CheckLoginNameAvailable(c.Request.Context(), accountID)
	c.JSON(200, gin.H{"available": available, "reason": reason})
}

// ---- register ----

type registerRequest struct {
	AccountID  string                  `json:"accountId"`
	Username   string                  `json:"username"`
	Email      string                  `json:"email"`
	Password   string                  `json:"password"`
	DeviceInfo *auth.DeviceInfoPayload `json:"deviceInfo"`
	Altcha     string                  `json:"altcha"`
}

// Register POST /api/auth/register。
// @Summary 用户注册
// @Tags 认证
// @Accept json
// @Produce json
// @Param body body registerRequest true "注册信息"
// @Success 200 {object} map[string]any "message/email/needVerification"
// @Failure 400 {object} errors.ErrorBody
// @Router /auth/register [post]
func (h *Auth) Register(c *gin.Context) {
	var req registerRequest
	_ = c.ShouldBindJSON(&req)
	res, err := h.Svc.Register(c.Request.Context(), service.RegisterInput{
		AccountID:  req.AccountID,
		Username:   req.Username,
		Email:      req.Email,
		Password:   req.Password,
		DeviceInfo: req.DeviceInfo,
		Altcha:     req.Altcha,
		Ua:         c.Request.UserAgent(),
		DevToken:   h.devToken(c),
		AcceptLang: c.GetHeader("Accept-Language"),
		IP:         h.clientIP(c),
	})
	if err != nil {
		errors.AbortWithAppError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "注册成功，验证码已发送至您的邮箱", "email": res.Email, "needVerification": true})
}

// ---- login ----

type loginRequest struct {
	Identifier string                  `json:"identifier"`
	Email      string                  `json:"email"`
	Password   string                  `json:"password"`
	DeviceInfo *auth.DeviceInfoPayload `json:"deviceInfo"`
	Altcha     string                  `json:"altcha"`
}

// Login POST /api/auth/login。
// @Summary 用户登录
// @Tags 认证
// @Accept json
// @Produce json
// @Param body body loginRequest true "登录信息（identifier=用户名或邮箱）"
// @Success 200 {object} map[string]any "用户对象或 need2FA"
// @Failure 400 {object} errors.ErrorBody
// @Failure 403 {object} errors.ErrorBody "needVerification"
// @Router /auth/login [post]
func (h *Auth) Login(c *gin.Context) {
	var req loginRequest
	_ = c.ShouldBindJSON(&req)
	res, err := h.Svc.Login(c, service.LoginInput{
		Identifier: req.Identifier,
		Email:      req.Email,
		Password:   req.Password,
		DeviceInfo: req.DeviceInfo,
		Altcha:     req.Altcha,
		Ua:         c.Request.UserAgent(),
		DevToken:   h.devToken(c),
		AcceptLang: c.GetHeader("Accept-Language"),
		IP:         h.clientIP(c),
	})
	if err != nil {
		errors.AbortWithAppError(c, err, h.Config.IsDev)
		return
	}
	switch {
	case res.User != nil:
		c.JSON(200, h.Svc.SessionUserJSON(res.User))
	case res.NeedVerification:
		errors.AbortWithAppError(c, errors.NewExtraC("AUT0108", 403,
			"请先验证邮箱后再登录，验证码已发送至您的邮箱",
			map[string]any{"needVerification": true, "email": res.Email}), h.Config.IsDev)
	case res.Need2FA:
		methods := res.TwoFactorMethods
		if methods == nil {
			methods = []string{}
		}
		c.JSON(200, gin.H{
			"need2FA":            true,
			"email":              res.Email,
			"twoFactorChallenge": res.TwoFactorChallenge,
			"twoFactorMethods":   methods,
		})
	default:
		errors.Abort500C(c, "AUT0003", "服务器错误", err, h.Config.IsDev)
	}
}

// ---- logout ----

// Logout POST /api/auth/logout（protect）。吊销会话并清 cookie。
// @Summary 退出登录
// @Tags 认证
// @Security bearerAuth
// @Success 200 {object} map[string]string "message"
// @Router /auth/logout [post]
func (h *Auth) Logout(c *gin.Context) {
	refreshToken := auth.GetRefreshToken(c)
	accessToken := ""
	if v, ok := c.Get(middleware.ContextAuthTokenKey); ok {
		accessToken, _ = v.(string)
	}
	h.Svc.DeactivateForLogout(c, refreshToken, accessToken)
	c.JSON(200, gin.H{"message": "退出成功"})
}

// ---- refresh ----

// Refresh POST /api/auth/refresh：校验 refresh、轮换双 token、新建会话。
// @Summary 刷新令牌
// @Tags 认证
// @Success 200 {object} map[string]any "用户对象"
// @Failure 401 {object} errors.ErrorBody
// @Failure 409 {object} errors.ErrorBody "并发刷新"
// @Router /auth/refresh [post]
func (h *Auth) Refresh(c *gin.Context) {
	refreshToken := auth.GetRefreshToken(c)
	res, err := h.Svc.VerifyRefreshToken(c.Request.Context(), refreshToken)
	if err != nil {
		// 记录 refresh 失败原因（cookie 缺失 / 过期 / 非法）——与"并发宽限"
		// 和"重用检测"在响应上都是 4xx，但排障含义完全不同。
		if appErr, ok := err.(*errors.AppError); ok {
			h.recordRefreshInvalid(c, appErr)
		}
		if appErr, ok := err.(*errors.AppError); ok && appErr.Status == 409 {
			// 并发刷新：不清 cookie 不吊销（固定契约，勿改）。
			errors.AbortWithAppError(c, err, h.Config.IsDev)
			return
		}
		auth.ClearAuthCookies(c, !h.Config.IsDev)
		errors.AbortWithAppError(c, err, h.Config.IsDev)
		return
	}
	if err := h.Svc.RotateRefresh(c, res.User, res.Session, res.StartedAt); err != nil {
		if appErr, ok := err.(*errors.AppError); ok {
			// 轮换防栅命中（改密吊销竞态）：按 401 AppError 渲染，
			// 让客户端停止使用已消费的 refresh 链。
			errors.AbortWithAppError(c, appErr, h.Config.IsDev)
			return
		}
		errors.Abort500C(c, "AUT0004", "服务器错误", err, h.Config.IsDev)
		return
	}
	c.JSON(200, h.Svc.SessionUserJSON(res.User))
}

// recordRefreshInvalid 记录 refresh 的"非重用类"失败（缺 cookie / 过期 / 非法）。
// 409 并发宽限与 401 重用检测在 service 层记录（那里才知道 userId）。
func (h *Auth) recordRefreshInvalid(c *gin.Context, e *errors.AppError) {
	var detail string
	switch e.MessageKey {
	case "auth.noRefreshToken":
		detail = "cookie missing"
	case "auth.refreshTokenExpired":
		detail = "expired"
	case "auth.invalidToken":
		detail = "invalid"
	default:
		return
	}
	h.Svc.Rec.Record(model.AuthEvent{
		Event:  model.AuthEventRefreshInvalid,
		IP:     c.ClientIP(),
		UA:     c.Request.UserAgent(),
		Path:   c.Request.URL.Path,
		Detail: detail,
	})
}

// ---- me ----

// Me GET /api/auth/me（protect）。
// @Summary 获取当前用户
// @Tags 认证
// @Security bearerAuth
// @Produce json
// @Success 200 {object} map[string]any
// @Router /auth/me [get]
func (h *Auth) Me(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	c.JSON(200, h.Svc.MeJSON(user))
}

// ---- sse-ticket ----

// SSETicket GET /api/auth/sse-ticket（protect）：30s 有效的 SSE 票据。
// 票据 jti 携带当前会话的 tokenHash（X-fb2f0c99a3/X-d3dfc4a1d5）：verify 端
// 与 SSE 轮询循环据此复核会话存活，吊销即失效——SSE 不再绕过会话吊销。
// @Summary 获取 SSE 票据
// @Tags 认证
// @Security bearerAuth
// @Success 200 {object} map[string]string "ticket"
// @Router /auth/sse-ticket [get]
func (h *Auth) SSETicket(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	token := auth.GetAccessToken(c)
	if token == "" {
		errors.AbortCoded(c, 401, "AUT0100", "Not authorized, no token", h.Config.IsDev)
		return
	}
	sess, serr := h.Svc.Repos.Sessions.FindByTokenHash(c.Request.Context(), auth.HashToken(token))
	if serr != nil || !sess.IsActive || sess.UserID != user.ID {
		errors.AbortCoded(c, 401, "AUT0105", "Not authorized, token revoked", h.Config.IsDev)
		return
	}
	ticket, err := h.Svc.Signer.Sign(user.ID.Hex(), "sse-ticket", 30*time.Second, map[string]string{"jti": sess.TokenHash})
	if err != nil {
		errors.Abort500C(c, "AUT0005", "服务器错误", err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"ticket": ticket})
}
