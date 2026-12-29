# Design

## Context

现状是单文件 Go 程序 `main.go`：daemon 模式每 30 分钟 ping `chat/completions` 保活，另有 `-ask` 一次性问答。二者废弃。可复用的部分：`ZHIPU_API_KEY` / `ZHIPU_BASE_URL` / `GLM_CA_CERT_FILE` 三个环境变量的读取（`main.go:143-162`）、`newHTTPClient` 的证书池构建（`main.go:52-75`）与信号处理骨架（`main.go:171-192`）。项目保持零第三方依赖（仅标准库）、静态编译、UPX 压缩、distroless 容器的极简风格。

监控接口已实测（2026-11-20，国内版）：

```
GET {host}/api/monitor/usage/quota/limit
Authorization: <key 原值，无 Bearer 前缀>

响应:
{
  "code": 200, "msg": "操作成功", "success": true,
  "data": {
    "level": "lite",
    "limits": [
      { "type": "TIME_LIMIT", "unit": 5, "number": 1,
        "usage": 100, "currentValue": 6, "remaining": 94, "percentage": 6,
        "nextResetTime": 1797399182982,
        "usageDetails": [ { "modelCode": "...", "usage": 3 }, ... ] },
      { "type": "TOKENS_LIMIT", "unit": 3, "number": 5,
        "percentage": 1, "nextResetTime": 1795143608351 }
    ]
  }
}
```

实测确认：`TOKENS_LIMIT` 的 `nextResetTime` 是精确的窗口重置时刻（窗口自首次请求起算 5 小时，不与整点对齐），无需本地推断。

`claude` CLI 已确认存在于 `/usr/local/node/node-v24/bin/claude`（Claude Code，走 GLM），`claude -p "1"` 是一次真实的 GLM 请求，会把 5 小时窗口重新点燃。

## Goals / Non-Goals

**Goals:**
- 单次查询模式：一次网络请求、立即输出退出
- `-refresh` 模式：窗口到期即刻续期，整体触发延迟 ≤ 1 分钟，且通过验证+重试保证续期最终成功；任何单点失败不导致进程退出
- 国际版（api.z.ai）与国内版（open.bigmodel.cn）通过 `ZHIPU_BASE_URL` 的主机名推导同一支持
- key 全程只存在于内存，不落日志

**Non-Goals:**
- 不做数据缓存与本地状态存储（nextResetTime 每轮从接口取）
- 不支持 `model-usage` / `tool-usage` 明细接口
- 不做团队版套餐支持（官方插件也仅支持个人版）
- 不做续期历史的持久化（日志即记录）

## Decisions

1. **两种模式，单命令**：默认 = 单次查询输出；`-refresh` = 常驻续期；`--json` 仅作用于单次查询。不引入子命令风格——工具面只有两个行为，标志足够。
   - 备选：保留旧 daemon 并附加 `-usage`。否决：保活逻辑已废弃，双模式维护面大。

2. **监控地址从 `ZHIPU_BASE_URL` 取 scheme+host 推导**：`ZHIPU_BASE_URL=https://open.bigmodel.cn/api/anthropic` 或 `.../api/paas/v4/` 都只取主机部分拼 `/api/monitor/usage/quota/limit`。默认值 `https://open.bigmodel.cn`。

3. **响应模型只解析需要的字段**：`type` / `percentage` / `nextResetTime` / `remaining` / `level` 宽松解析，未知字段忽略。`usageDetails` 在 `--json` 模式下原样透传（`json.RawMessage`），文本模式不展示。

4. **文本输出格式**（一次性定死）：
   ```
   套餐: lite
   5h 用量: 1%  重置: 2026-11-20 11:00:08 (还剩 2h21m)
   MCP(月): 6%  重置: 2026-12-16 13:33:02
   ```
   剩余时间向下取整到分钟。`-refresh` 模式沿用 `log` 风格输出每次查询、触发、验证、重试事件（含时间戳），便于 `docker logs` 观察。`--json` 输出顶层包含 `level`、`tokensLimit{percentage,nextResetTime,resetLocal}`、`timeLimit{...}`（缺失时为 null）与原始 `limits` 数组。

5. **退出码约定**（单次查询模式）：成功 0；缺 key / 配置错误 2；网络或接口错误 1。`--json` 模式下错误输出到 stderr 的 JSON 对象（`{"error":"..."}`）。`-refresh` 模式除信号退出外不主动退出。

6. **续期状态机**：
   ```
   loop:
     st = query()
     if st.nextReset > now:  sleep(until st.nextReset)   # 单次 timer sleep,不轮询
     fire: exec GLM_REFRESH_COMMAND (默认 claude -p "1"), 超时 120s
     verify: 等 30s -> 重查
             新窗口判定: nextReset > fire时刻 且 nextReset ≈ fire+5h 内
     retry: 未通过则每 30s 重试 fire, 上限 5 次
     exhausted: 记录错误, 睡 60s, 回到 loop (自然恢复)
   ```
   - **不提前触发**：窗口内请求计入旧窗口、无法续期，fire 必须严格落在 `nextResetTime` 之后；宁可晚几十秒（仍满足 1 分钟误差），不能早。
   - **验证规避数据延迟**：实测刚点燃时接口可能仍返回旧的已过期 `nextResetTime`，fire 后先等 30s 再查，且「新窗口」判定以 `nextResetTime > fire时刻` 为准，不依赖百分比归零。
   - **时间可注入**：`now`/`sleep` 通过包级函数变量注入，便于单测覆盖各分支（未来等待、立即触发、验证通过、重试、重试耗尽）。

7. **续期命令可配置**：`GLM_REFRESH_COMMAND` 环境变量覆盖，默认 `/usr/local/node/node-v24/bin/claude -p "1"`；实现上按空格切分（不引 shell），`exec.Command` + 120s 超时，子进程 stdout/stderr 丢弃（仅记录退出码），避免把 claude 输出灌进日志。

8. **HTTP 客户端复用**：直接保留 `newHTTPClient` 与 30s 超时；请求头沿用实测验证的 `Authorization: <key>` + `Content-Type: application/json`。

## Risks / Trade-offs

- [监控接口未公开文档化，随时可能变更] → 宽松解析 + 错误信息携带原始状态码与响应片段（截断，且不含 key）；变更时只需改一个 struct
- [`TIME_LIMIT` 字段语义可能有变（实测 usage=100 与 currentValue=6 并存）] → 文本输出只取 `percentage` 与 `nextResetTime`；`--json` 保留原始数据供核对
- [fire 依赖本机 `claude` CLI 路径与可用性] → 路径可经 `GLM_REFRESH_COMMAND` 覆盖；执行失败进入验证/重试路径并在日志可见，不会静默失败，也不会拖垮进程
- [服务器与本地时钟偏差影响触发精度] → 以接口返回的 `nextResetTime` 为唯一时钟源，比较时用本地 `time.Now()`；1 分钟容忍度远大于常见 NTP 偏差
- [重试期间的触发也必须晚于 `nextResetTime`] → 重试从验证失败时刻起算，天然晚于重置时刻，无提前触发风险
- [国际版 api.z.ai 未实测] → 接口路径与官方插件源码一致，风险低
- [`-refresh` 与用户真实使用并存] → 若用户恰在重置前请求，窗口刷新，daemon 重查后发现 nextReset 后移，只是多睡一轮，无副作用

## Migration Plan

单二进制替换：重新 build 后覆盖安装（`build.sh` / Docker 镜像重建）。`-refresh` 模式对应容器部署：compose 的 command 改为 `-refresh` 即可常驻（已有 `restart: unless-stopped`）。docker-compose 移除 `ZHIPU_MODEL`。无数据迁移。

## Open Questions

无——接口响应已实测闭环，`-refresh` 行为与容差（1 分钟）已与用户确认。
