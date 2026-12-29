# kit-glm-refresh

GLM Coding Plan 用量查询与 5 小时窗口自动续期工具。单二进制 Go 程序,零第三方依赖。

## 功能

- **用量查询(默认模式)**:单次执行,调用智谱官方监控接口,显示:
  - 5 小时 token 用量百分比(`TOKENS_LIMIT`)、重置时间及剩余时间
  - 月度 MCP 用量(`TIME_LIMIT`)百分比及重置时间
- **JSON 输出(`--json`)**:单行 JSON,供脚本 / 状态栏等程序化消费
- **自动续期(`-refresh`)**:常驻模式,5 小时窗口到期立即触发一次续期命令(默认 `claude -p "1"`),通过「触发 → 验证 → 有界重试」保证窗口永不断档

## 用法

> **注意**:使用前必须先配置环境变量 `ZHIPU_API_KEY`,否则程序以退出码 2(配置错误)退出:
>
> ```bash
> export ZHIPU_API_KEY="你的APIKey"
> ```

```bash
# 查询用量(需先 export ZHIPU_API_KEY)
kit-glm-refresh

# JSON 输出
kit-glm-refresh --json

# 常驻自动续期
kit-glm-refresh -refresh
```

查询输出示例:

```
套餐: GLM Coding Plan
5h 用量: 42%  重置: 2026-11-20 18:35:00 (还剩 2h21m)
MCP(月): 12%  重置: 2026-12-01 00:00:00
```

JSON 输出示例(`tokensLimit` / `timeLimit` 缺失时为显式 `null`,`limits` 原样保留):

```json
{"level":"GLM Coding Plan","tokensLimit":{"percentage":42,"nextResetTime":1763632500000,"resetLocal":"2026-11-20 18:35:00"},"timeLimit":{"percentage":12,"nextResetTime":1764547200000,"resetLocal":"2026-12-01 00:00:00"},"limits":[...]}
```

**退出码**:成功 `0`;请求错误 `1`;配置错误 `2`。`--json` 模式下失败输出单行 `{"error":"..."}` 到 stderr。

## 环境变量

| 变量 | 必填 | 说明 |
|---|---|---|
| `ZHIPU_API_KEY` | 是 | 智谱 API Key,仅用于 `Authorization` 请求头(原值,无 Bearer 前缀),任何日志和输出都不包含 key |
| `ZHIPU_BASE_URL` | 否 | 仅取 scheme+host 推导监控地址 `{scheme}://{host}/api/monitor/usage/quota/limit`,默认 `https://open.bigmodel.cn` |
| `GLM_REFRESH_COMMAND` | 否 | 续期命令,默认 `/usr/local/node/node-v24/bin/claude -p "1"`;按空格切分、不经 shell 执行,单次超时 120s |
| `GLM_CA_CERT_FILE` | 否 | 追加自定义 CA 证书(PEM)的文件路径 |
| `TZ` | 否 | 时区,默认 `Asia/Shanghai`(二进制已内嵌 tzdata,容器内同样生效) |

## 续期机制(`-refresh`)

每轮流程:查询 `TOKENS_LIMIT.nextResetTime` → 未到期则一次性睡到到期后 3 秒内触发(不提前——窗口内的请求计入旧窗口,无法续期;+3s 抵消本机时钟偏快)→ 执行续期命令 → 等 30s 重查验证,以 `nextResetTime > 触发时刻` 判定新窗口 → 未通过则每 30s 重试触发,上限 5 次;耗尽或查询失败睡 60s 冷却后进入下一轮。任何单点失败只记日志,进程不退出;SIGINT/SIGTERM 优雅停止。

## 构建

```bash
go test ./...        # 运行全部测试
./build.sh           # 编译并复制到 ~/bin
docker compose build # 构建容器镜像(distroless 静态二进制)
```

## Docker 部署

```bash
export ZHIPU_API_KEY="你的APIKey"
docker compose up -d
```

默认 compose 配置为查询模式(每次 `docker compose run` 执行一次查询,`restart: unless-stopped` 适合常驻)。如需容器内常驻续期,取消 `docker-compose.yml` 中 `command: ["-refresh"]` 的注释,**并且必须**同时设置 `GLM_REFRESH_COMMAND` 指向镜像内存在的命令——distroless 镜像内没有默认续期命令依赖的宿主机 `claude`,否则续期会因命令失败无限重试。

## 项目结构

```
cmd/kit-glm-refresh/ 入口:参数解析、模式分发、信号处理
cmd/kit-glm-menubar/ macOS 菜单栏入口(cgo 调 AppKit,仅 darwin,内嵌 5h 窗口自动续期)
internal/config/     环境变量加载与监控地址推导
internal/client/     HTTP 客户端构建与配额接口请求、宽松解析
internal/output/     文本 / JSON 两种渲染
internal/refresh/    续期常驻循环(依赖注入,便于单测)
openspec/            行为规格(spec 与实现有争议时以此为准)
```

## 菜单栏(macOS)

```bash
./build.sh                       # 同时构建两个二进制到 ~/bin
~/bin/kit-glm-menubar            # 菜单栏显示 GLM 用量百分比,默认每 1 分钟刷新
GLM_MENU_INTERVAL=3 ~/bin/kit-glm-menubar  # 每 3 分钟刷新(任意正整数分钟)
```

环境变量与查询模式一致(`ZHIPU_API_KEY` 必填)。启动即内嵌 `-refresh` 的到点续期循环(同一个 `refresh.RunLoop`):5h 窗口到期自动执行 `GLM_REFRESH_COMMAND` 续窗口,验证失败有界重试;菜单栏标题每 `GLM_MENU_INTERVAL` 分钟刷新。悬浮提示显示套餐名与重置时间;菜单含「退出」(⌘Q);SIGINT/SIGTERM 退出时自动清理图标。
