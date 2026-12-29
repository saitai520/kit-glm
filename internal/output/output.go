package output

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"kit-glm-refresh/internal/client"
)

// timeLayout 配额时刻的展示格式
const timeLayout = "2006-01-02 15:04:05"

// RenderText 将配额结果渲染为多行中文文本。
// TOKENS_LIMIT 行附带剩余时间（向下取整到分钟，形如 2h21m / 45m），
// 重置时刻已过则显示 (已过期)；TIME_LIMIT 为 nil 时省略 MCP(月) 行。
func RenderText(s client.QuotaStatus, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "套餐: %s    查询: %s\n", s.Level, now.Format(timeLayout))
	if s.Tokens != nil {
		fmt.Fprintf(&b, "5h 用量: %2d%%  重置: %s %s\n",
			s.Tokens.Percentage, s.Tokens.NextReset.Format(timeLayout),
			remainingSuffix(s.Tokens.NextReset, now))
	}
	if s.Time != nil {
		fmt.Fprintf(&b, "MCP(月): %2d%%  重置: %s\n",
			s.Time.Percentage, s.Time.NextReset.Format(timeLayout))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// remainingSuffix 返回括号包裹的剩余时间说明；已过重置时刻时返回 (已过期)
func remainingSuffix(reset, now time.Time) string {
	d := reset.Sub(now)
	if d <= 0 {
		return "(已过期)"
	}
	m := int(d.Minutes()) // 向下取整到分钟
	if h := m / 60; h > 0 {
		return fmt.Sprintf("(还剩 %dh%dm)", h, m%60)
	}
	return fmt.Sprintf("(还剩 %dm)", m)
}

// quotaLimitJSON 是输出 JSON 中单个限额项的结构
type quotaLimitJSON struct {
	Percentage    int    `json:"percentage"`
	NextResetTime int64  `json:"nextResetTime"` // epoch 毫秒
	ResetLocal    string `json:"resetLocal"`    // 按该时刻本地时区格式化
}

// quotaOutputJSON 输出结构。tokensLimit/timeLimit 用指针序列化：
// 为 nil 时输出显式 null 而非省略字段
type quotaOutputJSON struct {
	Level       string          `json:"level"`
	TokensLimit *quotaLimitJSON `json:"tokensLimit"`
	TimeLimit   *quotaLimitJSON `json:"timeLimit"`
	Limits      json.RawMessage `json:"limits"` // 原样保留 limits 数组
}

// RenderJSON 将配额结果渲染为 JSON。
// limits 取自 client.QuotaStatus.Raw 并原样保留；Raw 缺失或无 limits 时输出 null。
func RenderJSON(s client.QuotaStatus) ([]byte, error) {
	out := quotaOutputJSON{Level: s.Level}
	if s.Tokens != nil {
		out.TokensLimit = &quotaLimitJSON{
			Percentage:    s.Tokens.Percentage,
			NextResetTime: s.Tokens.NextReset.UnixMilli(),
			ResetLocal:    s.Tokens.NextReset.Format(timeLayout),
		}
	}
	if s.Time != nil {
		out.TimeLimit = &quotaLimitJSON{
			Percentage:    s.Time.Percentage,
			NextResetTime: s.Time.NextReset.UnixMilli(),
			ResetLocal:    s.Time.NextReset.Format(timeLayout),
		}
	}
	// 宽松提取 limits 原始字节；解析失败保持 nil（序列化为 null）
	var wrapper struct {
		Limits json.RawMessage `json:"limits"`
	}
	if len(s.Raw) > 0 {
		_ = json.Unmarshal(s.Raw, &wrapper)
		out.Limits = wrapper.Limits
	}
	return json.Marshal(out)
}
