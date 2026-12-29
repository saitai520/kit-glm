package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sampleQuotaJSON 实测接口样本（与 internal/client/client_test.go 保持一致）
const sampleQuotaJSON = `{"code":200,"msg":"操作成功","success":true,"data":{"level":"lite","limits":[
{"type":"TIME_LIMIT","unit":5,"number":1,"usage":100,"currentValue":6,"remaining":94,"percentage":6,"nextResetTime":1797399182982,"usageDetails":[{"modelCode":"search-prime","usage":3}]},
{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":1,"nextResetTime":1795143608351}]}}`

// newMainTestServer 启动一个返回固定 fixture 的测试服务器
func newMainTestServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// 用例 1: server 返回 fixture → runOnce(jsonMode=false) 返回 0，stdout 含 "5h 用量"
func TestRunOnceTextSuccess(t *testing.T) {
	srv := newMainTestServer(t, http.StatusOK, sampleQuotaJSON)

	var stdout, stderr strings.Builder
	getenv := func(key string) string {
		if key == "ZHIPU_API_KEY" {
			return "test-key-123"
		}
		if key == "ZHIPU_BASE_URL" {
			return srv.URL
		}
		return ""
	}

	code := runOnce(context.Background(), getenv, &stdout, &stderr, false)
	if code != 0 {
		t.Fatalf("成功查询退出码应为 0, 实际: %d, stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "5h 用量") {
		t.Fatalf("stdout 应包含 5h 用量, 实际: %q", stdout.String())
	}
	if stderr.String() != "" {
		t.Fatalf("成功时 stderr 应为空, 实际: %q", stderr.String())
	}
}

// 用例 2: jsonMode=true → stdout 可被 json.Unmarshal 解析
func TestRunOnceJSONSuccess(t *testing.T) {
	srv := newMainTestServer(t, http.StatusOK, sampleQuotaJSON)

	var stdout, stderr strings.Builder
	getenv := func(key string) string {
		if key == "ZHIPU_API_KEY" {
			return "test-key-123"
		}
		if key == "ZHIPU_BASE_URL" {
			return srv.URL
		}
		return ""
	}

	code := runOnce(context.Background(), getenv, &stdout, &stderr, true)
	if code != 0 {
		t.Fatalf("成功查询退出码应为 0, 实际: %d, stderr: %s", code, stderr.String())
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
		t.Fatalf("stdout 应为合法 JSON: %v, 实际: %q", err, stdout.String())
	}
}

// 用例 3: 缺 key → 返回 2，stderr 非空，stdout 为空
func TestRunOnceMissingKey(t *testing.T) {
	var stdout, stderr strings.Builder
	getenv := func(key string) string {
		if key == "ZHIPU_BASE_URL" {
			return "http://127.0.0.1:1"
		}
		return "" // ZHIPU_API_KEY 未设置
	}

	code := runOnce(context.Background(), getenv, &stdout, &stderr, false)
	if code != 2 {
		t.Fatalf("缺 key 退出码应为 2, 实际: %d", code)
	}
	if stderr.String() == "" {
		t.Fatal("缺 key 时 stderr 应非空")
	}
	if stdout.String() != "" {
		t.Fatalf("缺 key 时 stdout 应为空, 实际: %q", stdout.String())
	}
}

// 用例 4: server 返回 401 → 返回 1，且 stdout+stderr 拼接后不包含 key 子串
func TestRunOnceHTTP401HidesKey(t *testing.T) {
	key := "sk-secret-key-abc123xyz"
	srv := newMainTestServer(t, http.StatusUnauthorized, `{"error":"unauthorized"}`)

	var stdout, stderr strings.Builder
	getenv := func(k string) string {
		if k == "ZHIPU_API_KEY" {
			return key
		}
		if k == "ZHIPU_BASE_URL" {
			return srv.URL
		}
		return ""
	}

	code := runOnce(context.Background(), getenv, &stdout, &stderr, false)
	if code != 1 {
		t.Fatalf("401 请求错误退出码应为 1, 实际: %d", code)
	}
	combined := stdout.String() + stderr.String()
	if strings.Contains(combined, key) {
		t.Fatalf("输出中不应包含 key 子串: %q", combined)
	}
}

// 用例 5: server 连接拒绝（关闭 server）→ 返回 1
func TestRunOnceConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // 先取 URL 再关闭，制造连接拒绝

	var stdout, stderr strings.Builder
	getenv := func(k string) string {
		if k == "ZHIPU_API_KEY" {
			return "test-key-123"
		}
		if k == "ZHIPU_BASE_URL" {
			return url
		}
		return ""
	}

	code := runOnce(context.Background(), getenv, &stdout, &stderr, false)
	if code != 1 {
		t.Fatalf("连接拒绝退出码应为 1, 实际: %d", code)
	}
}
