# glm-usage-refresh 实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把 `kit-glm-refresh` 从定时保活工具重写为 GLM Coding Plan 用量查询工具 + 5 小时窗口自动续期守护（`-refresh`）。

**Architecture:** 单二进制 Go 程序，`package main` 按职责拆为 5 个文件（config / client / output / refresh / main）。默认模式单次查询 `quota/limit` 接口输出；`-refresh` 模式跑「查询→等待→触发→验证→重试」状态机，时间与查询依赖可注入以便单测。

**Tech Stack:** Go 1.26 标准库（`net/http`、`encoding/json`、`os/exec`、`time`），零第三方依赖。

**Spec:** `openspec/changes/add-glm-usage-query/`（proposal.md / specs/glm-usage-query/spec.md / design.md / tasks.md）——实现争议时以 spec 为准。

## Global Constraints

- 仅标准库，禁止新增第三方依赖（go.mod 不加 require）
- API key 只用于 `Authorization` 请求头（**原值，无 Bearer 前缀**）；任何日志/错误/输出不得包含 key
- 监控接口路径固定：`{scheme}://{host}/api/monitor/usage/quota/limit`，host 取自 `ZHIPU_BASE_URL`（默认 `https://open.bigmodel.cn`）
- 退出码：成功 0；配置错误（缺 key 等）2；请求错误 1
- 文本输出格式逐字符固定（见 Task 4）
- 续期命令默认 `/usr/local/node/node-v24/bin/claude -p "1"`，可经 `GLM_REFRESH_COMMAND` 覆盖；执行超时 120s
- 续期常量：验证延迟 30s、重试间隔 30s、重试上限 5 次、重试耗尽冷却 60s、新窗口判定 `nextResetTime > fire时刻`
- 本项目**未初始化 git**，所有任务无 commit 步骤
- 所有面向用户的输出与日志用中文，注释风格与现有 `main.go` 一致

## Review Focus

1. **`ZHIPU_BASE_URL` 带路径或尾部斜杠**（如 `.../api/anthropic`、`.../api/paas/v4/`）→ 期望只取 scheme+host 推导监控地址。测试在 Task 2 Step 1。
2. **单次查询时 `nextResetTime` 已过期** → 期望显示「已过期」，不输出负数剩余时间。测试在 Task 4 Step 1。
3. **响应缺 `TIME_LIMIT` 或缺 `TOKENS_LIMIT`** → 期望跳过对应输出行/JSON 字段为 null，不 panic。测试在 Task 4 Step 1、Task 3 Step 1。
4. **key 泄露路径**：接口 401 时错误信息会回显响应体 → 期望截断展示且不含 key（key 只在请求头，不在 URL/响应体）。测试在 Task 5 Step 1。
5. **接口数据延迟导致误判**：fire 后立即查询仍返回旧 `nextResetTime` → 期望先等 30s 再判，不重复触发。测试在 Task 7 Step 1。

---

### Task 1: 清理旧功能

**Files:**
- Modify: `main.go`（删除 daemon 循环、`-ask`、`buildBody`/`doRefresh`、`requestBody`/`responseBody`/`msg`/`choice`/`usage` 等类型；保留 `newHTTPClient` 与信号处理骨架 `signal.NotifyContext`）
- Modify: `docker-compose.yml`（删除 `ZHIPU_MODEL` 环境变量行）

**Interfaces:**
- Produces: `newHTTPClient(caCertFile string) (*http.Client, error)`（保留原签名）供 Task 5 使用

- [ ] **Step 1: 删除代码后编译验证**

Run: `go build ./... && grep -c "chat/completions" main.go`
Expected: build 通过；grep 计数为 0

- [ ] **Step 2: compose 校验**

Run: `docker compose config >/dev/null && echo OK`
Expected: OK

### Task 2: 配置加载与监控地址推导

**Files:**
- Create: `config.go`
- Test: `config_test.go`

**Interfaces:**
- Produces:
```go
type Config struct {
    APIKey     string // ZHIPU_API_KEY
    MonitorURL string // 完整监控接口 URL
    RefreshCmd string // GLM_REFRESH_COMMAND 或默认值
}
func LoadConfig(getenv func(string) string) (Config, error)
```
`getenv` 注入便于测试；缺 `ZHIPU_API_KEY` 返回非 nil error（错误信息含变量名与设置方式，不含 key）。

- [ ] **Step 1: 写失败测试** `config_test.go`

用例（全部直接构造 `getenv` map）：
1. base=`https://open.bigmodel.cn/api/anthropic`、key=`k1` → `MonitorURL == "https://open.bigmodel.cn/api/monitor/usage/quota/limit"`
2. base=`https://open.bigmodel.cn/api/paas/v4/`（尾部斜杠）→ 同上 URL
3. base 为空 → 同上 URL（默认 host）
4. 缺 key → 返回 error
5. `GLM_REFRESH_COMMAND="foo bar"` → `RefreshCmd == "foo bar"`；未设置 → `RefreshCmd == "/usr/local/node/node-v24/bin/claude -p \"1\""`

- [ ] **Step 2:** Run: `go test ./... -run TestLoadConfig -v` — Expected: FAIL 未定义
- [ ] **Step 3: 实现 LoadConfig**：`url.Parse` base（空则用默认），取 `scheme://host` 拼 `/api/monitor/usage/quota/limit`
- [ ] **Step 4:** Run: `go test ./... -run TestLoadConfig -v` — Expected: PASS

### Task 3: 接口请求与解析

**Files:**
- Create: `client.go`
- Test: `client_test.go`，fixture 常量 `sampleQuotaJSON`（放在测试文件内）

**Interfaces:**
- Consumes: `newHTTPClient`（Task 1 保留）
- Produces:
```go
type TokenLimit struct { Percentage int; NextReset time.Time }
type TimeLimit  struct { Percentage int; NextReset time.Time }
type QuotaStatus struct {
    Level  string
    Tokens *TokenLimit // 响应缺 TOKENS_LIMIT 时为 nil
    Time   *TimeLimit  // 缺 TIME_LIMIT 时为 nil
    Raw    json.RawMessage // data 整体原样
}
func FetchQuota(ctx context.Context, client *http.Client, monitorURL, apiKey string) (QuotaStatus, error)
```
fixture（实测样本，含全部字段）：
```json
{"code":200,"msg":"操作成功","success":true,"data":{"level":"lite","limits":[
{"type":"TIME_LIMIT","unit":5,"number":1,"usage":100,"currentValue":6,"remaining":94,"percentage":6,"nextResetTime":1797399182982,"usageDetails":[{"modelCode":"search-prime","usage":3}]},
{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":1,"nextResetTime":1795143608351}]}}
```

- [ ] **Step 1: 写失败测试** `client_test.go`

用例：
1. `httptest.NewServer` 返回 fixture → 解析出 `Level=="lite"`、`Tokens.Percentage==1`、`Tokens.NextReset==time.UnixMilli(1795143608351)`、`Time.Percentage==6`、`Raw` 含 `"usageDetails"`
2. 同 server 断言请求路径 `/api/monitor/usage/quota/limit`、请求头 `Authorization` 等于 key 原值（无 Bearer 前缀）
3. 返回 `{"code":1001,"msg":"...","success":false}`（HTTP 200 但 success=false）→ 返回 error，错误信息含 `1001`
4. HTTP 401 → error，错误信息含 `401` 与响应体截断片段（≤200 字节）
5. 缺 `TOKENS_LIMIT` 的 fixture → `Tokens == nil`，`Time != nil`，无 panic

- [ ] **Step 2:** Run: `go test ./... -run TestFetchQuota -v` — Expected: FAIL 未定义
- [ ] **Step 3: 实现 FetchQuota**：GET、设两个请求头、读全部响应、`success!=true` 或 HTTP 非 200 时按用例 3/4 造错误；宽松 struct 解析（未知字段忽略），毫秒时间戳 `time.UnixMilli`
- [ ] **Step 4:** Run: `go test ./... -run TestFetchQuota -v` — Expected: PASS

### Task 4: 输出格式

**Files:**
- Create: `output.go`
- Test: `output_test.go`

**Interfaces:**
- Consumes: `QuotaStatus`（Task 3）
- Produces:
```go
func RenderText(s QuotaStatus, now time.Time) string
func RenderJSON(s QuotaStatus) ([]byte, error) // resetLocal 由 nextResetTime 本地时区格式化，与 now 无关
```

- [ ] **Step 1: 写失败测试** `output_test.go`

用例（fixture 同 Task 3，`now = time.Date(2026,11,20,8,38,52,0,cst)`，`cst=time.FixedZone("CST",8*3600)`）：
1. `RenderText` 精确等于（逐字符）：
```
套餐: lite
5h 用量: 1%  重置: 2026-11-20 11:00:08 (还剩 2h21m)
MCP(月): 6%  重置: 2026-12-16 13:33:02
```
（`重置` 前两个空格；`2h21m` = 11:00:08−08:38:52 向下取整到分钟）
2. `Tokens.NextReset` 早于 now → 该行显示 `(已过期)`，无负数
3. 剩余不足 1 小时 → 只显示 `45m` 形式
4. `Time == nil` → 无 `MCP(月)` 行
5. `RenderJSON` 解析回 map：`level=="lite"`、`tokensLimit.percentage==1`、`tokensLimit.resetLocal=="2026-11-20 11:00:08"`、`timeLimit != null`；用缺 TIME_LIMIT fixture → `timeLimit == null`；`limits` 数组原样保留

- [ ] **Step 2:** Run: `go test ./... -run TestRender -v` — Expected: FAIL 未定义
- [ ] **Step 3: 实现**：时间格式 `"2006-01-02 15:04:05"`；剩余 `d := reset.Sub(now)`，分钟 `int(d.Minutes())`，`h:=m/60` 格式化为 `XhYm` 或 `Ym`；JSON 用 struct + `omitempty` 不可用（需显式 null），用带指针字段的输出 struct 序列化
- [ ] **Step 4:** Run: `go test ./... -run TestRender -v` — Expected: PASS

### Task 5: 单次查询模式接线（main 默认行为）

**Files:**
- Modify: `main.go`
- Test: `main_test.go`（进程内测输出与退出码辅助函数，不起子进程）

**Interfaces:**
- Consumes: `LoadConfig`(T2) / `FetchQuota`(T3) / `RenderText`、`RenderJSON`(T4)
- Produces:
```go
func runOnce(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer, jsonMode bool) int // 返回退出码
```

- [ ] **Step 1: 写失败测试** `main_test.go`

用例（`httptest` server，`getenv` 把 `ZHIPU_BASE_URL` 指到 server）：
1. server 返回 fixture → `runOnce(jsonMode=false)` 返回 0，stdout 含 `5h 用量`
2. `jsonMode=true` → stdout 可被 `json.Unmarshal` 解析
3. 缺 key → 返回 2，stderr 非空，stdout 为空
4. server 返回 401 → 返回 1，且 **stdout+stderr 拼接后不包含 key 子串**
5. server 连接拒绝（关闭 server）→ 返回 1

- [ ] **Step 2:** Run: `go test ./... -run TestRunOnce -v` — Expected: FAIL 未定义
- [ ] **Step 3: 实现 runOnce 并改写 main()**：flag 解析 `-refresh`（bool）与 `--json`（bool，Go flag 用 `flag.Bool("json",...)` 即可接受 `--json`）；非 refresh 模式调 `runOnce` 后 `os.Exit(code)`；`--json` 在 refresh 模式下忽略
- [ ] **Step 4:** Run: `go test ./... -v` — Expected: 全部 PASS
- [ ] **Step 5: 手动真实校验**

Run: `kit-glm-refresh`（`go run . `即可）与真实 key
Expected: 输出百分比、本地时区重置时间、MCP 用量

### Task 6: 续期命令执行器

**Files:**
- Create: `refresh.go`
- Test: `refresh_test.go`

**Interfaces:**
- Consumes: `Config.RefreshCmd`（T2）
- Produces:
```go
func RunRefreshCommand(ctx context.Context, cmdLine string, timeout time.Duration) error
// cmdLine 按空格切分（不经过 shell），exec.CommandContext + timeout 截止
// 超时返回 error；非零退出返回含退出码的 error；stdout/stderr 丢弃
```

- [ ] **Step 1: 写失败测试** `refresh_test.go`

用例：1. `echo hi` → nil；2. `false` → error 含 `exit status 1`；3. `sleep 5` + timeout 100ms → error（用短 timeout，别真等 120s）；4. 命令不存在 `/no/such/bin` → error

- [ ] **Step 2:** Run: `go test ./... -run TestRunRefreshCommand -v` — Expected: FAIL
- [ ] **Step 3: 实现**
- [ ] **Step 4:** Run: `go test ./... -run TestRunRefreshCommand -v` — Expected: PASS

### Task 7: 续期主循环

**Files:**
- Modify: `refresh.go`（同文件追加）
- Test: `refresh_test.go`（追加）

**Interfaces:**
- Consumes: `FetchQuota`（T3，经注入包装）、`RunRefreshCommand`（T6）
- Produces:
```go
type LoopDeps struct {
    Query func(context.Context) (QuotaStatus, error)
    Fire  func(context.Context) error
    Sleep func(context.Context, time.Duration) error // ctx 取消时返回
    Now   func() time.Time
    Logf  func(string, ...any)
}
func RunLoop(ctx context.Context, deps LoopDeps) // 不返回错误;任何失败都记日志继续
```
常量：`verifyDelay=30s; retryInterval=30s; maxRetries=5; exhaustedCooldown=60s`

- [ ] **Step 1: 写失败测试** `refresh_test.go`（追加）

用例（全部用假 `Query`/`Fire`/`Sleep`/`Now`，`Sleep` 记录时长序列，`ctx` 用 `context.WithCancel`）：
1. **未来等待后触发**：首次 Query 返回 nextReset=now+1h，第二次返回 nextReset=fire 后+5h → Sleep 序列含 `1h`，Fire 恰好 1 次，循环进入下一轮等待
2. **过期立即触发**：Query 返回 nextReset=now-1h → 首个 Sleep 不是「等到 nextTime」的长睡眠（触发前 Sleep 序列为空或仅验证延迟 30s），Fire 立即调用
3. **验证通过**：fire 时刻 t0，等 30s 后 Query 返回 nextReset>t0 → 无重试 Fire，日志含成功标记
4. **接口延迟不误判**：fire 后第一次重查（30s 后）仍返回旧 nextReset(<t0)，第二次重查返回 nextReset>t0 → Fire 共 2 次（初次+1 次重试）后成功，不是 1 次也不是死循环
5. **重试耗尽仍运行**：Query 始终返回旧 nextReset → Fire 共 `1+maxRetries`=6 次，之后出现 60s Sleep，进程不退出（ctx 未取消则继续主循环）
6. **ctx 取消**：Sleep 中取消 ctx → RunLoop 返回

- [ ] **Step 2:** Run: `go test ./... -run TestRunLoop -v` — Expected: FAIL
- [ ] **Step 3: 实现 RunLoop**：按 design.md 决策 6 的状态机；测试驱动下的分支顺序 = 用例顺序
- [ ] **Step 4:** Run: `go test ./... -v` — Expected: 全部 PASS

### Task 8: `-refresh` 接线 + 构建 + 真实环境验证

**Files:**
- Modify: `main.go`（`-refresh` 分支：`RunLoop` + 信号 ctx + `log.Printf` 作 `Logf`；真实 `Query`/`Fire` 用 `Config.RefreshCmd`）
- Modify: `docker-compose.yml`（command 注释示例：`command: ["-refresh"]`）

**Interfaces:**
- Consumes: Task 2–7 全部

- [ ] **Step 1: 实现 main 的 refresh 分支**，Run: `go build ./... && go vet ./...` — Expected: 均通过
- [ ] **Step 2: 全量测试** Run: `go test ./... -v` — Expected: PASS
- [ ] **Step 3: 构建** Run: `./build.sh` — Expected: 二进制生成并复制到 `~/bin/kit-glm-refresh`
- [ ] **Step 4: Docker 构建** Run: `docker compose build` — Expected: 成功
- [ ] **Step 5: 真实触发有效性验证（对应 change 任务 4.2）**

手动执行 `claude -p "1"` 前后各跑一次 `kit-glm-refresh`，对比 `nextResetTime`：触发后应变为「现在+5h 附近」。确认 Task 7 用例 3 的判定规则在真实接口上成立。
Expected: 前后 `nextResetTime` 差约 5 小时

- [ ] **Step 6: `-refresh` 冒烟**（可选，若当前窗口临近重置）

Run: `kit-glm-refresh -refresh`，观察日志一轮查询后 Ctrl+C
Expected: 日志含查询结果与下次重置时刻；Ctrl+C 干净退出
