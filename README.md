# OpsFlow

OpsFlow 是一个基于 Go 的轻量级云原生运维自动化与工作流平台。当前仓库已实现 **Phase 1.1：项目初始化**、**Phase 1.2：数据模型定义**、**Phase 1.3：数据库**，以及 **Phase 1.4：统一工具接口**。

## 当前能力

- Go Module 项目骨架
- 基于 `net/http` 的 HTTP 服务
- YAML 配置文件加载与环境变量覆盖
- 基于 `slog` 的结构化日志
- 健康检查端点：
  - `GET /healthz`
  - `GET /readyz`
- 数据模型：`Workflow`、`WorkflowRun`、`Step`、`StepRun`，以及共享状态枚举和 JSON 序列化规则
- PostgreSQL 连接池、Migration 命令与三个实体的 Repository CRUD
- 统一 `Tool` 接口、`ToolRegistry`、可选参数校验、执行超时与 `ToolError` 统一错误结构
- 可配置的 Mock Tool（用于测试）
- SIGINT / SIGTERM 优雅关闭

当前仓库不包含工作流引擎、Kubernetes / Prometheus / Jenkins 集成，也未将工具注册到 HTTP 服务。

## 环境要求

- Go 1.22 或更高版本

## 快速开始

在项目根目录执行：

```bash
make run
```

服务默认监听 `:8080`。也可直接指定配置文件：

```bash
go run ./cmd/server -config configs/config.yaml
```

验证健康检查：

```bash
curl http://127.0.0.1:8080/healthz
curl http://127.0.0.1:8080/readyz
```

预期响应：

```json
{"status":"ok"}
```

```json
{"status":"ready"}
```

非 GET 请求会返回 `405 Method Not Allowed`。

## 数据模型

Phase 1.2 定义了 `Workflow`、`WorkflowRun`、`Step`、`StepRun` 结构体、共享状态枚举与 JSON 规则。字段说明、关联关系和规划中的表结构见 [docs/DATA_MODEL.md](docs/DATA_MODEL.md)。

## 数据库

数据库通过 `database.dsn` 配置；留空时服务仍可启动，但不会初始化数据库连接。

应用 Migration：

```bash
OPSFLOW_DATABASE_DSN='postgres://user:password@localhost:5432/opsflow?sslmode=disable' make migrate
```

Migration 文件位于 `migrations/`，当前包含 `workflows`、`workflow_runs`、`step_runs` 三张表。表结构说明见 [docs/DATA_MODEL.md](docs/DATA_MODEL.md)。

三个 Repository 均提供基础 CRUD：

- `WorkflowRepository`：`Create` / `GetByID` / `List` / `Update` / `Delete`
- `WorkflowRunRepository`：`Create` / `GetByID` / `ListByWorkflowID` / `Update` / `Delete`
- `StepRunRepository`：`Create` / `GetByID` / `ListByRunID` / `Update` / `Delete`

`Create` 要求调用方提供实体 ID，本阶段不实现 ID 生成。未找到记录返回 `repository.ErrNotFound`。

## 工具接口

Phase 1.4 定义了统一工具接口与注册器（位于 `internal/tools`）：

```go
type Tool interface {
    Name() string
    Description() string
    Execute(ctx context.Context, input map[string]any) (map[string]any, error)
}
```

- `ToolRegistry`：提供 `Register`、`Get`、`Names`、`Execute`；`Execute` 依次完成查找、参数校验、超时控制与调用。
- 可选接口 `InputValidator`（`ValidateInput`）：实现它的工具会在执行前校验输入。
- 统一错误 `ToolError`：包含 `Category`（`invalid_input` / `not_found` / `timeout` / `execution` / `internal`）、工具名、消息与底层错误；支持 `errors.Is` 判断 `ErrToolNotFound`、`ErrInvalidInput`、`ErrTimeout`。
- `internal/tools/mock`：可配置输出、错误、延迟和必填参数的 Mock Tool，仅用于测试。

目前工具尚未注册到 HTTP 服务，也未接入真实 K8s / Prometheus / Jenkins。

## 配置

默认配置文件为 `configs/config.yaml`，模板为 `configs/config.example.yaml`。

配置文件路径优先级：

1. 命令行参数 `-config`
2. 环境变量 `OPSFLOW_CONFIG`
3. 默认值 `configs/config.yaml`

配置字段与环境变量覆盖关系：

| YAML 字段 | 环境变量 | 默认值 |
| --- | --- | --- |
| `server.addr` | `OPSFLOW_SERVER_ADDR` | `:8080` |
| `server.read_timeout_seconds` | `OPSFLOW_SERVER_READ_TIMEOUT_SECONDS` | `5` |
| `server.write_timeout_seconds` | `OPSFLOW_SERVER_WRITE_TIMEOUT_SECONDS` | `10` |
| `server.idle_timeout_seconds` | `OPSFLOW_SERVER_IDLE_TIMEOUT_SECONDS` | `60` |
| `server.shutdown_timeout_seconds` | `OPSFLOW_SERVER_SHUTDOWN_TIMEOUT_SECONDS` | `10` |
| `log.level` | `OPSFLOW_LOG_LEVEL` | `info` |
| `log.format` | `OPSFLOW_LOG_FORMAT` | `json` |
| `database.dsn` | `OPSFLOW_DATABASE_DSN` | 空（禁用数据库） |
| `database.max_open_conns` | `OPSFLOW_DATABASE_MAX_OPEN_CONNS` | `10` |
| `database.max_idle_conns` | `OPSFLOW_DATABASE_MAX_IDLE_CONNS` | `5` |
| `database.conn_max_lifetime_seconds` | `OPSFLOW_DATABASE_CONN_MAX_LIFETIME_SECONDS` | `300` |

支持的日志级别：`debug`、`info`、`warn`、`error`。  
支持的日志格式：`json`、`text`。

示例：

```bash
OPSFLOW_SERVER_ADDR=127.0.0.1:9090 OPSFLOW_LOG_FORMAT=text make run
```

## 常用命令

```bash
make build   # 构建二进制到 bin/opsflow
make run     # 启动开发服务器
make test    # 运行单元测试
make lint    # 运行 go vet
make migrate # 应用数据库 Migration（需设置 DSN）
make clean   # 删除构建产物
```

## 目录结构

```text
opsflow/
├── cmd/
│   ├── migrate/main.go
│   └── server/main.go
├── internal/
│   ├── api/
│   │   ├── handler/
│   │   └── router/
│   ├── config/
│   ├── database/
│   ├── model/
│   ├── repository/
│   └── tools/
│       └── mock/
├── configs/
├── docs/
├── migrations/
├── Makefile
├── go.mod
└── README.md
```

## 已知限制

- `/readyz` 当前不检查数据库连接状态。
- Repository 集成测试需要 `OPSFLOW_TEST_DATABASE_DSN`；未设置时会跳过。
- 优雅关闭逻辑已实现，但 Windows Git Bash 下未能验证信号触发。
- 尚未实现工作流 API、ID 生成和任务执行。
- 工具接口仅通过测试验证，尚未注册到 HTTP 服务或接入真实基础设施。
