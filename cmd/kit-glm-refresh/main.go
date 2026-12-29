package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	// 内嵌时区数据库：distroless 基础镜像无 /usr/share/zoneinfo，
	// 不内嵌则 TZ=Asia/Shanghai 会静默回退 UTC，本地时间显示错误。
	_ "time/tzdata"

	"kit-glm-refresh/internal/client"
	"kit-glm-refresh/internal/config"
	"kit-glm-refresh/internal/output"
	"kit-glm-refresh/internal/refresh"
)

// runOnce 执行单次配额查询并返回进程退出码：
// 成功 0；配置错误（LoadConfig 失败）2；请求错误（FetchQuota 失败）1。
// jsonMode 为 true 时成功输出 JSON，失败输出 {"error":"..."} 单行 JSON 到 stderr。
func runOnce(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer, jsonMode bool) int {
	cfg, err := config.LoadConfig(getenv)
	if err != nil {
		if jsonMode {
			writeJSONError(stderr, err.Error())
		} else {
			fmt.Fprintf(stderr, "配置错误: %v\n", err)
		}
		return 2
	}

	httpClient, err := client.NewHTTPClient(getenv("GLM_CA_CERT_FILE"))
	if err != nil {
		if jsonMode {
			writeJSONError(stderr, err.Error())
		} else {
			fmt.Fprintf(stderr, "初始化 HTTP 客户端失败: %v\n", err)
		}
		return 2
	}

	status, err := client.FetchQuota(ctx, httpClient, cfg.MonitorURL, cfg.APIKey)
	if err != nil {
		if jsonMode {
			writeJSONError(stderr, err.Error())
		} else {
			fmt.Fprintf(stderr, "查询失败: %v\n", err)
		}
		return 1
	}

	if jsonMode {
		data, err := output.RenderJSON(status)
		if err != nil {
			writeJSONError(stderr, err.Error())
			return 1
		}
		fmt.Fprintln(stdout, string(data))
		return 0
	}

	fmt.Fprintln(stdout, output.RenderText(status, time.Now()))
	return 0
}

// runRefresh 进入续期常驻模式：加载配置后构造全部非 nil 的循环依赖并运行 RunLoop，
// 直到收到 SIGINT/SIGTERM（ctx 取消）才返回。
// quietHours 启用夜间静默窗口（本地 00:00–05:00 跳过触发，睡到 05:00 恢复）。
func runRefresh(ctx context.Context, quietHours bool) {
	cfg, err := config.LoadConfig(os.Getenv)
	if err != nil {
		log.Printf("配置错误: %v", err)
		os.Exit(2)
	}

	httpClient, err := client.NewHTTPClient(os.Getenv("GLM_CA_CERT_FILE"))
	if err != nil {
		log.Printf("初始化 HTTP 客户端失败: %v", err)
		os.Exit(2)
	}

	log.Printf("续期模式已启动，刷新命令: %s", cfg.RefreshCmd)

	refresh.RunLoop(ctx, refresh.LoopDeps{
		Query: func(ctx context.Context) (client.QuotaStatus, error) {
			return client.FetchQuota(ctx, httpClient, cfg.MonitorURL, cfg.APIKey)
		},
		Fire: func(ctx context.Context) error {
			return refresh.RunRefreshCommand(ctx, cfg.RefreshCmd, refresh.FireTimeout)
		},
		Sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
		Now:  time.Now,
		Logf: log.Printf,

		QuietHours: quietHours,
	})
}

// writeJSONError 输出单行合法 JSON 错误对象到 w
func writeJSONError(w io.Writer, msg string) {
	data, err := json.Marshal(map[string]string{"error": msg})
	if err != nil {
		// 兜底：错误信息无法序列化时输出固定占位
		data = []byte(`{"error":"内部错误"}`)
	}
	fmt.Fprintln(w, string(data))
}

func main() {
	refreshMode := flag.Bool("refresh", false, "进入自动续期模式（常驻，按 5h 窗口自动触发续期命令）")
	jsonMode := flag.Bool("json", false, "以 JSON 格式输出查询结果")
	quietHours := flag.Bool("quiet-hours", false, "启用夜间静默窗口：本地 00:00–05:00 跳过续期触发，睡到 05:00 恢复（仅 -refresh 模式生效）")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *refreshMode {
		// --json 在续期模式下无意义，忽略
		runRefresh(ctx, *quietHours)
		return
	}

	os.Exit(runOnce(ctx, os.Getenv, os.Stdout, os.Stderr, *jsonMode))
}
