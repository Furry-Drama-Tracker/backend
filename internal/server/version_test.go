package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Furry-Drama-Tracker/backend/internal/buildinfo"
)

// TestVersionEndpoint 验证 GET /api/version 公开可读且返回 8 位短提交号。
// 具体值随构建机变化，故只锁定形态（与前端 f:/b: 标签、SemVer build metadata 一致）。
func TestVersionEndpoint(t *testing.T) {
	ts := testServer(t)
	resp, err := http.Get(ts.URL + "/api/version")
	if err != nil {
		t.Fatalf("GET /api/version: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc == "" {
		t.Fatal("Cache-Control 缺失")
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	commit, _ := body["commit"].(string)
	if commit == "" {
		t.Fatalf("commit 缺失: %v", body)
	}
	if len(commit) != buildinfo.ShortLen && commit != buildinfo.Unknown {
		t.Fatalf("commit=%q 长度应为 %d（或 unknown）", commit, buildinfo.ShortLen)
	}
	if _, ok := body["goVersion"].(string); !ok {
		t.Fatalf("goVersion 缺失: %v", body)
	}
	if _, ok := body["source"].(string); !ok {
		t.Fatalf("source 缺失: %v", body)
	}
}
