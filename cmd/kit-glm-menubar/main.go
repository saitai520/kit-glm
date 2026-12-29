//go:build darwin

// macOS 菜单栏显示 GLM 用量百分比，定时查询自动更新。
// 完全复用 internal/config 与 internal/client，不改动任何既有代码；
// 通过 cgo 调 AppKit 创建 NSStatusItem，仅 darwin 可构建。
// 刷新间隔由 GLM_MENU_INTERVAL 配置（正整数分钟，默认 1）。
package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation -framework AppKit
#import <AppKit/AppKit.h>
#import <stdlib.h>

static NSStatusItem *gStatusItem = nil;

// menuBarStart 创建状态栏项和菜单（仅含退出项），必须在主线程、menuBarRun 之前调用
static void menuBarStart(const char *initialTitle) {
    [NSApplication sharedApplication];
    [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];

    gStatusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];

    NSMenu *menu = [[NSMenu alloc] init];
    NSMenuItem *quit = [[NSMenuItem alloc] initWithTitle:@"退出"
                                                 action:@selector(terminate:)
                                          keyEquivalent:@"q"];
    quit.target = NSApp;
    [menu addItem:quit];
    gStatusItem.menu = menu;

    gStatusItem.button.title = [NSString stringWithUTF8String:initialTitle];
}

// menuBarSetTitle 更新标题与悬浮提示；UI 只能主线程改，dispatch 到主队列后任意线程可安全调用
static void menuBarSetTitle(const char *title, const char *tooltip) {
    NSString *t = [NSString stringWithUTF8String:title];
    NSString *tip = [NSString stringWithUTF8String:tooltip];
    dispatch_async(dispatch_get_main_queue(), ^{
        gStatusItem.button.title = t;
        gStatusItem.button.toolTip = tip;
    });
}

static void menuBarRun(void) {
    [NSApp run];
}

// menuBarStop 移除状态栏项并退出应用；进程被终止时若不移除，菜单栏图标会残留。
// 任意线程可调用，内部 dispatch 到主线程执行。
static void menuBarStop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gStatusItem != nil) {
            [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
            gStatusItem = nil;
        }
        [NSApp terminate:nil];
    });
}
*/
import "C"

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"kit-glm-refresh/internal/client"
	"kit-glm-refresh/internal/config"
	"kit-glm-refresh/internal/refresh"
)

// parseIntervalMinutes 解析 GLM_MENU_INTERVAL（正整数分钟）；空值返回默认 1 分钟
func parseIntervalMinutes(v string) (time.Duration, error) {
	if v == "" {
		return time.Minute, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("GLM_MENU_INTERVAL 需为正整数分钟（如 1 或 3），当前值: %q", v)
	}
	return time.Duration(n) * time.Minute, nil
}

// menuTitle 把配额结果压成菜单栏短标题 + 悬浮提示（含重置时间）
func menuTitle(st client.QuotaStatus) (title, tip string) {
	title = "GLM ?"
	tip = st.Level
	if st.Tokens != nil {
		title = fmt.Sprintf("GLM %d%%", st.Tokens.Percentage)
		tip += fmt.Sprintf("\n5h 重置: %s", st.Tokens.NextReset.Format("2006-01-02 15:04:05"))
	}
	if st.Time != nil {
		tip += fmt.Sprintf("\nMCP 重置: %s", st.Time.NextReset.Format("2006-01-02 15:04:05"))
	}
	return title, tip
}

// cstr 转换 Go 字符串；ObjC 侧 stringWithUTF8String 立即拷贝，返回后即可释放
func cstr(s string) *C.char {
	c := C.CString(s)
	return c
}

func setTitle(title, tip string) {
	ct, ct2 := cstr(title), cstr(tip)
	defer func() {
		C.free(unsafe.Pointer(ct))
		C.free(unsafe.Pointer(ct2))
	}()
	C.menuBarSetTitle(ct, ct2)
}

func main() {
	// AppKit 要求所有 UI 调用都在进程主线程；显式钉住主 goroutine 所在线程
	runtime.LockOSThread()

	interval, err := parseIntervalMinutes(os.Getenv("GLM_MENU_INTERVAL"))
	if err != nil {
		log.Printf("配置错误: %v", err)
		os.Exit(2)
	}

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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 内嵌续期循环：与 kit-glm-refresh -refresh 相同的到点触发逻辑，
	// 5h 窗口到期自动执行续期命令（GLM_REFRESH_COMMAND），验证失败有界重试
	go refresh.RunLoop(ctx, refresh.LoopDeps{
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

		// menubar 无 CLI flag，夜间静默窗口固定启用：00:00–05:00 跳过续期触发，睡到 05:00 恢复
		QuietHours: true,
	})

	log.Printf("菜单栏模式已启动（含 5h 窗口自动续期），刷新间隔: %v，续期命令: %s", interval, cfg.RefreshCmd)

	fetch := func() {
		st, err := client.FetchQuota(ctx, httpClient, cfg.MonitorURL, cfg.APIKey)
		if err != nil {
			log.Printf("查询失败: %v", err)
			setTitle("GLM ?", err.Error())
			return
		}
		title, tip := menuTitle(st)
		setTitle(title, tip)
	}

	C.menuBarStart(cstr("GLM …"))

	// 先查一次立刻显示，之后按配置间隔刷新；查询失败只更新标题，进程不退出
	go func() {
		fetch()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				// 收到 SIGINT/SIGTERM：移除图标并让 AppKit 退出，否则进程滞留、图标残留
				C.menuBarStop()
				return
			case <-t.C:
				fetch()
			}
		}
	}()

	C.menuBarRun()
}
