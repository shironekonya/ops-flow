# OpsFlow

OpsFlow 是一个基于 Go 的轻量级云原生运维自动化与工作流平台。当前仓库已实现 **Phase 1.1：项目初始化** 与 **Phase 1.2：数据模型定义**。

## 当前能力

- Go Module 项目骨架
- 基于 `net/http` 的 HTTP 服务
- YAML 配置文件加载与环境变量覆盖
- 基于 `slog` 的结构化日志
- 健康检查端点：
  - `GET /healthz`
  - `GET /readyz`
- 数据模型：`Workflow`、`WorkflowRun`、`Step`、`StepRun`，以及共享状态枚举和 JSON 序列化规则

当前仓库不包含数据库、工作流引擎、工具注册、Kubernetes / Prometheus / Jenkins 集成。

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

当前只定义模型，尚未接入数据库、编写 Migration 或实现 Repository。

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
| `log.level` | `OPSFLOW_LOG_LEVEL` | `info` |
| `log.format` | `OPSFLOW_LOG_FORMAT` | `json` |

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
make clean   # 删除构建产物
```

## 目录结构

```text
opsflow/
├── cmd/server/main.go
├── internal/
│   ├── api/
│   │   ├── handler/
│   │   └── router/
│   ├── config/
│   └── model/
├── configs/
├── docs/
├── Makefile
├── go.mod
└── README.md
```

## 已知限制

- `/readyz` 当前不检查数据库或外部系统，因为尚未引入这些依赖。
- 数据模型尚未落库；Migration 与 Repository 属于 Phase 1.3。
- 服务未实现优雅停机；该能力属于后续持久化阶段。
- 尚未实现 API 鉴权、工作流执行、Tool 接口和任务执行。
