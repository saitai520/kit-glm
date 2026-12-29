# Go 工程结构整理 — 设计

日期：2026-11-20
状态：已批准

## 意图

把平铺在仓库根目录的单 `package main` 代码整理成通用 Go 工程结构，行为零变化。

## 布局

```
kit-glm-refresh/
├── go.mod                  # module kit-glm-refresh 不变
├── main.go                 # package main：main()、runOnce、runRefresh
├── main_test.go
├── internal/
│   ├── config/             # LoadConfig、Config（config_test.go）
│   ├── client/             # FetchQuota、QuotaStatus、newHTTPClient（client_test.go）
│   ├── output/             # RenderText、RenderJSON（output_test.go）
│   └── refresh/            # RunRefreshCommand、RunLoop（refresh_test.go）
├── Dockerfile              # COPY go.mod main.go internal/ + go build .
└── build.sh                # go build .
```

## 已定决策

- main.go 留在仓库根目录（用户指定），`go build .` 直接可用。
- 其余代码按职责拆四个 `internal/` 包：config / client / output / refresh。
- main.go 中的编排逻辑（runOnce、runRefresh）留在 main 包，不另设 internal/app——项目太小，过度分层。
- newHTTPClient 从 main.go 挪入 internal/client。
- 依赖方向：main → config/client/output/refresh；client 定义 QuotaStatus，output 依赖它。
- Dockerfile、build.sh 同步修正 COPY / build 路径。

## 非目标

- 不改任何运行行为、输出格式、CLI 参数。
- 不引入新依赖。

## 验收

- `go vet ./...`、`go test ./...` 全绿。
- 原测试文件随代码迁移，逻辑不改。
- Dockerfile 构建路径正确（COPY 覆盖所有源码）。
