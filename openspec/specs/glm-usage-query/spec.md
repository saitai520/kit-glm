# glm-usage-query Specification

## Purpose

提供一个轻量命令行入口，查询 GLM Coding Plan 当前 5 小时 token 用量、精确重置时间与月度 MCP 用量，并提供常驻续期模式在窗口到期时自动点燃新窗口，保证 5 小时窗口永不断档。

## Requirements

### Requirement: 查询 5 小时 token 用量
运行工具时，系统 SHALL 调用智谱监控接口 `GET /api/monitor/usage/quota/limit`（鉴权方式：`Authorization` 头携带 API key 原值，不加 Bearer 前缀），并显示 `TOKENS_LIMIT` 项的 5 小时 token 用量百分比。监控接口地址 SHALL 由 `ZHIPU_BASE_URL` 的协议与主机名推导（默认 `https://open.bigmodel.cn`），路径固定为 `/api/monitor/usage/quota/limit`。

#### Scenario: 正常查询
- **WHEN** 环境变量 `ZHIPU_API_KEY` 已设置且接口返回 200
- **THEN** 工具输出 5 小时 token 用量百分比（如 `5h 用量: 1%`）并退出码为 0

#### Scenario: 缺少 API key
- **WHEN** 环境变量 `ZHIPU_API_KEY` 未设置
- **THEN** 工具输出错误提示且退出码非 0，不发起任何网络请求

### Requirement: 显示精确重置时间
系统 SHALL 将 `TOKENS_LIMIT` 的 `nextResetTime`（Unix 毫秒时间戳）按本地时区格式化为可读时间，并同时显示当前时间距重置时刻的剩余时长。

#### Scenario: 展示剩余时间
- **WHEN** 接口返回 `nextResetTime` 为未来时刻
- **THEN** 输出包含本地时区的重置时刻（日期+时间）及剩余时长（如 `还剩 2h21m`）

### Requirement: 显示月度 MCP 用量
系统 SHALL 显示 `TIME_LIMIT` 项的月度 MCP 用量百分比及其 `nextResetTime` 重置时间；该项缺失时 SHALL 跳过且不影响其他输出。

#### Scenario: 同时展示两项用量
- **WHEN** 接口返回同时包含 `TOKENS_LIMIT` 与 `TIME_LIMIT`
- **THEN** 输出同时包含 5 小时用量与月度 MCP 用量各自的百分比和重置时间

### Requirement: JSON 输出模式
工具 SHALL 支持 `--json` 标志，以结构化 JSON 输出原始查询结果（含百分比、时间戳、套餐档位），供脚本与状态栏等程序化消费；文本输出 SHALL 为默认模式。

#### Scenario: 脚本消费
- **WHEN** 以 `--json` 运行且查询成功
- **THEN** 标准 output 为合法 JSON，包含 5 小时用量百分比与重置时间戳字段

### Requirement: API key 不泄露
系统 SHALL 仅将 API key 用于请求头；任何日志、错误信息与输出 MUST NOT 包含 key 内容。

#### Scenario: 请求失败时的输出
- **WHEN** 接口返回非 200 或网络错误
- **THEN** 错误输出包含状态码或错误原因，但不包含 key 的任何部分

### Requirement: 证书配置复用
系统 SHALL 继续支持通过 `GLM_CA_CERT_FILE` 环境变量附加自定义 CA 证书，行为与原保活工具一致。

#### Scenario: 自定义 CA
- **WHEN** 设置了 `GLM_CA_CERT_FILE` 且文件包含有效 PEM 证书
- **THEN** HTTPS 请求使用系统证书池加该证书验证，查询正常完成

### Requirement: 常驻续期模式
工具 SHALL 支持 `-refresh` 标志进入常驻续期模式：循环查询重置时刻，若 `nextResetTime` 在未来则睡眠等待至该时刻，否则（窗口已过期或不存在）立即触发一次续期命令；触发后回到循环顶部重新查询。续期命令默认为 `/usr/local/node/node-v24/bin/claude -p "1"`，SHALL 可通过环境变量 `GLM_REFRESH_COMMAND` 覆盖。信号（SIGINT/SIGTERM）SHALL 使其优雅退出。

#### Scenario: 窗口活跃时等待后触发
- **WHEN** `-refresh` 模式下查询到 `nextResetTime` 在未来
- **THEN** 进程保持运行并在到达该时刻后执行一次续期命令，随后重新查询

#### Scenario: 窗口已过期时立即触发
- **WHEN** `-refresh` 模式下查询到 `nextResetTime` 已过去
- **THEN** 进程立即执行一次续期命令，随后重新查询

#### Scenario: 优雅退出
- **WHEN** `-refresh` 进程收到 SIGINT 或 SIGTERM
- **THEN** 进程停止等待并退出，不残留子进程

### Requirement: 续期触发时机
续期命令 MUST 在 `nextResetTime` 之后执行，不得提前——窗口内的请求会被计入旧窗口、无法续期。从重置时刻到实际触发完成的整体延迟 SHALL 控制在 1 分钟以内。

#### Scenario: 不提前触发
- **WHEN** 到达 `nextResetTime` 时刻
- **THEN** 续期命令在该时刻之后才开始执行

### Requirement: 续期有效性保证
每次触发续期命令后，系统 SHALL 验证新窗口已点燃（重新查询且 `nextResetTime` 更新为触发时刻之后约 5 小时）；验证 SHALL 在触发后延迟重查以规避接口数据延迟，不将「刚点燃」误判为「窗口过期」。验证失败时 SHALL 以固定间隔（30 秒）有界重试触发（最多 5 次）；重试耗尽 SHALL NOT 退出进程，而是等待后回到主循环自然恢复。续期命令自身失败（非零退出或超时）按验证失败同等处理。

#### Scenario: 续期成功
- **WHEN** 触发续期命令后重查发现 `nextResetTime` 已更新为未来约 5 小时
- **THEN** 记录一次成功续期并回到主循环等待下一周期

#### Scenario: 接口延迟不误判
- **WHEN** 触发后立即重查仍返回旧的（已过期的）`nextResetTime`
- **THEN** 进程先延迟等待再重查确认，不因此立即重复触发

#### Scenario: 触发失败重试后恢复
- **WHEN** 续期命令连续失败或验证持续不通过达到重试上限
- **THEN** 进程记录错误、等待约 1 分钟后回到主循环，进程保持运行

### Requirement: 夜间静默窗口
系统 SHALL 支持 `-quiet-hours` 标志（默认关闭）：启用后，续期触发时刻（到期时刻加 3 秒触发提前量）落在本地时区 [00:00:00, 05:00:00) 内时 SHALL 跳过触发（软刷新），一次性睡眠至当日 05:00 后回到主循环。响应缺失 `TOKENS_LIMIT` 时的兜底触发同样受窗口约束。验证与重试阶段 SHALL NOT 受窗口约束——一旦完成首次触发，本轮照常执行至收尾。菜单栏程序 kit-glm-menubar 内嵌的续期循环 SHALL 固定启用该窗口。

#### Scenario: 窗口内到期跳过触发
- **WHEN** `-refresh -quiet-hours` 模式下触发时刻落在本地 00:00–05:00（到期或兜底场景均适用）
- **THEN** 进程跳过续期命令与验证，一次性睡到当日 05:00 后回到主循环

#### Scenario: 05:00 边界正常触发
- **WHEN** 到期时刻为 05:00:00 整（触发时刻 05:00:03 不在窗口内）
- **THEN** 正常触发续期命令

#### Scenario: 重试跨入窗口仍完成
- **WHEN** 首次触发在 00:00 之前（如 23:59:50），验证失败后的重试触发落入窗口内
- **THEN** 重试照常执行，本轮验证收尾不受窗口约束
