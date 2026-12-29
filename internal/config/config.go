package config

import (
	"fmt"
	"net/url"
)

// 默认监控接口路径（相对站点根），拼接在 scheme://host 之后
const monitorUsagePath = "/api/monitor/usage/quota/limit"

// 默认刷新命令（未设置 GLM_REFRESH_COMMAND 时使用）
const defaultRefreshCmd = "/usr/local/node/node-v24/bin/claude -p \"1\""

// 默认 ZHIPU_BASE_URL（仅取 scheme://host）
const defaultBaseURL = "https://open.bigmodel.cn"

// Config 保存运行所需的配置项
type Config struct {
	APIKey     string // ZHIPU_API_KEY
	MonitorURL string // 完整监控接口 URL
	RefreshCmd string // GLM_REFRESH_COMMAND 或默认值
}

// LoadConfig 从 getenv 读取环境变量并推导监控接口 URL。
// 缺少 ZHIPU_API_KEY 时返回错误（错误信息不含任何 key 值）。
func LoadConfig(getenv func(string) string) (Config, error) {
	apiKey := getenv("ZHIPU_API_KEY")
	if apiKey == "" {
		return Config{}, fmt.Errorf("环境变量 ZHIPU_API_KEY 未设置，请先执行: export ZHIPU_API_KEY=\"你的APIKey\"")
	}

	baseURL := getenv("ZHIPU_BASE_URL")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return Config{}, fmt.Errorf("解析 ZHIPU_BASE_URL 失败: %w", err)
	}
	if u.Host == "" {
		return Config{}, fmt.Errorf("ZHIPU_BASE_URL 缺少主机名，无法推导监控地址")
	}
	monitorURL := u.Scheme + "://" + u.Host + monitorUsagePath

	refreshCmd := getenv("GLM_REFRESH_COMMAND")
	if refreshCmd == "" {
		refreshCmd = defaultRefreshCmd
	}

	return Config{
		APIKey:     apiKey,
		MonitorURL: monitorURL,
		RefreshCmd: refreshCmd,
	}, nil
}
