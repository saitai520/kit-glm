package refresh

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"kit-glm-refresh/internal/client"
)

func TestRunRefreshCommandEchoSuccess(t *testing.T) {
	err := RunRefreshCommand(context.Background(), "echo hi", 5*time.Second)
	if err != nil {
		t.Fatalf("echo hi 应成功执行，实际返回错误: %v", err)
	}
}

func TestRunRefreshCommandNonZeroExit(t *testing.T) {
	err := RunRefreshCommand(context.Background(), "false", 5*time.Second)
	if err == nil {
		t.Fatal("false 非零退出时应返回 error，实际为 nil")
	}
	if !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("错误信息应包含退出码 exit status 1: %v", err)
	}
}

func TestRunRefreshCommandTimeout(t *testing.T) {
	start := time.Now()
	err := RunRefreshCommand(context.Background(), "sleep 5", 100*time.Millisecond)
	if err == nil {
		t.Fatal("超时应返回 error，实际为 nil")
	}
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("超时未生效，实际耗时 %v（应在 100ms 左右返回）", elapsed)
	}
}

func TestRunRefreshCommandNotFound(t *testing.T) {
	err := RunRefreshCommand(context.Background(), "/no/such/bin", 5*time.Second)
	if err == nil {
		t.Fatal("命令不存在时应返回 error，实际为 nil")
	}
}

// ---- 续期主循环（RunLoop）测试 ----

// loopQueryStep 描述一次脚本化的 Query 结果；func 形式支持引用 fake 的运行时状态
// （如 fire 时刻）来构造“新窗口”结果。
type loopQueryStep func(*loopFake) (client.QuotaStatus, error)

// loopFake 是 RunLoop 依赖的全部假实现：脚本化 Query、记录 Fire/Sleep/日志，
// 可在指定序号的 Sleep 处或指定时长处返回错误以终止循环。
type loopFake struct {
	now time.Time

	queryScript []loopQueryStep // 超出长度时重复最后一个
	queryIdx    int
	queryCount  int

	fires      int
	fireErrors int // 返回错误的 Fire 次数

	fireErrNext error // 置位后下一次 Fire 返回该错误
	lastFire    time.Time

	sleeps       []time.Duration
	sleepStopIdx map[int]error           // 第 N 次 Sleep（0 起）返回该错误
	sleepStopDur map[time.Duration]error // 出现该时长时 Sleep 返回该错误

	logs []string
}

// 固定的“现在”，各用例可在脚本里基于它推导时间点。
var loopNow = time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local)

func newLoopFake() *loopFake {
	return &loopFake{
		now:          loopNow,
		sleepStopIdx: map[int]error{},
		sleepStopDur: map[time.Duration]error{},
	}
}

func (f *loopFake) deps() LoopDeps {
	return LoopDeps{
		Query: f.doQuery,
		Fire:  f.doFire,
		Sleep: f.doSleep,
		Now:   func() time.Time { return f.now },
		Logf: func(format string, args ...any) {
			f.logs = append(f.logs, fmt.Sprintf(format, args...))
		},
	}
}

func (f *loopFake) doQuery(_ context.Context) (client.QuotaStatus, error) {
	f.queryCount++
	if len(f.queryScript) == 0 {
		return client.QuotaStatus{}, nil
	}
	step := f.queryScript[f.queryIdx]
	if f.queryIdx < len(f.queryScript)-1 {
		f.queryIdx++
	}
	return step(f)
}

func (f *loopFake) doFire(_ context.Context) error {
	f.fires++
	f.lastFire = f.now
	if f.fireErrNext != nil {
		err := f.fireErrNext
		f.fireErrNext = nil
		f.fireErrors++
		return err
	}
	return nil
}

func (f *loopFake) doSleep(_ context.Context, d time.Duration) error {
	f.sleeps = append(f.sleeps, d)
	if err, ok := f.sleepStopIdx[len(f.sleeps)-1]; ok {
		return err
	}
	if err, ok := f.sleepStopDur[d]; ok {
		return err
	}
	return nil
}

func (f *loopFake) hasLog(substr string) bool {
	for _, l := range f.logs {
		if strings.Contains(l, substr) {
			return true
		}
	}
	return false
}

func tokensAt(t time.Time) *client.TokenLimit { return &client.TokenLimit{NextReset: t} }

// expired 旧窗口已过期（nextReset = now - 1h）。
func expired() loopQueryStep {
	return func(*loopFake) (client.QuotaStatus, error) {
		return client.QuotaStatus{Tokens: tokensAt(loopNow.Add(-time.Hour))}, nil
	}
}

// newWindow 续期成功：新窗口 nextReset = fire 时刻 + 5h。
func newWindow() loopQueryStep {
	return func(f *loopFake) (client.QuotaStatus, error) {
		return client.QuotaStatus{Tokens: tokensAt(f.lastFire.Add(5 * time.Hour))}, nil
	}
}

func TestRunLoopWaitsForFutureThenFires(t *testing.T) {
	f := newLoopFake()
	// 第 3 次查询（下一轮循环）返回未来窗口 → 长睡眠处终止。
	f.queryScript = []loopQueryStep{
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(loopNow.Add(time.Hour))}, nil
		},
		newWindow(),
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(loopNow.Add(2 * time.Hour))}, nil
		},
	}
	f.sleepStopIdx[2] = context.Canceled // 第 3 次 Sleep（下一轮等待）终止循环

	RunLoop(context.Background(), f.deps())

	if f.fires != 1 {
		t.Fatalf("应恰好触发 1 次，实际 %d 次", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != time.Hour+fireMargin {
		t.Fatalf("首个 Sleep 应为等到 nextReset 的 1h 长睡眠加 %v 提前量，实际 %v", fireMargin, f.sleeps)
	}
	if f.queryCount != 3 {
		t.Fatalf("应进入下一轮循环（第 3 次查询），实际查询 %d 次", f.queryCount)
	}
}

func TestRunLoopExpiredFiresImmediately(t *testing.T) {
	f := newLoopFake()
	// 第 3 次查询返回错误 → 下一轮走 60s 冷却，在冷却睡眠处终止循环。
	f.queryScript = []loopQueryStep{
		expired(),
		newWindow(),
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{}, errors.New("接口不可达")
		},
	}
	f.sleepStopDur[exhaustedCooldown] = context.Canceled

	RunLoop(context.Background(), f.deps())

	if f.fires != 1 {
		t.Fatalf("过期窗口应立即触发，应恰好 1 次 Fire，实际 %d 次", f.fires)
	}
	// 首个 Sleep 是触发后的 30s 验证延迟，而非「等到 nextTime」的长睡眠。
	if f.sleeps[0] != verifyDelay {
		t.Fatalf("过期窗口应立即触发，首个 Sleep 应为 30s 验证延迟，实际 Sleep 序列 %v", f.sleeps)
	}
}

func TestRunLoopVerifyPassesNoRetry(t *testing.T) {
	f := newLoopFake()
	f.queryScript = []loopQueryStep{expired(), newWindow()}
	f.sleepStopIdx[1] = context.Canceled // 首次验证 Sleep 后、进入下一轮前终止

	RunLoop(context.Background(), f.deps())

	if f.fires != 1 {
		t.Fatalf("验证通过时不应重试，应恰好 1 次 Fire，实际 %d 次", f.fires)
	}
	if !f.hasLog("续期验证通过") {
		t.Fatalf("日志应包含成功标记，实际日志: %v", f.logs)
	}
}

func TestRunLoopAPILagRetriesOnce(t *testing.T) {
	f := newLoopFake()
	// 首次重查仍返回旧（已过期）nextReset —— 接口延迟；第二次重查才出现新窗口。
	old := client.QuotaStatus{Tokens: tokensAt(loopNow.Add(-time.Hour))}
	f.queryScript = []loopQueryStep{
		expired(),
		func(*loopFake) (client.QuotaStatus, error) { return old, nil },
		newWindow(),
	}
	f.sleepStopIdx[2] = context.Canceled // 第二次验证 Sleep 后终止

	RunLoop(context.Background(), f.deps())

	if f.fires != 2 {
		t.Fatalf("接口延迟应恰好重试 1 次（共 2 次 Fire），实际 %d 次", f.fires)
	}
	if !f.hasLog("续期验证通过") {
		t.Fatalf("重试后应验证通过，实际日志: %v", f.logs)
	}
}

func TestRunLoopRetriesExhaustedKeepsRunning(t *testing.T) {
	f := newLoopFake()
	f.queryScript = []loopQueryStep{expired()} // 始终返回旧 nextReset
	// 耗尽后 60s 冷却睡眠处终止循环。
	f.sleepStopDur[exhaustedCooldown] = context.Canceled

	RunLoop(context.Background(), f.deps())

	if f.fires != 1+maxRetries {
		t.Fatalf("应共触发 1+%d=%d 次后耗尽，实际 %d 次", maxRetries, 1+maxRetries, f.fires)
	}
	// 6 次验证 Sleep（各 30s）+ 1 次 60s 耗尽冷却。
	if len(f.sleeps) != maxRetries+2 {
		t.Fatalf("应有 %d 次 30s 验证睡眠 + 1 次 60s 冷却，实际 %v", maxRetries+1, f.sleeps)
	}
	for i, d := range f.sleeps[:maxRetries+1] {
		if d != verifyDelay {
			t.Fatalf("第 %d 次睡眠应为 30s 验证延迟，实际 %v", i, d)
		}
	}
	if last := f.sleeps[len(f.sleeps)-1]; last != exhaustedCooldown {
		t.Fatalf("耗尽后应有 60s 冷却睡眠，实际最后一次为 %v", last)
	}
	if !f.hasLog("仍未通过") {
		t.Fatalf("日志应包含耗尽标记，实际日志: %v", f.logs)
	}
}

func TestRunLoopCtxCancelDuringSleepReturns(t *testing.T) {
	f := newLoopFake()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 首次查询返回未来窗口 → 循环停在对 nextResetTime 的长等待 Sleep 上；
	// 模拟 Sleep 期间 ctx 被取消：Sleep 返回 ctx 错误。
	f.queryScript = []loopQueryStep{
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(loopNow.Add(time.Hour))}, nil
		},
	}
	f.sleepStopIdx[0] = context.Canceled

	RunLoop(ctx, f.deps())

	if f.fires != 0 {
		t.Fatalf("取消发生在等待睡眠中，不应有 Fire，实际 %d 次", f.fires)
	}
	if len(f.sleeps) != 1 {
		t.Fatalf("取消后 RunLoop 应立即返回，实际 Sleep 序列 %v", f.sleeps)
	}
}

func TestRunLoopInitialFireFailureRetriesAndVerifies(t *testing.T) {
	f := newLoopFake()
	// 首次 Fire 失败，后续成功；首次验证重查仍返回旧（已过期）nextReset，
	// 第二次触发后的重查返回新窗口。
	f.fireErrNext = errors.New("首次触发失败")
	old := client.QuotaStatus{Tokens: tokensAt(loopNow.Add(-time.Hour))}
	f.queryScript = []loopQueryStep{
		expired(), // 初始轮：Fire 失败
		func(*loopFake) (client.QuotaStatus, error) { return old, nil }, // 验证未通过
		newWindow(), // 重试触发后验证通过
	}
	f.sleepStopIdx[2] = context.Canceled // 验证通过后下一轮长等待睡眠处终止

	RunLoop(context.Background(), f.deps())

	if f.fires != 2 {
		t.Fatalf("首次触发失败应恰好重试 1 次（共 2 次 Fire），实际 %d 次", f.fires)
	}
	if f.fireErrors != 1 {
		t.Fatalf("应恰好 1 次 Fire 失败，实际 %d 次", f.fireErrors)
	}
	if len(f.sleeps) != 3 {
		t.Fatalf("应有 2 次验证睡眠 + 1 次下一轮长等待，不应出现冷却睡眠，实际 %v", f.sleeps)
	}
	for _, d := range f.sleeps[:2] {
		if d != verifyDelay && d != retryInterval {
			t.Fatalf("前两次睡眠应为 30s 验证延迟，实际 Sleep 序列 %v", f.sleeps)
		}
	}
	for _, d := range f.sleeps {
		if d == exhaustedCooldown {
			t.Fatalf("首次触发失败重试成功不应睡冷却时长，实际 Sleep 序列 %v", f.sleeps)
		}
	}
	if !f.hasLog("续期验证通过") {
		t.Fatalf("重试后应验证通过，实际日志: %v", f.logs)
	}
	if f.queryCount != 4 {
		t.Fatalf("验证通过后循环应继续（第 4 次查询），实际查询 %d 次", f.queryCount)
	}
}

// ---- 夜间静默窗口（QuietHours）测试 ----

// quietNow 固定在静默窗口内的“现在”：本地 02:00。
var quietNow = time.Date(2026, 11, 21, 2, 0, 0, 0, time.Local)

func TestRunLoopQuietHoursExpiredSleepsToWindowEnd(t *testing.T) {
	f := newLoopFake()
	f.now = quietNow
	// 静默窗口内窗口已过期：不触发、不验证，一次性睡到 05:00。
	f.queryScript = []loopQueryStep{
		func(f *loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(f.now.Add(-time.Hour))}, nil
		},
	}
	f.sleepStopIdx[0] = context.Canceled // 睡到 05:00 的长睡眠处终止
	d := f.deps()
	d.QuietHours = true

	RunLoop(context.Background(), d)

	if f.fires != 0 {
		t.Fatalf("静默窗口内不应触发，实际 %d 次 Fire", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != 3*time.Hour {
		t.Fatalf("应一次性睡到 05:00（02:00 起为 3h），实际 Sleep 序列 %v", f.sleeps)
	}
	if !f.hasLog("静默窗口") {
		t.Fatalf("日志应记录静默窗口跳过，实际日志: %v", f.logs)
	}
}

func TestRunLoopQuietHoursFutureResetInsideWindowSleepsThrough(t *testing.T) {
	f := newLoopFake()
	f.now = quietNow
	// nextReset 04:00 在窗口内，触发时刻 04:00:03 也落在窗口 → 不触发，睡到 05:00。
	f.queryScript = []loopQueryStep{
		func(f *loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(f.now.Add(2 * time.Hour))}, nil
		},
	}
	f.sleepStopIdx[0] = context.Canceled
	d := f.deps()
	d.QuietHours = true

	RunLoop(context.Background(), d)

	if f.fires != 0 {
		t.Fatalf("触发时刻落在静默窗口内不应触发，实际 %d 次 Fire", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != 3*time.Hour {
		t.Fatalf("应一次性睡到 05:00（3h），实际 Sleep 序列 %v", f.sleeps)
	}
}

func TestRunLoopQuietHoursBoundaryAtFiveAmFires(t *testing.T) {
	f := newLoopFake()
	f.now = time.Date(2026, 11, 21, 4, 0, 0, 0, time.Local)
	// nextReset 恰为 05:00:00：触发时刻 05:00:03 不在窗口（左闭右开）→ 正常触发。
	f.queryScript = []loopQueryStep{
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(time.Date(2026, 11, 21, 5, 0, 0, 0, time.Local))}, nil
		},
		newWindow(),
	}
	f.sleepStopIdx[2] = context.Canceled // 下一轮长等待睡眠处终止
	d := f.deps()
	d.QuietHours = true

	RunLoop(context.Background(), d)

	if f.fires != 1 {
		t.Fatalf("05:00 边界应正常触发，应恰好 1 次 Fire，实际 %d 次", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != time.Hour+fireMargin {
		t.Fatalf("应睡到 05:00 加 %v 提前量后触发，实际 Sleep 序列 %v", fireMargin, f.sleeps)
	}
}

func TestRunLoopQuietHoursMissingTokensSkipsFire(t *testing.T) {
	f := newLoopFake()
	f.now = quietNow
	// 响应缺 TOKENS_LIMIT：静默窗口内兜底触发同样跳过，睡到 05:00。
	f.queryScript = []loopQueryStep{
		func(*loopFake) (client.QuotaStatus, error) { return client.QuotaStatus{}, nil },
	}
	f.sleepStopIdx[0] = context.Canceled
	d := f.deps()
	d.QuietHours = true

	RunLoop(context.Background(), d)

	if f.fires != 0 {
		t.Fatalf("静默窗口内缺 TOKENS_LIMIT 也不应触发，实际 %d 次 Fire", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != 3*time.Hour {
		t.Fatalf("应一次性睡到 05:00（3h），实际 Sleep 序列 %v", f.sleeps)
	}
}

func TestRunLoopQuietHoursDisabledFiresInWindow(t *testing.T) {
	f := newLoopFake()
	f.now = quietNow
	// QuietHours 缺省（false）：窗口内照常立即触发，保持既有行为。
	f.queryScript = []loopQueryStep{
		func(f *loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(f.now.Add(-time.Hour))}, nil
		},
		newWindow(),
	}
	f.sleepStopIdx[1] = context.Canceled

	RunLoop(context.Background(), f.deps())

	if f.fires != 1 {
		t.Fatalf("未启用静默窗口应照常触发，应恰好 1 次 Fire，实际 %d 次", f.fires)
	}
	if len(f.sleeps) == 0 || f.sleeps[0] != verifyDelay {
		t.Fatalf("未启用静默窗口应立即触发，首个 Sleep 应为 30s 验证延迟，实际 %v", f.sleeps)
	}
}

func TestRunLoopQuietHoursRetryAfterMidnightStillFires(t *testing.T) {
	f := newLoopFake()
	f.now = time.Date(2026, 11, 20, 23, 59, 50, 0, time.Local)
	// 首次触发 23:59:50 在窗口外；验证失败后重试触发落在 00:00:50（窗口内）。
	// 静默窗口仅约束首次触发，一旦进入验证/重试照常收尾，不得掐断。
	f.queryScript = []loopQueryStep{
		func(f *loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(f.now.Add(-time.Hour))}, nil
		},
		func(f *loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{Tokens: tokensAt(f.now.Add(-time.Hour))}, nil
		},
		newWindow(),
	}
	f.sleepStopIdx[2] = context.Canceled // 验证通过后下一轮长等待处终止
	d := f.deps()
	d.QuietHours = true
	// 假 Sleep 推进虚拟时钟，模拟真实跨零点流逝
	origSleep := d.Sleep
	d.Sleep = func(ctx context.Context, dur time.Duration) error {
		f.now = f.now.Add(dur)
		return origSleep(ctx, dur)
	}

	RunLoop(context.Background(), d)

	if f.fires != 2 {
		t.Fatalf("跨零点的重试触发应照常执行（共 2 次 Fire），实际 %d 次", f.fires)
	}
	if !f.hasLog("续期验证通过") {
		t.Fatalf("重试后应验证通过，实际日志: %v", f.logs)
	}
}

func TestRunLoopQueryErrorSleepsCooldown(t *testing.T) {
	f := newLoopFake()
	f.queryScript = []loopQueryStep{
		func(*loopFake) (client.QuotaStatus, error) {
			return client.QuotaStatus{}, errors.New("接口不可达")
		},
	}
	// 查询失败后的 60s 冷却睡眠处终止循环。
	f.sleepStopDur[exhaustedCooldown] = context.Canceled

	RunLoop(context.Background(), f.deps())

	if f.fires != 0 {
		t.Fatalf("查询失败不应触发 Fire，实际 %d 次", f.fires)
	}
	if len(f.sleeps) != 1 || f.sleeps[0] != exhaustedCooldown {
		t.Fatalf("查询失败应先睡 60s 冷却再重试，实际 Sleep 序列 %v", f.sleeps)
	}
	if !f.hasLog("查询配额失败") {
		t.Fatalf("日志应记录查询失败，实际日志: %v", f.logs)
	}
}
