package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
	"unicode/utf8"
)

// NewHTTPClient 构造带 30s 超时的 HTTP 客户端；caCertFile 非空时将其追加为根 CA。
func NewHTTPClient(caCertFile string) (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}

	if caCertFile != "" {
		pem, err := os.ReadFile(caCertFile)
		if err != nil {
			return nil, fmt.Errorf("读取 CA 证书失败: %w", err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA 证书文件中未找到有效证书: %s", caCertFile)
		}
		log.Printf("已从 %s 追加 CA 证书", caCertFile)
	}

	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
	}, nil
}

// TokenLimit 表示 TOKENS_LIMIT 限额项
type TokenLimit struct {
	Percentage int
	NextReset  time.Time
}

// TimeLimit 表示 TIME_LIMIT 限额项
type TimeLimit struct {
	Percentage int
	NextReset  time.Time
}

// QuotaStatus 表示一次配额查询的结果。
// Tokens/Time 在响应缺少对应限额项时为 nil；Raw 保存 data 整体原样。
type QuotaStatus struct {
	Level  string
	Tokens *TokenLimit // 响应缺 TOKENS_LIMIT 时为 nil
	Time   *TimeLimit  // 缺 TIME_LIMIT 时为 nil
	Raw    json.RawMessage
}

// quotaLimitItem 对应 limits 数组中的单个限额项（宽松解析，未知字段忽略）
type quotaLimitItem struct {
	Type         string          `json:"type"`
	Percentage   int             `json:"percentage"`
	NextResetMs  int64           `json:"nextResetTime"`
	UsageDetails json.RawMessage `json:"usageDetails"`
}

// quotaResponse 对应接口响应外壳（宽松解析，未知字段忽略）
type quotaResponse struct {
	Code    int             `json:"code"`
	Msg     string          `json:"msg"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

// truncateBytes 按字节截断字符串到 max 字节以内，并回退到完整的 UTF-8 字符边界，
// 避免在多字节字符中间截断产生乱码
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// FetchQuota 请求监控接口并宽松解析配额信息。
// Authorization 头携带 key 原值（无 Bearer 前缀）；错误信息不含 key。
func FetchQuota(ctx context.Context, client *http.Client, monitorURL, apiKey string) (QuotaStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, monitorURL, nil)
	if err != nil {
		return QuotaStatus{}, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("Authorization", apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return QuotaStatus{}, fmt.Errorf("请求监控接口失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return QuotaStatus{}, fmt.Errorf("读取响应失败: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return QuotaStatus{}, fmt.Errorf("监控接口返回 HTTP %d，响应片段: %s",
			resp.StatusCode, truncateBytes(string(body), 200))
	}

	var qr quotaResponse
	if err := json.Unmarshal(body, &qr); err != nil {
		return QuotaStatus{}, fmt.Errorf("解析监控接口响应失败: %w", err)
	}
	if !qr.Success {
		return QuotaStatus{}, fmt.Errorf("监控接口返回错误码 %d", qr.Code)
	}

	var data struct {
		Level  string           `json:"level"`
		Limits []quotaLimitItem `json:"limits"`
	}
	if err := json.Unmarshal(qr.Data, &data); err != nil {
		return QuotaStatus{}, fmt.Errorf("解析监控接口 data 失败: %w", err)
	}

	qs := QuotaStatus{Level: data.Level, Raw: qr.Data}
	for _, item := range data.Limits {
		switch item.Type {
		case "TOKENS_LIMIT":
			qs.Tokens = &TokenLimit{
				Percentage: item.Percentage,
				NextReset:  time.UnixMilli(item.NextResetMs),
			}
		case "TIME_LIMIT":
			qs.Time = &TimeLimit{
				Percentage: item.Percentage,
				NextReset:  time.UnixMilli(item.NextResetMs),
			}
		}
	}
	return qs, nil
}
