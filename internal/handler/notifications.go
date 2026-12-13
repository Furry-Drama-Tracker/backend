package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/Furry-Drama-Tracker/backend/internal/config"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/middleware"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/ratelimit"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// SSE 连接管理常量（固定契约，勿调）。
const (
	maxSSEConnections    = 500 // MAX_SSE_CONNECTIONS
	maxSSEPerIP          = 10  // MAX_SSE_PER_IP
	maxSSEClientsPerUser = 5   // 每用户最多连接数（超出驱逐最旧）
	sseHeartbeatInterval = 30 * time.Second
	sseNotificationPoll  = 10 * time.Second
	sseConnectionTimeout = 30 * time.Minute
)

// sseClient 是一条活跃的 SSE 连接。cancel 用于驱逐最旧连接时终止其 handler。
type sseClient struct {
	cancel context.CancelFunc
}

// Notifications 是通知域（/api/notifications）handler 容器。12 个端点通过 Register 挂载到
// /api/notifications（server.RegisterRoutes 挂载）。
type Notifications struct {
	Repos  *repository.Repos
	Config *config.Config
	AuthMW *middleware.Auth
	RL     func(ratelimit.Spec) gin.HandlerFunc

	// PushSubs 推送订阅仓储（pushsubscriptions 集合；repos.go 未注册，本域独占）。
	PushSubs *repository.PushSubscriptionRepo

	// SSE 连接簿（用户连接列表/IP 计数/全局总数，互斥保护）。
	sseMu       sync.Mutex
	sseClients  map[string][]*sseClient // userId → 连接列表
	sseTotal    int
	sseIPCounts map[string]int
}

// NewNotifications 构造通知 handler 容器。db 用于构造推送订阅仓储
// （collection pushsubscriptions，repos.go 未注册该集合）。
func NewNotifications(repos *repository.Repos, cfg *config.Config, amw *middleware.Auth,
	rl func(ratelimit.Spec) gin.HandlerFunc, db *mongo.Database) *Notifications {
	return &Notifications{
		Repos:       repos,
		Config:      cfg,
		AuthMW:      amw,
		RL:          rl,
		PushSubs:    repository.NewPushSubscriptionRepo(db.Collection("pushsubscriptions")),
		sseClients:  map[string][]*sseClient{},
		sseIPCounts: map[string]int{},
	}
}

// Register 挂载 /api/notifications 全部端点（不含 /api 前缀；
// /stream 公开，其余 protect，勿变）。
func (h *Notifications) Register(g *gin.RouterGroup) {
	g.GET("/stream", h.Stream)
	g.POST("/subscribe-reminder", h.AuthMW.Protect(), h.SubscribeReminder)
	g.GET("/list", h.AuthMW.Protect(), h.List)
	g.GET("/unread-count", h.AuthMW.Protect(), h.UnreadCount)
	g.PUT("/read-all", h.AuthMW.Protect(), h.ReadAll)
	g.PUT("/read-episode/:episodeId", h.AuthMW.Protect(), h.ReadEpisode)
	g.PUT("/read/:id", h.AuthMW.Protect(), h.Read)
	g.DELETE("/clear-read", h.AuthMW.Protect(), h.ClearRead)
	g.DELETE("/:id", h.AuthMW.Protect(), h.Delete)
	g.GET("/vapid-public-key", h.VapidPublicKey)
	g.POST("/push/subscribe", h.AuthMW.Protect(), h.PushSubscribe)
	g.POST("/push/unsubscribe", h.AuthMW.Protect(), h.PushUnsubscribe)
}

// ---- 端点 ----

// Stream GET /api/notifications/stream（ticket 认证的 SSE 长连接：
// 心跳 30s、单连接超时 30min、IP 每 10 条、全局限 500 条、每用户限 5 条）。
// @Summary 通知实时推送（SSE）
// @Tags 通知
// @Param ticket query string false "sse-ticket（GET /auth/sse-ticket 签发，30s 有效）"
// @Success 200 {string} string "text/event-stream"
// @Router /notifications/stream [get]
func (h *Notifications) Stream(c *gin.Context) {
	userID, sessHash, ok := h.verifySSETicket(c)
	if !ok {
		return
	}
	userOID, err := primitive.ObjectIDFromHex(userID)
	if err != nil {
		errors.AbortCoded(c, 401, "NTF0001", "认证信息无效", h.Config.IsDev)
		return
	}

	ip := c.ClientIP()
	var client *sseClient
	var ipAdded, registered bool
	defer func() {
		h.sseMu.Lock()
		defer h.sseMu.Unlock()
		if registered {
			if clients, ok := h.sseClients[userID]; ok {
				idx := -1
				for i, cc := range clients {
					if cc == client {
						idx = i
						break
					}
				}
				if idx >= 0 {
					clients = append(clients[:idx], clients[idx+1:]...)
					if len(clients) == 0 {
						delete(h.sseClients, userID)
					} else {
						h.sseClients[userID] = clients
					}
				}
			}
			if h.sseTotal > 0 {
				h.sseTotal--
			}
		}
		if ipAdded {
			h.decSSEIPLocked(ip)
		}
	}()

	// IP 级别限制（先查再自增，超限直接结束）。
	h.sseMu.Lock()
	ipCount := h.sseIPCounts[ip]
	if ipCount >= maxSSEPerIP {
		h.sseMu.Unlock()
		h.writeSSEHeaders(c)
		h.writeSSEEvent(c, `{"type":"error","message":"Too many connections from this IP"}`)
		return
	}
	h.sseIPCounts[ip] = ipCount + 1
	ipAdded = true
	h.sseMu.Unlock()

	// 已通过 IP 校验：写头 + connected 事件（顺序固定）。
	h.writeSSEHeaders(c)
	h.writeSSEEvent(c, `{"type":"connected"}`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client = &sseClient{cancel: cancel}

	// 全局限 500 条：超过则发送 error 后结束（此时 connected 事件已发，顺序是固定契约）。
	h.sseMu.Lock()
	if h.sseTotal >= maxSSEConnections {
		h.sseMu.Unlock()
		h.writeSSEEvent(c, `{"type":"error","message":"Too many connections"}`)
		return
	}
	// 每用户最多 5 条：超出驱逐最旧连接。
	clients := h.sseClients[userID]
	if len(clients) >= maxSSEClientsPerUser {
		oldest := clients[0]
		clients = clients[1:]
		oldest.cancel()
	}
	h.sseClients[userID] = append(clients, client)
	h.sseTotal++
	registered = true
	h.sseMu.Unlock()

	// 清除服务端 WriteTimeout 对该长连接的限制（main.go 全局 30s）。
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})

	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()
	notifyTicker := time.NewTicker(sseNotificationPoll)
	defer notifyTicker.Stop()
	timeout := time.NewTimer(sseConnectionTimeout)
	defer timeout.Stop()
	closeNotify := c.Writer.CloseNotify()
	since := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-closeNotify:
			return
		case <-timeout.C:
			return
		case <-notifyTicker.C:
			// 会话存活复核（X-d3dfc4a1d5）：票据只在建连时校验一次，若轮询
			// 期间会话被吊销（登出/改密/管理员下线），本连接必须终止——
			// 否则 SSE 成为会话吊销的常驻旁路。每 10s 一次定点查询，量级可控。
			if sess, serr := h.Repos.Sessions.FindByTokenHash(c.Request.Context(), sessHash); serr != nil || !sess.IsActive {
				return
			}
			// 轮询当前用户的新通知并推送 SSE 事件。使用 DB 作为唯一事实来源，
			// 保证多实例/重启后也能工作；每连接 10s 一次，量级可控。
			cutoff := time.Now()
			qctx, qcancel := context.WithTimeout(context.Background(), 5*time.Second)
			list, err := h.Repos.Notifications.FindByUser(qctx, userOID, 1, 50)
			unread, _ := h.Repos.Notifications.CountUnread(qctx, userOID)
			qcancel()
			if err == nil {
				for i := len(list) - 1; i >= 0; i-- {
					n := &list[i]
					if !n.CreatedAt.After(since) {
						continue
					}
					payload, merr := json.Marshal(gin.H{
						"type":         "notification",
						"notification": notificationJSON(n),
						"unreadCount":  unread,
					})
					if merr != nil {
						continue
					}
					if _, werr := c.Writer.WriteString("event: notification\ndata: " + string(payload) + "\n\n"); werr != nil {
						return
					}
					c.Writer.Flush()
				}
				since = cutoff
			}
		case <-ticker.C:
			if _, err := c.Writer.WriteString(":heartbeat\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

// SubscribeReminder POST /api/notifications/subscribe-reminder（protect）。
// 订阅剧集更新提醒：复用追番(Follow)机制，未追番则创建追番关系。
// @Summary 订阅剧集更新提醒
// @Tags 通知
// @Security bearerAuth
// @Accept json
// @Param body body object true "episodeId"
// @Success 200 {object} map[string]any "message/subscribed"
// @Router /notifications/subscribe-reminder [post]
func (h *Notifications) SubscribeReminder(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	var req struct {
		EpisodeID string `json:"episodeId"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.EpisodeID == "" {
		errors.AbortCoded(c, 400, "NTF0002", "缺少剧集ID", h.Config.IsDev)
		return
	}
	oid, err := primitive.ObjectIDFromHex(req.EpisodeID)
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	ctx := c.Request.Context()
	episode, err := h.Repos.Episodes.FindByID(ctx, oid)
	if err != nil {
		if repository.IsNotFound(err) {
			errors.AbortCoded(c, 404, "NTF0003", "剧集不存在", h.Config.IsDev)
			return
		}
		serverError(c, err, h.Config.IsDev)
		return
	}
	follow, err := h.Repos.Follows.FollowFindByUserEpisode(ctx, user.ID, oid)
	if err != nil && !repository.IsNotFound(err) {
		serverError(c, err, h.Config.IsDev)
		return
	}
	if follow == nil {
		if err := h.Repos.Follows.FollowInsert(ctx, &model.Follow{
			UserID:             user.ID,
			EpisodeID:          oid,
			FollowedAtEpisodes: episode.CurrentEpisodes,
			CreatedAt:          time.Now(),
		}); err != nil {
			serverError(c, err, h.Config.IsDev)
			return
		}
	}
	c.JSON(200, gin.H{"message": "订阅提醒成功", "subscribed": true})
}

// List GET /api/notifications/list（protect，分页）。
// @Summary 通知列表
// @Tags 通知
// @Security bearerAuth
// @Param page query int false "页码（默认1）"
// @Param limit query int false "每页数量（默认20，≤100）"
// @Success 200 {object} map[string]any "list/page/limit/total/totalPages"
// @Router /notifications/list [get]
func (h *Notifications) List(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	page, limit := notificationsPageLimit(c)
	ctx := c.Request.Context()
	total, err := h.Repos.Notifications.CountByUser(ctx, user.ID)
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	list, err := h.Repos.Notifications.FindByUser(ctx, user.ID, page, limit)
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	items := make([]gin.H, 0, len(list))
	for i := range list {
		items = append(items, notificationJSON(&list[i]))
	}
	totalPages := 0
	if total > 0 {
		totalPages = int((total + int64(limit) - 1) / int64(limit))
	}
	c.JSON(200, gin.H{
		"list":       items,
		"page":       page,
		"limit":      limit,
		"total":      total,
		"totalPages": totalPages,
	})
}

// UnreadCount GET /api/notifications/unread-count（protect）。
// @Summary 未读通知数
// @Tags 通知
// @Security bearerAuth
// @Success 200 {object} map[string]any "count"
// @Router /notifications/unread-count [get]
func (h *Notifications) UnreadCount(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	count, err := h.Repos.Notifications.CountUnread(c.Request.Context(), user.ID)
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"count": count})
}

// ReadAll PUT /api/notifications/read-all（protect）：全部未读标记为已读。
// @Summary 全部标记为已读
// @Tags 通知
// @Security bearerAuth
// @Success 200 {object} map[string]string "message"
// @Router /notifications/read-all [put]
func (h *Notifications) ReadAll(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	if _, err := h.Repos.Notifications.MarkAllRead(c.Request.Context(), user.ID); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "All marked as read"})
}

// ReadEpisode PUT /api/notifications/read-episode/:episodeId（protect）：
// 某剧集的未读通知全部标记为已读。
// @Summary 某剧集通知标记为已读
// @Tags 通知
// @Security bearerAuth
// @Param episodeId path string true "剧集 ID"
// @Success 200 {object} map[string]string "message"
// @Router /notifications/read-episode/{episodeId} [put]
func (h *Notifications) ReadEpisode(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	oid, err := primitive.ObjectIDFromHex(c.Param("episodeId"))
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	if _, err := h.Repos.Notifications.MarkEpisodeRead(c.Request.Context(), user.ID, oid); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "Episode notifications marked as read"})
}

// Read PUT /api/notifications/read/:id（protect）：单条通知标记为已读。
// @Summary 单条通知标记为已读
// @Tags 通知
// @Security bearerAuth
// @Param id path string true "通知 ID"
// @Success 200 {object} map[string]string "message"
// @Router /notifications/read/{id} [put]
func (h *Notifications) Read(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	oid, err := primitive.ObjectIDFromHex(c.Param("id"))
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	if err := h.Repos.Notifications.MarkReadByID(c.Request.Context(), oid, user.ID); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "Marked as read"})
}

// ClearRead DELETE /api/notifications/clear-read（protect）：删除全部已读通知。
// @Summary 清理已读通知
// @Tags 通知
// @Security bearerAuth
// @Success 200 {object} map[string]string "message"
// @Router /notifications/clear-read [delete]
func (h *Notifications) ClearRead(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	if _, err := h.Repos.Notifications.ClearRead(c.Request.Context(), user.ID); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "Read notifications cleared"})
}

// Delete DELETE /api/notifications/:id（protect）：删除单条通知。
// @Summary 删除通知
// @Tags 通知
// @Security bearerAuth
// @Param id path string true "通知 ID"
// @Success 200 {object} map[string]string "message"
// @Router /notifications/{id} [delete]
func (h *Notifications) Delete(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	oid, err := primitive.ObjectIDFromHex(c.Param("id"))
	if err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	if err := h.Repos.Notifications.DeleteByIDForUser(c.Request.Context(), oid, user.ID); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "Notification deleted"})
}

// VapidPublicKey GET /api/notifications/vapid-public-key（公开）：返回 Web Push
// VAPID 公钥。未配置时输出 null（固定契约）。
// @Summary VAPID 公钥
// @Tags 通知
// @Success 200 {object} map[string]any "publicKey"
// @Router /notifications/vapid-public-key [get]
func (h *Notifications) VapidPublicKey(c *gin.Context) {
	var publicKey any
	// 只有公私钥都配置时才对外暴露公钥，避免前端误以为 Web Push 可用。
	if h.Config.VAPID.PublicKey != "" && h.Config.VAPID.PrivateKey != "" {
		publicKey = h.Config.VAPID.PublicKey
	}
	c.JSON(200, gin.H{"publicKey": publicKey})
}

// PushSubscribe POST /api/notifications/push/subscribe（protect）：保存浏览器
// Web Push 订阅（userId+endpoint upsert）。
// @Summary 订阅 Web Push
// @Tags 通知
// @Security bearerAuth
// @Accept json
// @Param body body object true "subscription"
// @Success 200 {object} map[string]string "message"
// @Router /notifications/push/subscribe [post]
func (h *Notifications) PushSubscribe(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	var req struct {
		Subscription *pushSubscriptionBody `json:"subscription"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Subscription == nil || req.Subscription.Endpoint == "" {
		errors.AbortCoded(c, 400, "NTF0004", "无效的订阅信息", h.Config.IsDev)
		return
	}
	if err := h.PushSubs.PushSubUpsertByEndpoint(c.Request.Context(), user.ID,
		req.Subscription.Endpoint, req.Subscription.keys(), c.GetHeader("User-Agent")); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "推送订阅成功"})
}

// PushUnsubscribe POST /api/notifications/push/unsubscribe（protect）：取消
// Web Push 订阅（按 userId+endpoint 删除）。
// @Summary 取消 Web Push 订阅
// @Tags 通知
// @Security bearerAuth
// @Accept json
// @Param body body object true "endpoint"
// @Success 200 {object} map[string]string "message"
// @Router /notifications/push/unsubscribe [post]
func (h *Notifications) PushUnsubscribe(c *gin.Context) {
	user, _ := middleware.GetUser(c)
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Endpoint == "" {
		errors.AbortCoded(c, 400, "NTF0005", "缺少endpoint", h.Config.IsDev)
		return
	}
	if err := h.PushSubs.PushSubDeleteByEndpoint(c.Request.Context(), user.ID, req.Endpoint); err != nil {
		serverError(c, err, h.Config.IsDev)
		return
	}
	c.JSON(200, gin.H{"message": "取消推送订阅成功"})
}

// ---- helpers ----

// pushSubscriptionBody 是浏览器 PushManager.subscribe() 返回的订阅对象。
type pushSubscriptionBody struct {
	Endpoint string         `json:"endpoint"`
	Keys     map[string]any `json:"keys"`
}

// keys 提取 {p256dh, auth}（缺失返回空串，宽松转换）。
func (b *pushSubscriptionBody) keys() model.PushSubscriptionKeys {
	return model.PushSubscriptionKeys{
		P256DH: asString(b.Keys["p256dh"]),
		Auth:   asString(b.Keys["auth"]),
	}
}

// verifySSETicket 校验 SSE ticket（verifyJwt + purpose 检查 + 会话绑定复核）。
// ticket 的 jti 携带签发时会话的 tokenHash（SSETicket 签发时绑定，X-fb2f0c99a3/
// X-d3dfc4a1d5）：签发后会话被吊销（登出/改密/管理员下线）则票据立即失效——
// SSE 连接不再成为会话吊销的旁路。失败时已写入 401 响应，返回 ok=false。
func (h *Notifications) verifySSETicket(c *gin.Context) (string, string, bool) {
	ticket := c.Query("ticket")
	if ticket == "" {
		errors.AbortCoded(c, 401, "NTF0006", "需要认证", h.Config.IsDev)
		return "", "", false
	}
	claims, err := h.AuthMW.Signer.Verify(ticket)
	if err != nil {
		errors.AbortCoded(c, 401, "NTF0007", "认证信息无效", h.Config.IsDev)
		return "", "", false
	}
	if claims.Purpose != "sse-ticket" {
		errors.AbortCoded(c, 401, "NTF0008", "无效的ticket", h.Config.IsDev)
		return "", "", false
	}
	if claims.JTI == "" {
		// 无会话绑定的旧格式票据：签发端已升级，剩余票据 30s 内自然过期，直接拒。
		errors.AbortCoded(c, 401, "NTF0008", "无效的ticket", h.Config.IsDev)
		return "", "", false
	}
	sess, serr := h.Repos.Sessions.FindByTokenHash(c.Request.Context(), claims.JTI)
	if serr != nil || !sess.IsActive || sess.UserID.Hex() != claims.ID {
		errors.AbortCoded(c, 401, "NTF0008", "无效的ticket", h.Config.IsDev)
		return "", "", false
	}
	return claims.ID, claims.JTI, true
}

// writeSSEHeaders 写 SSE 响应头（200 + 事件流四件套头，固定契约）。
func (h *Notifications) writeSSEHeaders(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(200)
}

// writeSSEEvent 写一条 SSE data 事件并立即 flush（"data: " 前缀 + 双换行结尾，固定契约）。
func (h *Notifications) writeSSEEvent(c *gin.Context, payload string) {
	_, _ = c.Writer.WriteString("data: " + payload + "\n\n")
	c.Writer.Flush()
}

// decSSEIPLocked 回退某 IP 的连接计数（互斥锁内调用）。
func (h *Notifications) decSSEIPLocked(ip string) {
	if n, ok := h.sseIPCounts[ip]; ok && n > 1 {
		h.sseIPCounts[ip] = n - 1
	} else {
		delete(h.sseIPCounts, ip)
	}
}

// notificationsPageLimit 分页参数钳制（固定契约）：
// page = max(1, parseInt(page)||1)；limit = min(100, max(1, parseInt(limit)||20))。
func notificationsPageLimit(c *gin.Context) (int, int) {
	page := 1
	if p, err := strconv.Atoi(c.Query("page")); err == nil && p > 0 {
		page = p
	}
	limit := 20
	if l, err := strconv.Atoi(c.Query("limit")); err == nil {
		if l < 0 {
			limit = 1 // parseInt 负数 → Math.max(1, 负数) = 1
		} else if l > 0 {
			limit = l
		} // l == 0 → parseInt(0)||20 → 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}

// notificationJSON 组装单条通知响应（与既有集合数据形态一致：
// _id/userId 输出 hex，episodeId 无值时输出 null，metadata 空输出 {}）。
func notificationJSON(n *model.Notification) gin.H {
	var episodeID any
	if n.EpisodeID != nil {
		episodeID = n.EpisodeID.Hex()
	}
	return gin.H{
		"_id":            n.ID.Hex(),
		"userId":         n.UserID.Hex(),
		"episodeId":      episodeID,
		"episodeTitle":   n.EpisodeTitle,
		"episodeTitleEn": n.EpisodeTitleEn,
		"type":           n.Type,
		"link":           n.Link,
		"message":        n.Message,
		"metadata":       orEmptyM(n.Metadata),
		"isRead":         n.IsRead,
		"createdAt":      n.CreatedAt,
		"__v":            0,
	}
}
