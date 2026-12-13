package ratelimit

import (
	"net"
	"strings"
	"time"
)

// 命名限流器名称（用于日志与 key 命名空间；固定命名，勿改——改动会使既有计数 key 失效）。
const (
	GlobalName             = "global"
	CaptchaName            = "captcha"
	AuthName               = "auth"
	RegisterName           = "register"
	CheckAccountIDName     = "checkAccountId"
	PasswordResetName      = "passwordReset"
	ChangeEmailName        = "changeEmail"
	TwoFactorName          = "twoFactor"
	RefreshName            = "refresh"
	EmailVerifyName        = "emailVerify"
	RequestEmailChangeName = "requestEmailChange"
)

// Spec 描述一个命名限流器（windowMs/max/message 为固定契约，勿随意改）。
//
// Mounts 列出该限流器的挂载路径（不含 /api 前缀）。空表示全局型
// 限流器（挂载于 /api/，匹配全部 /api/ 前缀，含 /api/health）。
// 挂载语义由 middleware.RateLimit 消费：每个 Mount 只匹配 /api/<Mount>
// 精确与子路径。
type Spec struct {
	Name    string
	Mounts  []string
	Window  time.Duration
	Max     int
	Message string
}

// 限流器参数与文案（固定契约，勿随意改；Message 为 429 响应体
// {"message": <Message>} 的内容）。Mounts 为挂载路径
// （不含 /api 前缀；空 = 全局）。
var (
	// GlobalSpec 全局限流器 300/60s。跳过 /api/translate 与 /api/auth/captcha
	// 路径（固定 skip 规则，由 middleware 施加）。
	GlobalSpec = Spec{
		Name: GlobalName, Window: time.Minute, Max: 300,
		Message: "请求过于频繁，请稍后再试",
	}
	// CaptchaSpec 验证码限流器 60/60s（挂 /api/auth/captcha）。
	CaptchaSpec = Spec{
		Name: CaptchaName, Mounts: []string{"/auth/captcha"},
		Window: time.Minute, Max: 60,
		Message: "请求过于频繁，请稍后再试",
	}
	// AuthSpec 登录限流器 5/15min（挂 /api/auth/login）。非生产且
	// SKIP_RATE_LIMIT=1 时跳过（固定 skip 规则，由 middleware 施加）。
	AuthSpec = Spec{
		Name: AuthName, Mounts: []string{"/auth/login"},
		Window: 15 * time.Minute, Max: 5,
		Message: "登录尝试过多，请15分钟后再试",
	}
	// RegisterSpec 注册限流器 3/1h（挂 /api/auth/register）。
	RegisterSpec = Spec{
		Name: RegisterName, Mounts: []string{"/auth/register"},
		Window: time.Hour, Max: 3,
		Message: "注册尝试过多，请1小时后再试",
	}
	// CheckAccountIDSpec 账号ID占用检查限流器 20/60s（挂 /api/auth/check-accountId）。
	CheckAccountIDSpec = Spec{
		Name: CheckAccountIDName, Mounts: []string{"/auth/check-accountId"},
		Window: time.Minute, Max: 20,
		Message: "请求过于频繁，请稍后再试",
	}
	// PasswordResetSpec 密码重置限流器 3/1h（挂 forgot/reset/change-password 三处）。
	// 注意：/users/login-name 与 /admin/verify-password 也挂本 spec——曾因 Mounts
	// 缺项而实际无限流（限流中间件对非挂载路径 no-op，只剩全局 300/min，
	// 审计 F-cad7de224c / X-fbc4e07083），密码猜测神谕仅受全局限流约束。
	PasswordResetSpec = Spec{
		Name:   PasswordResetName,
		Mounts: []string{"/auth/forgot-password", "/auth/reset-password", "/auth/change-password",
			"/users/login-name", "/admin/verify-password"},
		Window: time.Hour, Max: 3,
		Message: "操作过于频繁，请稍后再试",
	}
	// ChangeEmailSpec 修改邮箱限流器 3/1h（挂 /api/auth/change-email）。
	ChangeEmailSpec = Spec{
		Name: ChangeEmailName, Mounts: []string{"/auth/change-email"},
		Window: time.Hour, Max: 3,
		Message: "操作过于频繁，请稍后再试",
	}
	// TwoFactorSpec 2FA 限流器 5/15min（挂 login-2fa/enable/verify-enable/disable/
	// verify 与邮件 OTP 发码五处）。
	// 注意：/2fa/enable 是凭据写入（植入第二因素），必须在本列内——曾因缺项而
	// 实际无限流（限流中间件对非挂载路径 no-op，只剩全局 300/min）。
	// 注意：/auth/refresh 不在此列——正常轮换流量与暴力破解额度共桶会让
	// 移动网络（运营商 NAT 共享出口 IP）用户被误伤成 429，见 RefreshSpec。
	TwoFactorSpec = Spec{
		Name: TwoFactorName,
		Mounts: []string{"/auth/login-2fa", "/2fa/enable", "/2fa/verify-enable", "/2fa/disable",
			"/2fa/verify", "/auth/2fa/email-otp/send"},
		Window: 15 * time.Minute, Max: 5,
		Message: "操作过于频繁，请15分钟后再试",
	}
	// PasskeySpec Passkey（WebAuthn）仪式限流器 10/15min（IP 键：注册/登录仪式
	// 请求体不含 email，天然走 IP 键；仪式本身有 ceremony 会话一次性约束）。
	PasskeySpec = Spec{
		Name: "passkey",
		Mounts: []string{"/passkeys/register/options", "/passkeys/register/verify",
			"/auth/passkey/options", "/auth/passkey/verify"},
		Window:  15 * time.Minute, Max: 10,
		Message: "操作过于频繁，请15分钟后再试",
	}
	// RefreshSpec 令牌轮换限流器 60/15min（挂 /api/auth/refresh）。	// 背景：access 15 分钟一换 → 单用户约 4 次/小时；共享出口 IP 下多个用户
	// 叠加很容易超过原 2FA 桶的 5/15min，客户端会把 429 当成登出。
	// 取值 60/15min（4 次/分钟）既能容纳 NAT 共享与多标签页并发，又保留 DoS 约束；
	// refresh token 是高熵随机串，不存在被爆破的现实风险，故按可用性优先。
	RefreshSpec = Spec{
		Name: RefreshName, Mounts: []string{"/auth/refresh"},
		Window: 15 * time.Minute, Max: 60,
		Message: "会话刷新过于频繁，请稍后再试",
	}
	// EmailVerifySpec 邮箱验证限流器 5/1h（挂 verify-email/resend-verification/
	// resend-verification-by-email 三处）。
	EmailVerifySpec = Spec{
		Name: EmailVerifyName,
		Mounts: []string{"/auth/verify-email", "/auth/resend-verification",
			"/auth/resend-verification-by-email"},
		Window: time.Hour, Max: 5,
		Message: "操作过于频繁，请稍后再试",
	}
	// RequestEmailChangeSpec 申请更换邮箱限流器 3/1h（挂 /api/auth/request-email-change）。
	// 注意：key 生成规则是固定契约，勿改（改动会使既有计数失效）：实际生成的 key
	// 恒为 "[object Object]:<newEmail 小写>" —— IP 被忽略，仅按邮箱限流
	// （历史怪癖：keyGenerator 把请求对象传给了 ipKeyGenerator）。
	// middleware 按此规则生成 key。
	RequestEmailChangeSpec = Spec{
		Name: RequestEmailChangeName, Mounts: []string{"/auth/request-email-change"},
		Window: time.Hour, Max: 3,
		Message: "操作过于频繁，请稍后再试",
	}
	// ExportSpec 个人数据导出限流器 3/1h（挂 /api/users/export-my-data）。
	ExportSpec = Spec{
		Name: "export", Mounts: []string{"/users/export-my-data"},
		Window: time.Hour, Max: 3,
		Message: "导出请求过于频繁，请1小时后再试",
	}
	// FriendLinkApplySpec 友链申请限流器 5/1h，防止匿名/登录用户刷申请邮件。
	FriendLinkApplySpec = Spec{
		Name: "friendLinkApply", Mounts: []string{"/friend-links/apply"},
		Window: time.Hour, Max: 5,
		Message: "友链申请过于频繁，请1小时后再试",
	}
	// ReportSpec 举报提交限流器 10/1h，防止刷举报。
	ReportSpec = Spec{
		Name: "report", Mounts: []string{"/reports"},
		Window: time.Hour, Max: 10,
		Message: "举报提交过于频繁，请1小时后再试",
	}
	// UploadSpec 上传限流器 20/1h（用于主要上传端点，降低磁盘耗尽风险）。
	UploadSpec = Spec{
		Name: "upload",
		Mounts: []string{
			"/users/avatar", "/episodes/upload", "/themes/upload-wallpaper",
			"/themes/upload-icon", "/wallpapers/personal", "/site-content/upload",
			"/icons/upload",
		},
		Window: time.Hour, Max: 20,
		Message: "上传过于频繁，请稍后再试",
	}
)

// IPKey 归一化客户端 IP key（key 格式为固定契约，勿改）：
//   - IPv4（含 IPv4-mapped IPv6，如 ::ffff:127.0.0.1）→ 归一化 IPv4 字符串；
//   - 纯 IPv6 → 截断为 /56 网络前缀并附 "/56" 后缀（如 2001:db8:0:1:2:3:4:5
//     → "2001:db8::/56"，::1 → "::/56"）；
//   - 无法解析的输入原样返回。
func IPKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	masked := parsed.Mask(net.CIDRMask(56, 128))
	return masked.String() + "/56"
}

// NormalizeXFF 取 X-Forwarded-For 首值（逗号分隔，trim 空白）。
// 等价于信任代理=1 时取链上第一个地址作为客户端 IP 的语义。
// 空串返回 ""，由调用方决定是否回退到 RemoteAddr。
func NormalizeXFF(xff string) string {
	if idx := strings.IndexByte(xff, ','); idx >= 0 {
		xff = xff[:idx]
	}
	return strings.TrimSpace(xff)
}
