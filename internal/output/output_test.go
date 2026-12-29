package output

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"kit-glm-refresh/internal/client"
)

// sampleQuotaJSON 实测接口样本（与 internal/client/client_test.go 保持一致）
const sampleQuotaJSON = `{"code":200,"msg":"操作成功","success":true,"data":{"level":"lite","limits":[
{"type":"TIME_LIMIT","unit":5,"number":1,"usage":100,"currentValue":6,"remaining":94,"percentage":6,"nextResetTime":1797399182982,"usageDetails":[{"modelCode":"search-prime","usage":3}]},
{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":1,"nextResetTime":1795143608351}]}}`

// renderCST 固定测试时区（+08:00），保证期望输出与时钟无关
var renderCST = time.FixedZone("CST", 8*3600)

// renderNow 任务指定的固定时刻：2026-11-20 08:38:52 CST
func renderNow() time.Time {
	return time.Date(2026, 11, 20, 8, 38, 52, 0, renderCST)
}

// parseSampleQuota 将 sampleQuotaJSON 中的 data 原样取出，
// 并按固定时区构造 client.QuotaStatus 供渲染测试使用
func parseSampleQuota(t *testing.T) client.QuotaStatus {
	t.Helper()
	var outer struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(sampleQuotaJSON), &outer); err != nil {
		t.Fatalf("解析 sampleQuotaJSON 失败: %v", err)
	}
	var data struct {
		Level  string `json:"level"`
		Limits []struct {
			Type        string `json:"type"`
			Percentage  int    `json:"percentage"`
			NextResetMs int64  `json:"nextResetTime"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(outer.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	qs := client.QuotaStatus{Level: data.Level, Raw: outer.Data}
	for _, item := range data.Limits {
		switch item.Type {
		case "TOKENS_LIMIT":
			qs.Tokens = &client.TokenLimit{Percentage: item.Percentage, NextReset: time.UnixMilli(item.NextResetMs).In(renderCST)}
		case "TIME_LIMIT":
			qs.Time = &client.TimeLimit{Percentage: item.Percentage, NextReset: time.UnixMilli(item.NextResetMs).In(renderCST)}
		}
	}
	return qs
}

// sampleLimitsRaw 取出 fixture 中 limits 数组的原始字节，用于验证原样保留
func sampleLimitsRaw(t *testing.T) []byte {
	t.Helper()
	var outer struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(sampleQuotaJSON), &outer); err != nil {
		t.Fatalf("解析 sampleQuotaJSON 失败: %v", err)
	}
	var data struct {
		Limits json.RawMessage `json:"limits"`
	}
	if err := json.Unmarshal(outer.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	return data.Limits
}

// 用例 1: 完整 fixture → 文本输出逐字符精确匹配（重置 前两个空格）
func TestRenderTextExact(t *testing.T) {
	got := RenderText(parseSampleQuota(t), renderNow())
	want := "套餐: lite\n" +
		"5h 用量: 1%  重置: 2026-11-20 11:00:08 (还剩 2h21m)\n" +
		"MCP(月): 6%  重置: 2026-12-16 13:33:02"
	if got != want {
		t.Fatalf("RenderText 不匹配\n获得: %q\n期望: %q", got, want)
	}
}

// 用例 2: 重置时刻早于 now → 显示 (已过期)，无负数剩余
func TestRenderTextExpired(t *testing.T) {
	qs := parseSampleQuota(t)
	qs.Tokens.NextReset = renderNow().Add(-30 * time.Minute)
	got := RenderText(qs, renderNow())
	if !bytes.Contains([]byte(got), []byte("(已过期)")) {
		t.Fatalf("应包含 (已过期), 实际: %q", got)
	}
	if bytes.Contains([]byte(got), []byte("(还剩 -")) {
		t.Fatalf("不应出现负数剩余: %q", got)
	}
}

// 用例 3: 剩余不足 1 小时 → 只显示 45m 形式
func TestRenderTextUnderOneHour(t *testing.T) {
	qs := parseSampleQuota(t)
	qs.Tokens.NextReset = renderNow().Add(45 * time.Minute)
	got := RenderText(qs, renderNow())
	wantLine := "5h 用量: 1%  重置: 2026-11-20 09:23:52 (还剩 45m)"
	if !bytes.Contains([]byte(got), []byte(wantLine)) {
		t.Fatalf("5h 行应为 %q, 实际: %q", wantLine, got)
	}
}

// 用例 4: Time == nil → 无 MCP(月) 行
func TestRenderTextNoTimeLimit(t *testing.T) {
	qs := parseSampleQuota(t)
	qs.Time = nil
	got := RenderText(qs, renderNow())
	if bytes.Contains([]byte(got), []byte("MCP(月)")) {
		t.Fatalf("Time 为 nil 时不应有 MCP(月) 行: %q", got)
	}
	lines := bytes.Split([]byte(got), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("应恰好 2 行, 实际 %d 行: %q", len(lines), got)
	}
}

// 用例 5: RenderJSON 结构与 limits 原样保留、缺 TIME_LIMIT 时显式 null
func TestRenderJSONStructure(t *testing.T) {
	out, err := RenderJSON(parseSampleQuota(t))
	if err != nil {
		t.Fatalf("RenderJSON 返回错误: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("RenderJSON 输出无法解析: %v\n%s", err, out)
	}
	if m["level"] != "lite" {
		t.Fatalf("level = %v, 期望 lite", m["level"])
	}
	tokensLimit, ok := m["tokensLimit"].(map[string]interface{})
	if !ok {
		t.Fatalf("tokensLimit 应为对象, 实际: %v", m["tokensLimit"])
	}
	if tokensLimit["percentage"] != float64(1) {
		t.Fatalf("tokensLimit.percentage = %v, 期望 1", tokensLimit["percentage"])
	}
	if tokensLimit["resetLocal"] != "2026-11-20 11:00:08" {
		t.Fatalf("tokensLimit.resetLocal = %v, 期望 2026-11-20 11:00:08", tokensLimit["resetLocal"])
	}
	if _, ok := tokensLimit["nextResetTime"].(float64); !ok {
		t.Fatalf("tokensLimit.nextResetTime 应为数字, 实际: %v", tokensLimit["nextResetTime"])
	}
	if _, ok := m["timeLimit"]; !ok || m["timeLimit"] == nil {
		t.Fatalf("timeLimit 不应为 null: %v", m["timeLimit"])
	}

	// limits 原样保留：压缩后与 fixture 原始字节一致
	var rawLimits json.RawMessage
	if err := json.Unmarshal(out, &struct {
		Limits *json.RawMessage `json:"limits"`
	}{Limits: &rawLimits}); err != nil {
		t.Fatalf("提取 limits 失败: %v", err)
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, rawLimits); err != nil {
		t.Fatalf("limits 不是合法 JSON: %v", err)
	}
	var wantBuf bytes.Buffer
	if err := json.Compact(&wantBuf, sampleLimitsRaw(t)); err != nil {
		t.Fatalf("fixture limits 不是合法 JSON: %v", err)
	}
	if !bytes.Equal(compacted.Bytes(), wantBuf.Bytes()) {
		t.Fatalf("limits 应原样保留\n获得: %s\n期望: %s", compacted.String(), wantBuf.String())
	}
}

// 用例 5 补充: 缺 TIME_LIMIT 的 fixture → timeLimit 显式 null
func TestRenderJSONNullTimeLimit(t *testing.T) {
	noTime := `{"code":200,"msg":"操作成功","success":true,"data":{"level":"lite","limits":[
{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":1,"nextResetTime":1795143608351}]}}`
	var outer struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(noTime), &outer); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	var data struct {
		Level  string `json:"level"`
		Limits []struct {
			Type        string `json:"type"`
			Percentage  int    `json:"percentage"`
			NextResetMs int64  `json:"nextResetTime"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(outer.Data, &data); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	qs := client.QuotaStatus{Level: data.Level, Raw: outer.Data}
	for _, item := range data.Limits {
		if item.Type == "TOKENS_LIMIT" {
			qs.Tokens = &client.TokenLimit{Percentage: item.Percentage, NextReset: time.UnixMilli(item.NextResetMs).In(renderCST)}
		}
	}

	out, err := RenderJSON(qs)
	if err != nil {
		t.Fatalf("RenderJSON 返回错误: %v", err)
	}
	// 显式 null：序列化文本中必须出现 "timeLimit":null
	if !bytes.Contains(out, []byte(`"timeLimit":null`)) {
		t.Fatalf("输出应含 \"timeLimit\":null, 实际: %s", out)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("RenderJSON 输出无法解析: %v", err)
	}
	if v, ok := m["timeLimit"]; !ok || v != nil {
		t.Fatalf("timeLimit 应为 null, 实际: %v", m["timeLimit"])
	}
}

// 防御: 空结构（Tokens/Time/Raw 均缺省）不应 panic，各限额行均为 null/省略
func TestRenderEmptyStatus(t *testing.T) {
	qs := client.QuotaStatus{}
	got := RenderText(qs, renderNow())
	want := "套餐: "
	if got != want {
		t.Fatalf("RenderText 不匹配\n获得: %q\n期望: %q", got, want)
	}
	out, err := RenderJSON(qs)
	if err != nil {
		t.Fatalf("RenderJSON 返回错误: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("RenderJSON 输出无法解析: %v", err)
	}
	if m["tokensLimit"] != nil {
		t.Fatalf("tokensLimit 应为 null: %v", m["tokensLimit"])
	}
	if !reflect.DeepEqual(m["timeLimit"], nil) {
		t.Fatalf("timeLimit 应为 null: %v", m["timeLimit"])
	}
}
