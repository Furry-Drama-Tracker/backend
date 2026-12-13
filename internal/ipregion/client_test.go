package ipregion

import (
	"context"
	"fmt"
	"testing"
)

func TestLocalIP(t *testing.T) {
	c := NewClient(nil)
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		if got := c.GetRegion(context.Background(), ip); got != "本地" {
			t.Fatalf("ip %s should be 本地, got %q", ip, got)
		}
	}
}

func TestCacheAndFallback(t *testing.T) {
	var calls int
	c := NewClient(func(ctx context.Context, ip string) string {
		calls++
		return "中国 · 上海 · 上海 · 虹口区"
	})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if got := c.GetRegion(ctx, "8.8.8.8"); got != "中国 · 上海 · 上海 · 虹口区" {
			t.Fatalf("region mismatch: %q", got)
		}
	}
	if calls != 1 {
		t.Fatalf("expected 1 fetch (cached), got %d", calls)
	}
}

func TestCacheEviction(t *testing.T) {
	c := NewClient(func(ctx context.Context, ip string) string { return "X" })
	ctx := context.Background()
	// 超过上限触发淘汰，但不应 panic，且最近访问仍命中。
	for i := 0; i < cacheMax+50; i++ {
		c.GetRegion(ctx, fmt.Sprintf("10.0.0.%d", i%250))
	}
	if got := c.GetRegion(ctx, "10.0.0.0"); got != "X" {
		t.Fatalf("expected hit, got %q", got)
	}
}

func TestUnknownOnFetchError(t *testing.T) {
	c := NewClient(func(ctx context.Context, ip string) string { return "未知" })
	if got := c.GetRegion(context.Background(), "1.2.3.4"); got != "未知" {
		t.Fatalf("expected 未知, got %q", got)
	}
}

// TestDisabledNoOutbound 禁用态（默认装配）不得解析：本地 IP 仍识别，其余一律 "未知"。
// ADR-030 起 IP 地域只走离线库，禁用态是「零外呼」的唯一保证，故此处只断言行为。
func TestDisabledNoOutbound(t *testing.T) {
	c := NewDisabled()
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		if got := c.GetRegion(context.Background(), ip); got != "本地" {
			t.Fatalf("ip %s 应返回 本地, got %q", ip, got)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2001:4860:4860::8888", "10.0.0.1"} {
		if got := c.GetRegion(context.Background(), ip); got != "未知" {
			t.Fatalf("禁用态下 ip %s 应返回 未知, got %q", ip, got)
		}
	}
}

// TestFormatCzdb 校验 czdb tab 分隔输出的整理：过滤空值与 "null"、
// 最多取 4 列、全空返回 "未知"。
func TestFormatCzdb(t *testing.T) {
	cases := []struct{ in, want string }{
		// 官方库实测形态：地域段(– 连接)<TAB>归属描述，描述丢弃，– 拆段
		{"中国–江苏–南京\t南京信风网络科技有限公司GreatbitDNS服务器", "中国 · 江苏 · 南京"},
		{"美国–加利福尼亚州–圣克拉拉–山景城\t谷歌公司DNS服务器", "美国 · 加利福尼亚州 · 圣克拉拉 · 山景城"},
		{"中国–浙江\t阿里云", "中国 · 浙江"},
		{"IANA\t局域网IP(Private-Use)", "IANA"},
		{"中国–上海\t上海\t多余段", "中国 · 上海"},
		// tab 列形态（geo mapping 启用，首个 tab 段不含 –）
		{"中国\t上海\t上海\t虹口区\t中国联通", "中国 · 上海 · 上海 · 虹口区"},
		{"中国\t广东\t深圳\t南山", "中国 · 广东 · 深圳 · 南山"},
		{"中国\tnull\tnull\tnull\t电信", "中国"},
		{"\tnull\t\t", "未知"},
		{"美国\t加利福尼亚\t洛杉矶", "美国 · 加利福尼亚 · 洛杉矶"},
		// 纯地域段无描述
		{"中国–浙江", "中国 · 浙江"},
		{"", "未知"},
		{"null", "未知"},
	}
	for _, tc := range cases {
		if got := formatCzdb(tc.in); got != tc.want {
			t.Fatalf("formatCzdb(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestCzdbClientInvalidPath 非法路径构造必须报错，且不 panic。
func TestCzdbClientInvalidPath(t *testing.T) {
	if _, err := NewCzdbClient(t.TempDir()+"/missing.czdb", "", "key"); err == nil {
		t.Fatal("不存在的库文件应返回错误")
	}
	if _, err := NewCzdbClient("", "", "key"); err == nil {
		t.Fatal("未指定任何库路径应返回错误")
	}
}

// TestWithFallback 校验兜底链：首选成功不触发兜底，首选 "未知" 改走兜底。
func TestWithFallback(t *testing.T) {
	primary := NewClient(func(ctx context.Context, ip string) string {
		if ip == "1.1.1.1" {
			return "首选 · 结果"
		}
		return "未知"
	})
	fallback := NewClient(func(ctx context.Context, ip string) string { return "兜底 · 结果" })

	if got := primary.GetRegion(context.Background(), "1.1.1.1"); got != "首选 · 结果" {
		t.Fatalf("primary hit 应直接返回, got %q", got)
	}
	chained := primary.WithFallback(fallback)
	if got := chained.GetRegion(context.Background(), "1.1.1.1"); got != "首选 · 结果" {
		t.Fatalf("chained primary hit 应直接返回, got %q", got)
	}
	if got := chained.GetRegion(context.Background(), "2.2.2.2"); got != "兜底 · 结果" {
		t.Fatalf("chained primary miss 应走兜底, got %q", got)
	}
	if primary.WithFallback(nil) != primary {
		t.Fatal("兜底为 nil 时应原样返回")
	}
	var nilClient *Client
	if nilClient.WithFallback(fallback) != fallback {
		t.Fatal("nil 接收方应返回兜底侧")
	}
}

// TestNewConfiguredClientWiring 校验按配置装配：唯一数据源是 czdb 离线库；
// 未配置库路径返回 nil（保持禁用态）；库文件不可用时返回 nil + 错误，
// 且**不得**回落到任何网络数据源（ADR-030：IP 地址不出服务器）。
func TestNewConfiguredClientWiring(t *testing.T) {
	if c, err := NewConfiguredClient("", "", ""); c != nil {
		t.Fatal("未配置离线库路径应返回 nil")
	} else if err != nil {
		t.Fatalf("未配置离线库不应报错: %v", err)
	}

	if c, err := NewConfiguredClient(t.TempDir()+"/missing.czdb", "", "key"); c != nil {
		t.Fatal("czdb 加载失败应返回 nil（不得回落其它数据源）")
	} else if err == nil {
		t.Fatal("czdb 加载失败应报错")
	}
}
