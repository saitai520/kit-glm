# Proposal

## Why

GLM Coding Plan 的用量和 5 小时窗口重置时间目前只能靠官方 Claude Code 插件查看，没有一个独立、轻量的命令行入口；同时 5 小时窗口到期后若无请求，窗口就断档，需要人在场才能续期。本项目的定时保活功能已无存在必要，但其骨架（环境变量读取、HTTP 客户端、CA 证书处理）正好可以复用来实现用量查询与窗口自动续期。

## What Changes

- **BREAKING** 移除旧定时保活 daemon：不再按 30 分钟间隔 ping `chat/completions`，删除 `-ask` 模式和所有对话补全相关代码
- 新增用量查询（默认模式）：单次执行，调用智谱官方监控接口 `GET /api/monitor/usage/quota/limit`，显示：
  - 5 小时 token 用量百分比（`TOKENS_LIMIT`）及精确重置时间（`nextResetTime`）与剩余时间
  - 月度 MCP 用量（`TIME_LIMIT`）：百分比及重置时间
- 新增 `-refresh` 续期模式（常驻）：查询到重置时刻后睡眠等待，窗口到期立即执行一次 `claude -p "1"` 点燃新 5 小时窗口（命令可经环境变量覆盖），实现窗口永不断档；触发误差在 1 分钟以内，且通过 fire 后验证与有界重试保证续期成功
- 保留复用：`ZHIPU_API_KEY` 环境变量读取、可自定义 `ZHIPU_BASE_URL`、自定义 CA 证书（`GLM_CA_CERT_FILE`）的 HTTP 客户端构建
- 项目名与二进制名保持 `kit-glm-refresh` 不变
- 新增 `--json` 输出模式，供脚本/状态栏等程序化消费（仅单次查询模式）
- API key 仅在本地用于请求头，任何日志和输出不得包含 key

## Capabilities

### New Capabilities
- `glm-usage-query`: 查询与续期 GLM Coding Plan 5 小时窗口的命令行行为——5 小时 token 用量、月度 MCP 用量、重置时间显示、人类可读与 JSON 两种输出、`-refresh` 常驻续期（到期触发、有效性验证、失败重试）

### Modified Capabilities

（无既有 spec，项目此前未建立 spec。）

## Impact

- `main.go`：整体重写——删除旧 daemon 循环与 `chat/completions` 逻辑；新增用量接口请求、解析与输出；新增 `-refresh` 续期状态机（等待、触发、验证、重试）；保留 `newHTTPClient`、环境变量读取与信号处理
- `Dockerfile` / `docker-compose.yml`：无需结构性改动；`-refresh` 模式适配现有 `restart: unless-stopped` 部署；`ZHIPU_MODEL` 环境变量不再使用，从 compose 中移除
- `build.sh`：无需改动
- 外部依赖：智谱监控接口（非公开文档化 API，存在变更风险，设计记录响应实测样本）与本机 `claude` CLI（路径与行为已确认存在）
