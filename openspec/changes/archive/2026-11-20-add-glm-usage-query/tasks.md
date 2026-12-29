# Tasks

## 1. 清理旧功能

- [x] 1.1 删除旧 daemon 循环、`-ask` 模式与对话补全相关代码（`buildBody`、`doRefresh`、`requestBody`/`responseBody` 等），保留 `newHTTPClient`、环境变量读取与信号处理骨架，验证 `go build ./...` 通过且代码中无 `chat/completions` 残留
- [x] 1.2 从 `docker-compose.yml` 移除不再使用的 `ZHIPU_MODEL` 环境变量，验证 compose 配置完整（`docker compose config` 通过）

## 2. 用量查询核心（默认模式）

- [x] 2.1 实现监控接口请求：由 `ZHIPU_BASE_URL` 主机推导 `GET /api/monitor/usage/quota/limit`，`Authorization` 头携带 key 原值，验证：设置 `ZHIPU_API_KEY` 后真实请求返回 200（或以 mock server 验证请求路径与头）
- [x] 2.2 实现宽松解析（`TOKENS_LIMIT`/`TIME_LIMIT`/`level`/`nextResetTime`，`usageDetails` 以 `json.RawMessage` 透传），验证：用实测样本 JSON 的单测覆盖解析
- [x] 2.3 实现文本输出（套餐、5h 用量+重置时刻+剩余时长、MCP 月度用量+重置时刻，剩余时间取整到分钟），验证：单测断言输出含百分比与本地时区时间
- [x] 2.4 实现 `--json` 输出与退出码约定（成功 0 / 配置错误 2 / 请求错误 1），验证：单测覆盖两种模式与各退出码路径
- [x] 2.5 实现错误处理：缺 key、非 200、网络错误各自给出明确错误且不泄露 key，验证：单测断言错误输出中不含 key 子串

## 3. `-refresh` 续期模式

- [x] 3.1 实现续期命令执行器：默认 `/usr/local/node/node-v24/bin/claude -p "1"`，`GLM_REFRESH_COMMAND` 可覆盖，120s 超时，记录退出码，验证：单测用 echo 假命令覆盖成功/超时/非零退出三分支
- [x] 3.2 实现主循环与时间注入：`nextResetTime` 在未来则单次 sleep 到点、已过期则立即触发，`now`/`sleep` 以函数变量注入，验证：单测覆盖「未来等待」「立即触发」两分支
- [x] 3.3 实现验证与有界重试：fire 后等 30s 重查，以 `nextResetTime > fire时刻` 判定新窗口；失败每 30s 重试上限 5 次；耗尽后睡 60s 回主循环不退出，验证：单测覆盖「验证通过」「接口延迟不误判」「重试耗尽仍运行」
- [x] 3.4 实现日志与优雅退出：每次查询/触发/验证/重试输出带时间戳日志，SIGINT/SIGTERM 停止等待退出，验证：手动运行 `-refresh` 后 Ctrl+C 确认干净退出

## 4. 集成验证

- [x] 4.1 真实环境端到端（默认模式）：设置 `ZHIPU_API_KEY` 后运行 `kit-glm-refresh` 与 `kit-glm-refresh --json`，对照 spec 场景逐条核对（百分比、本地时区重置时间、MCP 用量、JSON 合法性，`--json` 用 `jq` 校验）
- [x] 4.2 真实触发验证（续期命令有效性）：手动执行一次 `claude -p "1"` 后对比查询结果，确认 `nextResetTime` 变为「现在+5h 附近」，验证新窗口判定逻辑在真实接口上成立
- [x] 4.3 构建：`build.sh` 构建并安装到 `~/bin`，Docker 镜像构建成功（`docker compose build`），验证容器内运行输出一致

## Workflow follow-up

- 实现完成后按项目流程 archive 本 change（先 sync specs 再 archive）。
