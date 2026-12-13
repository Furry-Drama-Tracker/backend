package service

import (
	"context"
	"strings"
	"time"

	"github.com/Furry-Drama-Tracker/backend/internal/auth"
	"github.com/Furry-Drama-Tracker/backend/internal/code"
	"github.com/Furry-Drama-Tracker/backend/internal/errors"
	"github.com/Furry-Drama-Tracker/backend/internal/model"
	"github.com/Furry-Drama-Tracker/backend/internal/repository"
)

// RegisterInput 是注册请求的解析结果。
type RegisterInput struct {
	AccountID  string
	Username   string
	Email      string
	Password   string
	DeviceInfo *auth.DeviceInfoPayload
	Altcha     string
	Ua         string
	DevToken   string
	AcceptLang string
	IP         string
}

// RegisterResult 是注册成功响应数据。
type RegisterResult struct {
	Email            string
	NeedVerification bool
}

// Register 注册流程（校验顺序为固定契约，勿重排）。
// 返回错误时是 *errors.AppError（handler 用 AbortWithAppError 渲染）。
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*RegisterResult, error) {
	// 用户名保留原样大小写（GitHub 式）；唯一性/登录按折叠小写（accountIdLower）判定。
	accountID := strings.TrimSpace(in.AccountID)
	username := strings.TrimSpace(in.Username)
	email := strings.ToLower(strings.TrimSpace(in.Email))

	if !s.VerifyAltcha(in.Altcha, in.DevToken) {
		return nil, errors.NewC("AUT0083", 400, "验证码错误或已过期")
	}
	// 注册凭据要求：用户名 + 密码 + （邮箱 或 外部身份）至少其一。
	// QQ 登录上线后，OAuth 注册路径（externalidentities 有绑定、无邮箱）在此分支放行
	// email 为空；本期 QQ 未开放，邮箱仍为必填。
	if !EmailRegex.MatchString(email) {
		return nil, errors.NewC("AUT0084", 400, "邮箱格式不正确")
	}
	// 用户名（accountId 字段）新规则：小写 POSIX 风格 + 黑名单子串 + 保留名。
	if msg := ValidateLoginName(accountID, s.Config.Security.UsernameBlacklist); msg != "" {
		return nil, errors.NewC("AUT0085", 400, msg)
	}
	if len([]rune(username)) < 1 || len([]rune(username)) > 20 {
		return nil, errors.NewC("AUT0086", 400, "昵称长度需在1-20个字符之间")
	}
	if msg := ValidatePassword(in.Password); msg != "" {
		return nil, errors.NewC("AUT0087", 400, msg)
	}
	// DEMO_EMAILS：注册时拒绝新建演示邮箱（必须已存在），对齐 L180-185。
	if containsFoldSlice(s.Config.JWT.DemoEmails, strings.ToLower(email)) {
		exists, err := s.Repos.Users.ExistsByEmail(ctx, email)
		if err != nil {
			return nil, errors.NewC("AUT0088", 500, "服务器错误")
		}
		if !exists {
			return nil, errors.NewC("AUT0089", 400, "该邮箱不可注册")
		}
	}
	if exists, err := s.Repos.Users.ExistsByEmail(ctx, email); err != nil {
		return nil, errors.NewC("AUT0090", 500, "服务器错误")
	} else if exists {
		// 附带 emailTaken 标志，前端引导去登录（切换登录时可预填该邮箱）。
		return nil, errors.NewExtraC("AUT0091", 400, "该邮箱已被注册", map[string]any{"emailTaken": true})
	}
	if exists, err := s.Repos.Users.ExistsByAccountID(ctx, accountID); err != nil {
		return nil, errors.NewC("AUT0092", 500, "服务器错误")
	} else if exists {
		return nil, errors.NewC("AUT0093", 400, "该账号ID已被占用")
	}
	// 旧用户名保留期检查（改名释放的旧名在 reservedUntil 内不可注册，防冒充；
	// 按折叠小写匹配，注册者无自身豁免）。
	if reserved, err := s.Repos.LoginNameRes.ExistsActive(ctx, strings.ToLower(accountID), time.Now(), nil); err != nil {
		return nil, errors.NewC("AUT0094", 500, "服务器错误")
	} else if reserved {
		return nil, errors.NewC("AUT0095", 400, "该用户名正在保留期，暂时不可注册")
	}

	hash, err := auth.Hash(in.Password)
	if err != nil {
		return nil, errors.NewC("AUT0096", 500, "服务器错误")
	}
	// UID 发号：注册顺序号（首个用户/seed=0；普通注册从计数器取号）。
	uid, err := s.Repos.Counters.NextUID(ctx)
	if err != nil {
		return nil, errors.NewC("AUT0097", 500, "服务器错误")
	}
	parsed := auth.ParseUserAgent(in.Ua)
	di := auth.BuildDeviceInfo(in.DeviceInfo, parsed, in.Ua, in.AcceptLang)
	region := "未知"
	if s.IPRegion != nil {
		region = s.IPRegion.GetRegion(ctx, in.IP)
	}
	user := &model.User{
		UID:                    uid,
		AccountID:              accountID,
		AccountIDLower:         strings.ToLower(accountID),
		Username:               username,
		Email:                  email,
		Password:               hash,
		IsEmailVerified:        false,
		DeviceInfo:             di,
		LastLoginAt:            nil,
		LastLoginIP:            in.IP,
		LastLoginRegion:        region,
		Role:                   "user",
		EmailNotificationPrefs: model.DefaultEmailNotificationPrefs(),
		BackgroundPrefs:        model.DefaultBackgroundPrefs(),
		PersonalWallpapers:     []model.Wallpaper{},
	}
	last := time.Now()
	user.LastLoginAt = &last
	if err := s.Repos.Users.Create(ctx, user); err != nil {
		if repository.IsDuplicateKey(err) {
			return nil, errors.NewC("AUT0098", 400, "该信息已被使用")
		}
		return nil, errors.NewC("AUT0099", 500, "服务器错误")
	}

	// 生成 6 位验证码并发送（10 分钟有效），对齐 L227-234。
	// Mint 保证不覆盖既有未过期条目（6 位码为全用户共享命名空间，静默覆盖
	// 会把攻击者已知的 code 解析到别的账号，见 ADR-019）。
	s.EmailVerifyCodes.DeleteForUser(user.ID.Hex()) // 新码签发前作废旧码(X-7473bcea68),防多码并存放大猜测面
	verifyCode := s.EmailVerifyCodes.Mint(code.Entry{
		UserID:    user.ID.Hex(),
		Email:     user.Email,
		ExpiresAt: time.Now().Add(CodeTTL),
		Attempts:  0,
	})
	if s.Mail != nil {
		go s.Mail.SendVerificationCodeEmail(context.Background(), user.Email, verifyCode, "register")
	}

	return &RegisterResult{Email: user.Email, NeedVerification: true}, nil
}

// ValidatePassword 校验密码规则，返回错误文案或空串（文案为固定契约，勿本地化/勿改）。
// 上限 72 字节对齐 bcrypt 硬限制（auth.Hash 超限会直接报错，不再静默截断）。
func ValidatePassword(p string) string {
	if len([]rune(p)) < 8 {
		return "密码长度至少8位"
	}
	if len(p) > 72 {
		return "密码长度不能超过72个字节（汉字/表情符号占多个字节）"
	}
	hasLetter := false
	hasDigit := false
	for _, r := range p {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			hasLetter = true
		}
		if r >= '0' && r <= '9' {
			hasDigit = true
		}
	}
	if !hasLetter {
		return "密码必须包含至少一个字母"
	}
	if !hasDigit {
		return "密码必须包含至少一个数字"
	}
	return ""
}
