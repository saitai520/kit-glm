package config

import (
	"strings"
	"testing"
)

const wantMonitorURL = "https://open.bigmodel.cn/api/monitor/usage/quota/limit"

// getenvFromMap 构造一个基于 map 的 getenv 注入函数，便于测试
func getenvFromMap(m map[string]string) func(string) string {
	return func(key string) string {
		return m[key]
	}
}

func TestLoadConfigMonitorURLAnthropicBase(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"ZHIPU_API_KEY":  "k1",
		"ZHIPU_BASE_URL": "https://open.bigmodel.cn/api/anthropic",
	}))
	if err != nil {
		t.Fatalf("LoadConfig 返回错误: %v", err)
	}
	if cfg.MonitorURL != wantMonitorURL {
		t.Fatalf("MonitorURL = %q, 期望 %q", cfg.MonitorURL, wantMonitorURL)
	}
}

func TestLoadConfigMonitorURLTrailingSlash(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"ZHIPU_API_KEY":  "k1",
		"ZHIPU_BASE_URL": "https://open.bigmodel.cn/api/paas/v4/",
	}))
	if err != nil {
		t.Fatalf("LoadConfig 返回错误: %v", err)
	}
	if cfg.MonitorURL != wantMonitorURL {
		t.Fatalf("MonitorURL = %q, 期望 %q", cfg.MonitorURL, wantMonitorURL)
	}
}

func TestLoadConfigMonitorURLDefaultBase(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"ZHIPU_API_KEY": "k1",
	}))
	if err != nil {
		t.Fatalf("LoadConfig 返回错误: %v", err)
	}
	if cfg.MonitorURL != wantMonitorURL {
		t.Fatalf("MonitorURL = %q, 期望 %q", cfg.MonitorURL, wantMonitorURL)
	}
}

func TestLoadConfigMissingAPIKey(t *testing.T) {
	_, err := LoadConfig(getenvFromMap(map[string]string{}))
	if err == nil {
		t.Fatal("缺少 ZHIPU_API_KEY 时应返回 error，实际为 nil")
	}
	if !strings.Contains(err.Error(), "ZHIPU_API_KEY") {
		t.Fatalf("错误信息应包含变量名 ZHIPU_API_KEY: %v", err)
	}
	if !strings.Contains(err.Error(), "export") {
		t.Fatalf("错误信息应包含 export 设置示例: %v", err)
	}
}

func TestLoadConfigRefreshCmd(t *testing.T) {
	cfg, err := LoadConfig(getenvFromMap(map[string]string{
		"ZHIPU_API_KEY":       "k1",
		"GLM_REFRESH_COMMAND": "foo bar",
	}))
	if err != nil {
		t.Fatalf("LoadConfig 返回错误: %v", err)
	}
	if cfg.RefreshCmd != "foo bar" {
		t.Fatalf("RefreshCmd = %q, 期望 %q", cfg.RefreshCmd, "foo bar")
	}

	cfg, err = LoadConfig(getenvFromMap(map[string]string{
		"ZHIPU_API_KEY": "k1",
	}))
	if err != nil {
		t.Fatalf("LoadConfig 返回错误: %v", err)
	}
	wantCmd := "/usr/local/node/node-v24/bin/claude -p \"1\""
	if cfg.RefreshCmd != wantCmd {
		t.Fatalf("RefreshCmd = %q, 期望默认值 %q", cfg.RefreshCmd, wantCmd)
	}
}
