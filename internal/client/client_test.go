package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// monitorUsagePath 监控接口路径，与 LoadConfig 推导所用路径一致（测试内副本）
const monitorUsagePath = "/api/monitor/usage/quota/limit"

// sampleQuotaJSON 实测接口样本，含全部字段
const sampleQuotaJSON = `{"code":200,"msg":"操作成功","success":true,"data":{"level":"lite","limits":[
{"type":"TIME_LIMIT","unit":5,"number":1,"usage":100,"currentValue":6,"remaining":94,"percentage":6,"nextResetTime":1797399182982,"usageDetails":[{"modelCode":"search-prime","usage":3}]},
{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":1,"nextResetTime":1795143608351}]}}`

// newQuotaTestServer 启动一个返回 quota JSON 的测试服务器，
// 返回的函数用于读取最近一次收到的请求
func newQuotaTestServer(t *testing.T, status int, body string) (*httptest.Server, func() *http.Request) {
	t.Helper()
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, func() *http.Request { return got }
}

// 用例 1: 完整 fixture → 解析出各字段
func TestFetchQuotaParsesFixture(t *testing.T) {
	srv, _ := newQuotaTestServer(t, http.StatusOK, sampleQuotaJSON)

	qs, err := FetchQuota(context.Background(), srv.Client(), srv.URL, "test-key")
	if err != nil {
		t.Fatalf("FetchQuota 返回错误: %v", err)
	}
	if qs.Level != "lite" {
		t.Fatalf("Level = %q, 期望 %q", qs.Level, "lite")
	}
	if qs.Tokens == nil {
		t.Fatal("Tokens 不应为 nil")
	}
	if qs.Tokens.Percentage != 1 {
		t.Fatalf("Tokens.Percentage = %d, 期望 1", qs.Tokens.Percentage)
	}
	if !qs.Tokens.NextReset.Equal(time.UnixMilli(1795143608351)) {
		t.Fatalf("Tokens.NextReset = %v, 期望 time.UnixMilli(1795143608351)", qs.Tokens.NextReset)
	}
	if qs.Time == nil {
		t.Fatal("Time 不应为 nil")
	}
	if qs.Time.Percentage != 6 {
		t.Fatalf("Time.Percentage = %d, 期望 6", qs.Time.Percentage)
	}
	if !strings.Contains(string(qs.Raw), `"usageDetails"`) {
		t.Fatalf("Raw 应原样包含 usageDetails, 实际: %s", string(qs.Raw))
	}
}

// 用例 2: 请求路径与 Authorization 头（key 原值，无 Bearer 前缀）
func TestFetchQuotaRequestHeaders(t *testing.T) {
	srv, got := newQuotaTestServer(t, http.StatusOK, sampleQuotaJSON)

	// 与真实用法一致：monitorURL 以监控路径结尾
	if _, err := FetchQuota(context.Background(), srv.Client(), srv.URL+monitorUsagePath, "test-key"); err != nil {
		t.Fatalf("FetchQuota 返回错误: %v", err)
	}
	if got().URL.Path != monitorUsagePath {
		t.Fatalf("请求路径 = %q, 期望 %q", got().URL.Path, monitorUsagePath)
	}
	if auth := got().Header.Get("Authorization"); auth != "test-key" {
		t.Fatalf("Authorization = %q, 期望 key 原值 %q（无 Bearer 前缀）", auth, "test-key")
	}
	if ct := got().Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, 期望 %q", ct, "application/json")
	}
}

// 用例 3: HTTP 200 但 success=false → error 且错误信息含 code
func TestFetchQuotaBusinessError(t *testing.T) {
	srv, _ := newQuotaTestServer(t, http.StatusOK, `{"code":1001,"msg":"无权限","success":false}`)

	_, err := FetchQuota(context.Background(), srv.Client(), srv.URL, "test-key")
	if err == nil {
		t.Fatal("success=false 时应返回 error，实际为 nil")
	}
	if !strings.Contains(err.Error(), "1001") {
		t.Fatalf("错误信息应包含 code 1001: %v", err)
	}
	if strings.Contains(err.Error(), "test-key") {
		t.Fatalf("错误信息不应包含 key: %v", err)
	}
}

// 用例 4: HTTP 401 → error，含状态码与截断响应片段（≤200 字节）
func TestFetchQuotaHTTPUnauthorized(t *testing.T) {
	longBody := strings.Repeat("x", 500)
	srv, _ := newQuotaTestServer(t, http.StatusUnauthorized, longBody)

	_, err := FetchQuota(context.Background(), srv.Client(), srv.URL, "test-key")
	if err == nil {
		t.Fatal("HTTP 401 时应返回 error，实际为 nil")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误信息应包含状态码 401: %v", err)
	}
	// 错误信息中嵌入的响应片段不超过 200 字节
	if !strings.Contains(err.Error(), strings.Repeat("x", 100)) {
		t.Fatalf("错误信息应包含响应体片段: %v", err)
	}
	if len(err.Error()) > 300 {
		t.Fatalf("错误信息过长（响应片段应被截断到 ≤200 字节）: 长度 %d", len(err.Error()))
	}
	if strings.Contains(err.Error(), "test-key") {
		t.Fatalf("错误信息不应包含 key: %v", err)
	}
}

// 用例 4 补充: 多字节（中文）响应体也必须按字节截断到 ≤200 字节
func TestFetchQuotaErrorSnippetByteCap(t *testing.T) {
	// 约 1000 字节的中文正文（"操" 占 3 字节）
	body := strings.Repeat("操", 334)
	srv, _ := newQuotaTestServer(t, http.StatusUnauthorized, body)

	_, err := FetchQuota(context.Background(), srv.Client(), srv.URL, "test-key")
	if err == nil {
		t.Fatal("HTTP 401 时应返回 error，实际为 nil")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误信息应包含状态码 401: %v", err)
	}
	// 响应片段按字节计：完整 "操" 字符个数 × 3 字节 ≤ 200
	n := strings.Count(err.Error(), "操")
	if n*3 > 200 {
		t.Fatalf("响应片段按 rune 截断而非字节: %d 个汉字 = %d 字节, 超过 200 字节上限", n, n*3)
	}
	// 错误信息整体长度应有界（前缀文本 + ≤200 字节片段）
	if len(err.Error()) > 200+100 {
		t.Fatalf("错误信息过长: 长度 %d 字节", len(err.Error()))
	}
	if strings.Contains(err.Error(), "test-key") {
		t.Fatalf("错误信息不应包含 key: %v", err)
	}
}

// 用例 5: 缺 TOKENS_LIMIT → Tokens 为 nil，Time 非 nil，无 panic
func TestFetchQuotaMissingTokensLimit(t *testing.T) {
	body := `{"code":200,"msg":"操作成功","success":true,"data":{"level":"pro","limits":[
{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":6,"nextResetTime":1797399182982}]}}`
	srv, _ := newQuotaTestServer(t, http.StatusOK, body)

	qs, err := FetchQuota(context.Background(), srv.Client(), srv.URL, "test-key")
	if err != nil {
		t.Fatalf("FetchQuota 返回错误: %v", err)
	}
	if qs.Tokens != nil {
		t.Fatalf("缺 TOKENS_LIMIT 时 Tokens 应为 nil, 实际: %+v", qs.Tokens)
	}
	if qs.Time == nil {
		t.Fatal("Time 不应为 nil")
	}
	if qs.Level != "pro" {
		t.Fatalf("Level = %q, 期望 %q", qs.Level, "pro")
	}
}
