# OpsFlow

OpsFlow 是一个基于 Go 的轻量级云原生运维自动化与工作流平台：用**顺序工作流**编排对 Kubernetes、Prometheus、Jenkins 的只读检查动作，在应用发布后自动核验发布结果，并把每一步的输入、输出、状态落库，形成可追溯的执行记录。

- 想了解工具参数、API 与配置全表：见 [docs/REFERENCE.md](docs/REFERENCE.md)
- 想部署上线：见 [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)

## 项目用途

### 解决什么问题

应用经 Jenkins 构建并部署到 Kubernetes 之后，通常需要人工逐项确认：Deployment 是否滚动完成、Pod 是否全部 Ready、容器是否反复重启、Prometheus 里的错误率/CPU/内存是否正常、这次发布对应的 Jenkins 构建是否成功。这些检查分散在不同系统，依赖人工点开页面，既难标准化，也难追溯。

OpsFlow 把这类检查抽象为**工作流**：一条工作流包含若干顺序步骤，每个步骤调用一个只读工具，按顺序执行，逐步传递数据，并记录每次执行的结果。

### 典型使用方式

| 使用方式 | 入口 | 说明 |
| --- | --- | --- |
| 发布后自动核验 | Jenkins Webhook | Jenkins 构建完成后回调 `POST /api/v1/webhooks/jenkins`，验签、解析 Job/Build/应用/环境后自动提交对应工作流 run，同一 `job + build_number` 幂等去重 |
| 手动 / CI 触发 | HTTP API | 通过 `POST /api/v1/workflows` 定义工作流、`POST /api/v1/workflows/{id}/runs` 提交执行，再用 `GET /api/v1/runs/{id}` 轮询结果 |

围绕发布核验，仓库内置了三类能力：

- **发布就绪等待**：`kubernetes.release_check` 轮询 Deployment，直到副本数、Pod Ready、容器重启次数与 Rollout 状态全部满足（或超时返回结构化失败）
- **发布指标验证**：`prometheus.metrics_check` 多次采样应用可用性、HTTP 5xx 错误率、CPU、内存，按阈值与可选发布前基线判定
- **故障定位**：`kubernetes.diagnose` 一次聚合 Deployment / Pod / Event，识别 CrashLoopBackOff、ImagePullBackOff、OOMKilled、Readiness Probe 失败、副本不足、Rollout 失败等信号

### 当前边界

- **只读**：只查询 K8s / Prometheus / Jenkins，不 apply、不重启 Pod、不触发 Jenkins 构建
- **不含审批与回滚**：不做自动修复，也不替人做发布决策
- **顺序工作流**：第一版只支持按顺序执行的步骤，不支持 DAG、条件分支或并行
- **无内置鉴权与 TLS、无消息队列**：管理 API 需置于可信内网或反向代理之后（见 [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)）

## 工作流数据流向

### 总体流向

```text
  Jenkins ──────▶ POST /api/v1/webhooks/jenkins ──┐  HMAC-SHA256 验签
  （发布完成）                                     │  → 解析事件（job/build/应用/环境/状态）
                                                  │  → release_events 原子占位去重
                                                  │  → 按 job_workflows / workflow_id 选定工作流
                                                  │
  运维 / CI ────▶ POST /api/v1/workflows[/{id}/runs]  工作流定义 JSON 校验后入库；
  （定义 / 触发）                                    提交 run 时快照 steps / input / max_execution_time
                                                  │
                                                  ▼
                                    ┌───────────────────────────────┐
                                    │ PostgreSQL                    │
                                    │  workflows / workflow_runs    │◀──────────────┐
                                    │  step_runs / release_events   │               │
                                    └───────────────┬───────────────┘               │
                                                    │ PENDING run 的 ID 进入进程内队列 │ 每步状态、输出、
                                                    ▼                               │ attempts 写回
                                    ┌───────────────────────────────┐               │
                                    │ Worker（并发 1、队列缓冲 16）   │               │
                                    │ 启动时：PENDING 重入队          │               │
                                    │         RUNNING 标记 FAILED    │               │
                                    └───────────────┬───────────────┘               │
                                                    ▼                               │
                                    ┌───────────────────────────────┐               │
                                    │ WorkflowExecutor：按顺序执行    │───────────────┘
                                    │ StepExecutor：单步超时 / 重试   │
                                    └───────────────┬───────────────┘
                                                    │ ToolRegistry.Execute
                          ┌─────────────────────────┼─────────────────────────┐
                          ▼                         ▼                         ▼
                  Kubernetes API             Prometheus HTTP API         Jenkins REST API
                  （client-go 只读）          （只读查询）                （只读查询）

          每一步的输入 = 上一步的输出 + 本步 config（同名键由 config 覆盖）
          执行结果通过 GET /api/v1/runs/{id} 与 /runs/{id}/steps 查询
```

### 按阶段说明

1. **事件入口（Jenkins Webhook）**
   `POST /api/v1/webhooks/jenkins` 读取原始请求体（上限 1 MiB），用 `jenkins.webhook_secret` 校验 `X-Hub-Signature-256` HMAC-SHA256 签名；验签通过后解析出 `job_name`、`build_number`、`application`、`environment`、`status`、`build_url`。未启用 `release.enabled` 时只返回事件摘要，不触发任何工作流。

2. **去重与工作流选择**
   启用自动触发后，以 `release_events.dedup_key = jenkins:<job>:<build_number>` 为主键原子占位（`INSERT ... ON CONFLICT DO NOTHING`），重复事件直接返回 `duplicate: true`；仅当构建状态匹配 `release.trigger_on_status`（默认 `SUCCESS`）时触发；优先按 `release.job_workflows[job]` 选择工作流，否则用 `release.workflow_id`。工作流不存在、已禁用或提交失败时回滚占位，允许后续重试。

3. **创建 run 与入队**
   无论来自 Webhook 还是 `POST /api/v1/workflows/{id}/runs`，最终都由 Worker 将 `PENDING` run 写入 `workflow_runs`：快照工作流的 `steps`，带上 `input`（Webhook 触发时含 `job_name`、`build_number`、`application`、`environment`、`status`、`build_url`、`dedup_key`）与 `max_execution_time`，随后把 run ID 放入进程内带缓冲 channel 并立即返回，HTTP 请求不等待执行完成。channel 只做通知，任务状态始终以数据库为准。

4. **步骤执行与数据传递**
   Worker 消费 run ID 后交给 `WorkflowExecutor`：run 置为 `RUNNING`，步骤按定义顺序逐个执行。每个步骤创建 `step_runs` 记录（`PENDING` → `RUNNING` → 终态）。**步骤输入 = 上一步输出 + 本步 `config`**（同名键由 `config` 覆盖；第一步的“上一步输出”即 run 的 `input`），因此上一步查询结果可以直接被下一步使用，也可以被 `config` 固定参数覆盖。执行时由 `ToolRegistry` 查找工具并校验输入，`StepExecutor` 为每次尝试叠加步骤 `timeout`。

5. **外部系统调用**
   工具按命名空间选择对应的只读客户端：`kubernetes.*` 走 client-go 查询 Deployment / ReplicaSet / Pod / Event，`prometheus.*` 走 HTTP API 执行 PromQL 或指标采样，`jenkins.*` 走 REST API 查询 Job / Build / 控制台日志。错误按类型分为业务错误（参数错误、资源不存在、权限不足等，不重试）与系统错误（超时、5xx、网络错误，可按 `retry` / `retry_interval` 重试）。

6. **状态回落与结果查询**
   每个步骤结束时把状态、输出、错误信息与实际尝试次数写回 `step_runs`，并把输出作为下一步输入；`on_failure: fail`（默认）终止后续步骤，`on_failure: skip` 记录失败后继续但整条 run 最终仍为 `FAILED`。全部步骤完成、失败或被取消后，`workflow_runs` 写入终态（`SUCCESS` / `FAILED` / `CANCELLED`）与 `finished_at`。客户端通过 `GET /api/v1/runs/{id}`、`GET /api/v1/runs/{id}/steps` 读取状态、载荷与每步输出。

7. **超时、取消与恢复**
   `max_execution_time` 为整条 run 叠加总截止时间（覆盖所有步骤、重试与重试间隔）；`POST /api/v1/runs/{id}/cancel` 可取消执行中的 run（置 `CANCELLED`），排队中的 `PENDING` run 直接标记 `CANCELLED`。进程优雅停机时会取消在途 run（置 `CANCELLED`）；异常崩溃遗留的 `RUNNING` run 在下次启动时标记为 `FAILED` 且不自动重跑，`PENDING` 的 run 会重新入队。

### 一个发布验证工作流的数据流示例

```yaml
name: release-verify
max_execution_time: 2m
steps:
  - id: readiness
    tool: kubernetes.release_check
    timeout: 90s
    config:
      deployment: deploy-app
      namespace: prod
  - id: metrics
    tool: prometheus.metrics_check
    timeout: 60s
    config:
      namespace: prod
      samples: 3
      baseline_lookback_seconds: 600
  - id: diagnosis
    tool: kubernetes.diagnose
    timeout: 15s
    on_failure: skip
    config:
      deployment: deploy-app
      namespace: prod
```

- Jenkins 回调触发时，run 的 `input` 带入 `job_name` / `build_number` 等事件字段；`readiness` 步骤的 `config` 覆盖其查询参数，输出结构化检查结果（`healthy`、`checks`、`failed_checks`）。
- `readiness` 的输出整体成为 `metrics` 步骤的输入底稿，`metrics` 的 `config` 中的阈值、采样参数会覆盖同名键（未识别的键会被工具忽略）；Webhook 触发带入的 `job_name`、`build_number`、`application`、`environment` 等事件字段同样保留在每一步的输入记录中。
- 每一步的输出都保存在 `step_runs.output`，即使步骤超时或返回 `healthy: false` 也能在运行记录中查到，供后续汇总（Phase 4.4）使用。

> 步骤间输出会整体合并传递，连续使用同一类工具时注意上一步输出中的字段（如 `query`）可能与下一步参数冲突，详见 [docs/INTEGRATION_TEST.md](docs/INTEGRATION_TEST.md)。

## 快速开始

环境要求：Go 1.22 或更高版本。

```bash
make run                      # 默认读取 configs/config.yaml，监听 :8080
# 或：go run ./cmd/server -config configs/config.yaml
```

验证健康检查：

```bash
curl http://127.0.0.1:8080/healthz   # {"status":"ok"}
curl http://127.0.0.1:8080/readyz    # {"status":"ready"}
```

数据库（PostgreSQL）与迁移：

```bash
OPSFLOW_DATABASE_DSN='postgres://user:password@localhost:5432/opsflow?sslmode=disable' make migrate
```

- `database.dsn` 为空时服务仍可启动，但工作流 API 全部返回 `503`。
- Kubernetes / Prometheus / Jenkins 工具默认不注册，需在配置中将对应 `*.enabled` 设为 `true` 并填好连接信息（见 `configs/config.example.yaml`）。
- Webhook 需配置 `jenkins.webhook_secret`，自动触发需 `release.enabled: true` 及工作流映射。

## 接口与工具速览

### HTTP 端点

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/healthz` / `/readyz` | 存活 / 就绪探测（不检查数据库） |
| `POST` | `/api/v1/workflows` | 创建工作流（JSON 定义与 YAML Schema 字段一致） |
| `GET` | `/api/v1/workflows` | 列出工作流 |
| `GET` | `/api/v1/workflows/{id}` | 查询单个工作流 |
| `POST` | `/api/v1/workflows/{id}/runs` | 提交异步执行，返回 `run_id` |
| `GET` | `/api/v1/runs/{id}` | 查询运行状态与载荷 |
| `GET` | `/api/v1/runs/{id}/steps` | 查询步骤执行记录与输出 |
| `POST` | `/api/v1/runs/{id}/cancel` | 取消排队或执行中的 run |
| `POST` | `/api/v1/webhooks/jenkins` | 接收 Jenkins 发布事件（HMAC-SHA256 验签） |

### 内置工具

| 命名空间 | 工具 | 用途 |
| --- | --- | --- |
| Kubernetes | `kubernetes.deployment_status` / `pod_status` / `pod_events` / `rollout_status` | 查询 Deployment、Pod、事件与滚动状态 |
| Kubernetes | `kubernetes.diagnose` | 聚合故障识别结果（7 类异常信号） |
| Kubernetes | `kubernetes.release_check` | 轮询等待发布就绪 |
| Prometheus | `prometheus.query` / `query_range` | 即时 / 区间 PromQL 查询（含内置模板） |
| Prometheus | `prometheus.metrics_check` | 多次采样 + 阈值/基线判定发布指标 |
| Jenkins | `jenkins.job_status` / `build_status` / `build_log` | 查询 Job、Build 与控制台日志 |

工具输入输出、错误分类与配置字段全表见 [docs/REFERENCE.md](docs/REFERENCE.md)。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [docs/REFERENCE.md](docs/REFERENCE.md) | 详细参考：工具参数与输出、工作流 Schema、执行引擎与失败处理、Worker、API、配置全表、已知限制 |
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | 部署指南：构建、数据库迁移、配置与凭据、K8s RBAC、systemd、Nginx、验收、升级回滚与故障排查 |
| [docs/DATA_MODEL.md](docs/DATA_MODEL.md) | 数据模型、状态枚举、表结构与字段 |
| [docs/INTEGRATION_TEST.md](docs/INTEGRATION_TEST.md) | 集成测试夹具、场景与真实基础设施测试套件 |
| [docs/DEVELOPMENT_LOG.md](docs/DEVELOPMENT_LOG.md) | 开发日志与各阶段验证记录 |
| [examples/](examples/) | 工作流 YAML 示例（`deployment-check.yaml`、`release-verify.yaml`） |

## 当前限制（摘要）

- 无内置 HTTP 鉴权与 TLS；无工作流更新/删除接口与分页接口。
- `/readyz` 不检查数据库连接状态。
- Worker 并发固定为 1、队列缓冲 16，未配置化；高发布频率下 run 会排队执行。
- 工具默认不注册；`release_check` / `metrics_check` 的结果只在步骤输出中，健康汇总结论待 Phase 4.4 实现。
- K8s / Prometheus / Jenkins 工具与集成测试目前通过 fake clientset 与 `httptest.Server` 验证，尚未在真实基础设施上端到端运行；完整限制清单见 [docs/REFERENCE.md](docs/REFERENCE.md) 末尾。
