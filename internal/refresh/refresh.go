package refresh

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"kit-glm-refresh/internal/client"
)

// RunRefreshCommand 执行续期命令行。
// cmdLine 按空格切分（不经过 shell），以 timeout 作为截止时间运行；
// 超时或非零退出均返回 error，子进程的 stdout/stderr 直接丢弃。
func RunRefreshCommand(ctx context.Context, cmdLine string, timeout time.Duration) error {
	fields := strings.Fields(cmdLine)
	if len(fields) == 0 {
		return fmt.Errorf("续期命令为空，无法执行")
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, fields[0], fields[1:]...)
	if err := cmd.Run(); err != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("续期命令执行超时（%v）: %w", timeout, err)
		}
		return fmt.Errorf("续期命令执行失败: %w", err)
	}
	return nil
}

// 续期主循环常量。
const (
	verifyDelay       = 30 * time.Second // 触发后等待接口数据更新的验证延迟
	retryInterval     = 30 * time.Second // 重试触发默认间隔
	maxRetries        = 5                // 验证失败后的最大重试触发次数
	exhaustedCooldown = 60 * time.Second // 重试耗尽或查询失败后的冷却时长
	fireMargin        = 3 * time.Second  // 触发提前量：抵消本机时钟偏快，确保严格晚于到期时刻

	// FireTimeout 单次续期命令的执行超时（main 包调用 RunRefreshCommand 时使用）
	FireTimeout = 120 * time.Second

	// quietEndHour 夜间静默窗口结束时刻（本地时间 05:00），[00:00, 05:00) 内跳过触发
	quietEndHour = 5
)

// inQuietWindow 判断 t 是否落在夜间静默窗口 [本地 00:00, 05:00) 内。
func inQuietWindow(t time.Time) bool {
	return t.Hour() < quietEndHour
}

// quietWake 计算静默窗口的恢复时刻：t 当天（所在时区）的本地 05:00。
func quietWake(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, quietEndHour, 0, 0, 0, t.Location())
}

// LoopDeps 是续期主循环的全部外部依赖，测试可整体替换。
type LoopDeps struct {
	Query func(context.Context) (client.QuotaStatus, error)
	Fire  func(context.Context) error
	Sleep func(context.Context, time.Duration) error // ctx 取消时返回
	Now   func() time.Time
	Logf  func(string, ...any)

	// QuietHours 启用夜间静默窗口：触发时刻落在本地 [00:00, 05:00) 时跳过触发，
	// 一次性睡到 05:00 后回到循环开头。仅约束首次触发，验证/重试照常收尾。
	QuietHours bool
}

// RunLoop 常驻续期 GLM 的 5 小时用量窗口，不返回错误：任何单点失败都记日志后继续。
//
// 每轮：查询 TOKENS_LIMIT.nextResetTime，未到期则一次性睡到到期（不提前触发——
// 窗口内的请求计入旧窗口、无法续期）；触发后等 30s 重查验证，以 nextReset > fire 时刻
// 判定新窗口（刚点燃时接口可能仍返回旧的已过期 nextResetTime，属数据延迟，不算失败）；
// 验证失败每 30s 重试触发，上限 5 次，耗尽或查询失败睡 60s 冷却后回到循环开头。
func RunLoop(ctx context.Context, deps LoopDeps) {
	for {
		st, err := deps.Query(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			deps.Logf("查询配额失败，%v 后重试: %v", exhaustedCooldown, err)
			if sleepErr := deps.Sleep(ctx, exhaustedCooldown); sleepErr != nil {
				return
			}
			continue
		}

		// 未到期则一次性睡到 nextResetTime；fire 必须严格晚于到期时刻，
		// 额外加 fireMargin 到期后 3s，抵消本机时钟偏快导致的提前触发。
		if st.Tokens != nil && st.Tokens.NextReset.After(deps.Now()) {
			wait := st.Tokens.NextReset.Sub(deps.Now()) + fireMargin
			// 触发时刻（nextReset+margin）落在静默窗口内：跳过触发，睡到 05:00。
			if deps.QuietHours && inQuietWindow(st.Tokens.NextReset.Add(fireMargin)) {
				wake := quietWake(st.Tokens.NextReset.Add(fireMargin))
				deps.Logf("到期时刻 %s 落在夜间静默窗口（00:00–05:00）内，跳过触发，%v 后（05:00）恢复",
					st.Tokens.NextReset.Format("15:04:05"), wake.Sub(deps.Now()).Truncate(time.Second))
				if sleepErr := deps.Sleep(ctx, wake.Sub(deps.Now())); sleepErr != nil {
					return
				}
				continue
			}
			deps.Logf("5h 窗口未到期，%v 后触发续期", wait.Truncate(time.Second))
			if sleepErr := deps.Sleep(ctx, wait); sleepErr != nil {
				return
			}
		}

		// 到期/缺 TOKENS_LIMIT 时若当前处于静默窗口：兜底触发同样跳过，睡到 05:00。
		if deps.QuietHours && inQuietWindow(deps.Now()) &&
			(st.Tokens == nil || !st.Tokens.NextReset.After(deps.Now())) {
			wake := quietWake(deps.Now())
			deps.Logf("当前处于夜间静默窗口（00:00–05:00），跳过触发，%v 后 05:00 恢复",
				wake.Sub(deps.Now()).Truncate(time.Second))
			if sleepErr := deps.Sleep(ctx, wake.Sub(deps.Now())); sleepErr != nil {
				return
			}
			continue
		}

		if st.Tokens == nil {
			deps.Logf("响应缺少 TOKENS_LIMIT，无法判断窗口，直接触发")
		}
		fireTime := deps.Now()
		fireErr := deps.Fire(ctx)
		if fireErr != nil {
			deps.Logf("续期命令执行失败: %v", fireErr)
		} else {
			deps.Logf("已触发续期命令，等待 %v 后验证", verifyDelay)
		}

		// 验证规避接口数据延迟：先等再查，新窗口判定以 nextReset > fire 时刻为准。
		verified := false
		for attempt := 0; attempt <= maxRetries && !verified; attempt++ {
			delay := verifyDelay
			if attempt > 0 {
				// 重试触发天然晚于 nextResetTime（首次触发已过到期时刻）。
				fireTime = deps.Now()
				fireErr = deps.Fire(ctx)
				delay = retryInterval
				if fireErr != nil {
					deps.Logf("第 %d/%d 次重试触发失败: %v", attempt, maxRetries, fireErr)
				} else {
					deps.Logf("第 %d/%d 次重试触发，等待 %v 后验证", attempt, maxRetries, retryInterval)
				}
			}
			if sleepErr := deps.Sleep(ctx, delay); sleepErr != nil {
				return
			}
			st, err = deps.Query(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				deps.Logf("验证查询失败: %v", err)
				continue
			}
			if fireErr == nil && st.Tokens != nil && st.Tokens.NextReset.After(fireTime) {
				verified = true
				deps.Logf("续期验证通过，新窗口重置时间: %v",
					st.Tokens.NextReset.Format("2006-01-02 15:04:05"))
			} else if attempt < maxRetries {
				deps.Logf("续期验证未通过（第 %d/%d 次），%v 后重试", attempt+1, maxRetries+1, retryInterval)
			}
		}

		if !verified {
			deps.Logf("续期验证 %d 次重试仍未通过，%v 后进入下一轮", maxRetries, exhaustedCooldown)
			if sleepErr := deps.Sleep(ctx, exhaustedCooldown); sleepErr != nil {
				return
			}
		}
	}
}
