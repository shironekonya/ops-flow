# OpsFlow 参考手册

本文件汇集 OpsFlow 的详细技术参考：当前能力清单、数据库与 Migration、工具接口与各工具参数/输出、工作流定义与执行引擎、失败处理、Worker、HTTP API、配置字段全表与已知限制。项目用途与工作流数据流向见 [README.md](../README.md)，生产部署步骤见 [DEPLOYMENT.md](DEPLOYMENT.md)。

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
- 工作流 YAML Schema 解析、字段与工具名称校验、顺序步骤模型转换
- `WorkflowExecutor` / `StepExecutor`：顺序执行、状态更新、输入输出传递、执行记录持久化、上下文取消与超时控制
- `Worker`：异步任务提交与消费、并发控制、重复任务保护、状态查询、启动恢复、单任务取消与优雅停机
- 失败处理：可配置重试与重试间隔、工作流最大执行时间、失败终止 / 失败跳过、业务与系统错误区分、取消执行
- 工作流 HTTP API：8 个端点覆盖创建、查询、提交执行、步骤查询、报告查询与取消
- Kubernetes 只读工具（基于 client-go）：`kubernetes.deployment_status`、`kubernetes.pod_status`、`kubernetes.pod_events`、`kubernetes.rollout_status`、`kubernetes.diagnose`、`kubernetes.release_check`（轮询等待发布就绪）
- Kubernetes 故障识别：7 类异常信号（Pending、CrashLoopBackOff、ImagePullBackOff、OOMKilled、Readiness Probe 失败、副本数不足、Deployment 发布失败）与聚合诊断
- Prometheus 只读查询工具（基于 HTTP API）：`prometheus.query`、`prometheus.query_range`、`prometheus.metrics_check`，含 PromQL 模板、查询超时、结果归一化与发布指标验证
- Jenkins 只读查询工具（基于 REST API）：`jenkins.job_status`、`jenkins.build_status`、`jenkins.build_log`，含 Build Number 自动关联与日志长度截断
- Jenkins Webhook 接收端点：`POST /api/v1/webhooks/jenkins`，基于 HMAC-SHA256 签名校验来源
- 集成测试：一份 YAML 工作流串联三类工具，验证统一调度与异常透传；含可选真实基础设施测试套件
- 发布事件接入：从已验签的 Jenkins Webhook 提取 Job/Build/应用/环境，关联工作流并自动触发，基于 `release_events` 去重键实现幂等
- 发布检查：`kubernetes.release_check` 轮询 Deployment 直到副本数、Pod Ready、容器重启次数与 Rollout 状态全部满足，支持可配置的轮询间隔与等待超时
- 指标验证：`prometheus.metrics_check` 多次采样应用可用性、HTTP 错误率、CPU、内存，按可配置阈值判定，支持发布前后基线对比与无指标数据识别
- 健康报告（Phase 4.4）：run 进入终态后由 Worker Observer 回调汇总步骤输出，按确定性规则判定 `passed` / `failed` 并持久化到 `health_reports`，通过 `GET /api/v1/runs/{id}/report` 查询
- 结果通知（Phase 4.5）：按 `notify.*` 配置异步推送健康报告到通用 Webhook（HMAC 签名）、企业微信群机器人、企业微信应用消息与 SMTP 邮件，单渠道失败隔离
- SIGINT / SIGTERM 优雅关闭（停机时等待异步通知发送完成）

当前仓库不包含审批与回滚；Kubernetes / Prometheus / Jenkins 工具默认不注册，需分别配置 `kubernetes.enabled: true`（具备可用 kubeconfig）、`prometheus.enabled: true`（配置 `prometheus.url`）与 `jenkins.enabled: true`（配置 `jenkins.url`）；Webhook 端点需配置 `jenkins.webhook_secret` 才可用，自动触发工作流需 `release.enabled: true`。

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

## 部署

生产部署（构建产物、PostgreSQL 初始化与迁移、配置与凭据、K8s 只读 RBAC、systemd 托管、Nginx 反向代理、验收、升级回滚与故障排查）见 [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)。

## 数据模型

Phase 1.2 定义了 `Workflow`、`WorkflowRun`、`Step`、`StepRun` 结构体、共享状态枚举与 JSON 规则。字段说明、关联关系和规划中的表结构见 [docs/DATA_MODEL.md](docs/DATA_MODEL.md)。

## 数据库

数据库通过 `database.dsn` 配置；留空时服务仍可启动，但不会初始化数据库连接。

应用 Migration：

```bash
OPSFLOW_DATABASE_DSN='postgres://user:password@localhost:5432/opsflow?sslmode=disable' make migrate
```

Migration 文件位于 `migrations/`，按顺序为 `000001`（三张基础表）、`000002`（`workflow_runs` 的执行载荷列 `steps`、`input`）、`000003`（`workflow_runs.max_execution_time`、`step_runs.attempts`）、`000004`（`workflows.max_execution_time`）、`000005`（`release_events` 发布事件去重表）、`000006`（`health_reports` 健康报告表）。表结构说明见 [docs/DATA_MODEL.md](docs/DATA_MODEL.md)。

四个 Repository 均提供基础 CRUD：

- `WorkflowRepository`：`Create` / `GetByID` / `List` / `Update` / `Delete`
- `WorkflowRunRepository`：`Create` / `GetByID` / `ListByWorkflowID` / `Update` / `Delete`
- `StepRunRepository`：`Create` / `GetByID` / `ListByRunID` / `Update` / `Delete`
- `HealthReportRepository`：`Save`（按 `run_id` 幂等 upsert）/ `GetByRunID`（不存在返回 `repository.ErrNotFound`）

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

## 工作流定义

Phase 2.1 在 `internal/workflow` 定义了顺序工作流的 YAML Schema，示例见 [examples/deployment-check.yaml](examples/deployment-check.yaml)：

```yaml
name: deployment-check
max_execution_time: 2m
steps:
  - id: check-pods
    tool: kubernetes.pod_status
    timeout: 30s
    retry: 2
    retry_interval: 1s
    on_failure: fail
  - id: check-metrics
    tool: prometheus.query
    timeout: 30s
  - id: evaluate
    tool: workflow.evaluate
    timeout: 10s
    on_failure: skip
```

- 顶层字段：`name`（必填）、`description`、`version`、`max_execution_time`（可选，整条工作流的执行上限，如 `2m`）。
- 步骤字段：`id`（必填且唯一）、`name`、`tool`（`<namespace>.<name>` 小写格式）、`config`（可选对象）、`retry`（默认 0）、`retry_interval`（默认 0）、`on_failure`（`fail` 默认 / `skip`）、`timeout`（必填，如 `30s`）。
- 步骤按 YAML 列表顺序执行；第一版不支持 DAG 或条件分支。
- `Parse` / `ParseFile` 拒绝未知字段，并汇总所有校验错误；`ValidateTools` 可额外校验工具是否已注册；`ToModel` 转换为 `model.Workflow`。

## 执行引擎

Phase 2.2 在 `internal/executor` 实现了顺序工作流执行引擎：

- `StepExecutor`：通过 `ToolRegistry` 执行单个步骤，每次尝试叠加 `step.Timeout`；系统错误按 `retry` / `retry_interval` 重试，返回实际尝试次数。
- `WorkflowExecutor`：接收 `ExecuteRequest{RunID, WorkflowID, Steps, Input, MaxExecutionTime}`，按步骤顺序执行：
  - 每步输入 = 上一步输出与该步 `Config` 的合并（冲突时 `Config` 覆盖）；
  - 创建并更新 `WorkflowRun` 与每个 `StepRun` 的状态（`PENDING` → `RUNNING` → `SUCCESS` / `FAILED` / `CANCELLED`），并记录 `attempts`；
  - `on_failure: fail`（默认）终止后续步骤；`on_failure: skip` 记录失败后继续，整条 run 最终仍为 `FAILED`；
  - `ctx` 取消始终终止执行并标记 `CANCELLED`；超时/工具错误标记 `FAILED`。
- 持久化依赖 `WorkflowRunStore` / `StepRunStore` 两个窄接口，现有 `*repository.*Repository` 直接满足。

目前仅通过内存存储单元测试验证，尚未接入真实数据库运行。

## 失败处理

Phase 2.4 在 `internal/executor` 与 `internal/worker` 实现失败处理：

- **错误分类**：`ClassifyError` 映射为 `business` / `system` / `cancelled`。`invalid_input`、`not_found`、`execution` 属于业务错误（确定性失败，不重试）；`timeout`、`internal` 属于系统错误（可重试）；无法判定的错误保守归为业务错误，避免重复执行副作用。`StepFailure` 支持 `errors.Is` 判断 `ErrBusinessFailure` / `ErrSystemFailure` / `ErrCancelledFailure`。
- **重试**：总尝试次数 = `retry + 1`；每次尝试独立叠加步骤超时，重试间隔可被 ctx 取消。`StepRun.Attempts` 记录实际尝试次数。
- **最大执行时间**：`max_execution_time` 为整条 run 叠加 deadline（覆盖所有步骤、重试与重试间隔）；`0` 表示不设额外上限。
- **取消执行**：`Worker.Cancel(ctx, runID)` 取消执行中的 run（executor 持久化 `CANCELLED`），或把排队中的 `PENDING` run 直接标记为 `CANCELLED`；终态任务返回 `ErrRunNotCancellable`。

失败策略不做指数退避，也不实现审批与回滚。

## Worker

Phase 2.3 在 `internal/worker` 实现了异步 Worker：

- `Submit(ctx, SubmitRequest{WorkflowID, Steps, Input, MaxExecutionTime, RunID?})` 将 `PENDING` run 及其步骤/输入/最大执行时间快照持久化后立即返回 Run ID，不等待执行。
- 固定数量的消费者 goroutine 从带缓冲 channel 消费 Run ID（Channel 仅作进程内通知，任务状态保存在数据库）。
- `Status(ctx, runID)` 查询持久化状态；`Cancel(ctx, runID)` 取消单个任务；重复提交同一 Run ID 返回 `ErrDuplicateRun`。
- `Start(ctx)` 启动恢复：重新入队 `PENDING` run，把上次进程崩溃遗留的 `RUNNING` run 标记为 `FAILED`（不自动重跑）。
- `Stop(ctx)` 取消在途执行并等待消费者退出，停机后拒绝新提交。

`cmd/server` 在 `database.dsn` 非空时装配 Repository、ToolRegistry、StepExecutor、WorkflowExecutor 与 Worker，并随服务启动/停止；`database.dsn` 为空时跳过数据库与 Worker，API 端点返回 `503 Service Unavailable`。

## 工作流 API

Phase 2.5 在 `internal/api/handler` 与 `internal/api/router` 实现了 7 个端点；Phase 4.4 追加健康报告查询端点（共 8 个）：

| 方法 | 路径 | 说明 | 成功状态码 |
| --- | --- | --- | --- |
| `POST` | `/api/v1/workflows` | 创建工作流（JSON 定义，见下） | `201` |
| `GET` | `/api/v1/workflows` | 列出所有工作流 | `200` |
| `GET` | `/api/v1/workflows/{id}` | 查询单个工作流 | `200` |
| `POST` | `/api/v1/workflows/{id}/runs` | 提交异步执行，返回 `run_id` | `201` |
| `GET` | `/api/v1/runs/{id}` | 查询运行状态与载荷 | `200` |
| `GET` | `/api/v1/runs/{id}/steps` | 查询该 run 的步骤执行记录 | `200` |
| `GET` | `/api/v1/runs/{id}/report` | 查询该 run 的健康报告（尚未生成返回 `404`） | `200` |
| `POST` | `/api/v1/runs/{id}/cancel` | 取消运行中或排队中的 run | `200` |

创建工作流请求体与 [工作流 YAML Schema](#工作流定义) 字段一致，例如：

```json
{
  "name": "deployment-check",
  "max_execution_time": "2m",
  "steps": [
    {"id": "check-pods", "tool": "kubernetes.pod_status", "timeout": "30s", "retry": 2, "retry_interval": "1s"},
    {"id": "evaluate", "tool": "workflow.evaluate", "timeout": "10s", "on_failure": "skip"}
  ]
}
```

- 服务端生成 `wf-<hex>` 工作流 ID；`POST /runs` 的请求体可选 `{"input": {...}, "run_id": "..."}`，`run_id` 省略时由 Worker 生成。
- 校验与错误：`400` 参数/定义非法、`404` 资源不存在、`405` 方法不允许、`409` 重复 `run_id` 或任务不可取消、`503` 未配置数据库、`500` 内部错误；除 `405`（由标准库路由生成）外均返回 `{"error":"..."}`。
- 端到端流程通过 `httptest` 与内存存储验证（创建 → 执行 → 查询 run/steps → 取消）；尚未在真实 PostgreSQL 上运行。

## Kubernetes 工具

Phase 3.1～3.2 基于 client-go 实现了 5 个只读查询工具，Phase 4.2 追加发布检查工具（位于 `internal/k8sclient` 与 `internal/tools/kubernetes`），统一返回 snake_case 的 `map[string]any`：

| 工具 | 输入 | 输出要点 |
| --- | --- | --- |
| `kubernetes.deployment_status` | `deployment`（必填）、`namespace` | 副本数、Ready/Available、Conditions、关联 ReplicaSet、`faults` |
| `kubernetes.pod_status` | `pod` 或 `deployment` 或 `label_selector`、`namespace` | PodPhase、Ready、容器重启次数与 Waiting 原因、每 pod 故障码与顶层 `faults` |
| `kubernetes.pod_events` | `pod` 或 `deployment`、`namespace`、`limit` | Events 的 Type/Reason/Message/Count/时间戳，按时间倒序 |
| `kubernetes.rollout_status` | `deployment`（必填）、`namespace` | Generation、副本进度、Progressing/Complete、`rollout_status`、`faults` |
| `kubernetes.diagnose` | `deployment`（必填）、`namespace`、`limit` | 聚合 Deployment/Pods/Events，`healthy`、`fault_count`、`faults`、事件摘要 |
| `kubernetes.release_check` | `deployment`（必填）、`namespace`、`timeout_seconds`、`interval_seconds`、`max_restarts` | 轮询等待发布就绪：`healthy`、`status`（`ready`/`timeout`）、`timed_out`、`attempts`、`elapsed_ms`、`checks`、`failed_checks`、副本/Rollout/Pod 摘要 |

- `namespace` 省略时使用配置默认值（默认取 kubeconfig 上下文命名空间，否则 `default`），也可按调用覆盖。
- 错误映射：权限不足与资源不存在归为业务错误（`CategoryExecution`，不重试）；API 超时归为系统错误（`CategoryTimeout`，可重试）；其余为 `CategoryInternal`。
- 仅做只读查询，不做写操作、自动修复或重启 Pod。
- 测试使用 client-go 的 `fake` clientset 覆盖正常输出、输入校验、namespace 覆盖、资源不存在、权限不足、超时与故障注入；尚未在真实 K3s 集群验证。

### 故障识别（Phase 3.2）

`internal/tools/kubernetes/diagnosis.go` 提供纯函数 `DetectPodFaults` / `DetectDeploymentFaults`，每条故障含 `code`、`severity`（`error` / `warning`）、`resource`、`message`：

| Code | 识别条件 | Severity |
| --- | --- | --- |
| `POD_PENDING` | Pod 处于 `Pending` 阶段 | `warning` |
| `CRASH_LOOP_BACK_OFF` | 容器 Waiting 原因为 `CrashLoopBackOff` | `error` |
| `IMAGE_PULL_BACK_OFF` | 容器 Waiting 原因为 `ImagePullBackOff` / `ErrImagePull` | `error` |
| `OOM_KILLED` | 容器终止原因为 `OOMKilled` 或退出码 `137` | `error` |
| `READINESS_PROBE_FAILED` | 容器运行中但未 Ready，或 Ready Condition 消息含 `readiness probe` | `warning` |
| `REPLICAS_INSUFFICIENT` | 期望副本数 > 0 且 Ready 或 Available 不足 | `error` |
| `DEPLOYMENT_ROLLOUT_FAILED` | `Progressing=False` 或 `ReplicaFailure=True` | `error` |

`faults` 以追加方式进入 `pod_status`、`deployment_status`、`rollout_status`；`kubernetes.diagnose` 一次查询并汇总 Deployment 与全部 Pod 的故障，`healthy` 为 `fault_count == 0`。

### 发布检查（Phase 4.2）

`kubernetes.release_check` 在发布后轮询等待目标 Deployment 达到就绪状态，每轮检查 7 项（`checks` 中每项含 `id`、`passed`、`message`）：

| Check ID | 通过条件 |
| --- | --- |
| `generation_observed` | `status.observedGeneration >= metadata.generation` |
| `desired_replicas` | `status.replicas == spec.replicas` |
| `updated_replicas` | `status.updatedReplicas >= spec.replicas` |
| `available_replicas` | `status.availableReplicas >= spec.replicas` |
| `pods_ready` | 匹配 Deployment selector 的非终止 Pod 全部 Ready，且 Ready 数量不少于期望副本数 |
| `restart_count` | 单个 Pod 容器重启总数不超过 `max_restarts` |
| `rollout_complete` | `rollout_status == complete`（期望副本为 0 时要求 generation 已观察且无残留副本） |

- 可配置参数：`timeout_seconds`（默认 `60`）、`interval_seconds`（默认 `2`，最小 `0.001`）、`max_restarts`（默认 `5`）；也可由工作流步骤 `config` 传入。
- 全部通过立即返回 `healthy: true`、`status: "ready"`；等待超时返回 `healthy: false`、`status: "timeout"`、`timed_out: true` 与 `failed_checks`（结构化检查失败，不抛工具错误，便于 Phase 4.4 汇总报告，也避免 executor 重试导致等待时间翻倍）。
- 工具执行上下文按 `timeout_seconds + 15s` 余量派生，若工作流 step `timeout` 更短则以 step 为准；step 超时会按 `CategoryTimeout` 返回错误。
- 资源不存在、权限不足等 API 错误仍按既有分类返回；仅做只读检查，不自动修复或重启任何资源。
- 测试使用 fake clientset 覆盖正常 Ready、副本不足超时、轮询后变为 Ready、重启次数超阈值、Rollout stalled、期望副本为 0、终止中 Pod 忽略、输入校验与错误分类；并在集成测试中经 `WorkflowExecutor` 调度验证，尚未在真实 K3s 集群验证。

## Prometheus 工具（Phase 3.3 / 4.3）

Phase 3.3 基于 Prometheus HTTP API（`/api/v1/query`、`/api/v1/query_range`）实现了 2 个只读工具，Phase 4.3 追加发布指标验证工具（位于 `internal/promclient` 与 `internal/tools/prometheus`），统一返回 snake_case 的 `map[string]any`：

| 工具 | 输入 | 输出要点 |
| --- | --- | --- |
| `prometheus.query` | `query` 或 `template`（二选一）、`time`、`template_vars`、`timeout_seconds` | `query`、`result_type`、`result`、`count`、`timestamp` |
| `prometheus.query_range` | `query` 或 `template`、`start`、`end`、`step`、`template_vars`、`timeout_seconds` | 同上并含 `start`、`end`、`step` |
| `prometheus.metrics_check` | `namespace`、`labels`、`thresholds`、`samples`、`sample_interval_seconds`、`baseline_time` / `baseline_lookback_seconds`、`baseline_tolerance`、`timeout_seconds` | `healthy`、`status`、`reason`、`metrics`（每项含采样统计、阈值/基线判定与 `reason`）、`failed_metrics`、`no_data_metrics`、`summary`、`baseline` |

- `result` 为归一化序列数组，每项含 `metric`（标签映射）与 `values`（`timestamp` / `value` 采样点数组）；`vector` 每序列 1 点、`matrix` 每序列多点，另支持 `scalar` / `string`。非有限值（NaN、±Inf）以字符串返回，保证 JSON 可序列化。
- `time` / `start` / `end` 支持 RFC3339 或 Unix 秒；`step` 为 Prometheus 时长（如 `15s`、`1m`）。`timeout_seconds` 可覆盖客户端默认超时。
- 内置 PromQL 模板（`internal/tools/prometheus/templates.go`）：`up`、`http_error_rate`、`container_cpu_usage`、`container_memory_usage`（working set 内存，单位 MiB），可通过 `template_vars` 注入标签过滤（标签名校验、值转义防注入）。例如 `{"template":"http_error_rate","template_vars":{"namespace":"ops"}}`。
- 认证支持 Basic（`username` / `password`）或 Bearer（`bearer_token`），二者互斥。
- 错误映射：`400` 归为业务错误（`CategoryInvalidInput`，不重试）；`401` / `403` / `404` 归为业务错误（`CategoryExecution`，不重试）；请求超时、`408` / `504` 归为系统错误（`CategoryTimeout`，可重试）；`429` / `5xx` 与网络错误归为 `CategoryInternal`（可重试）。
- 测试使用 `httptest.Server` 覆盖三类重点指标、Query/QueryRange 解析、模板渲染与转义、空结果、超时、认证头与 HTTP 错误分类；尚未在真实 Prometheus 实例验证。

### 指标验证（Phase 4.3）

`prometheus.metrics_check` 在一次调用内对发布后的应用做多次采样，按阈值与可选基线判定指标健康情况，输出结构化结果（`healthy`、`status`、`failed_metrics`、`no_data_metrics`），不抛业务错误，便于 Phase 4.4 汇总：

| 指标 | 模板 / 单位 | 默认阈值 | 判定 |
| --- | --- | --- | --- |
| `availability` | `up` / `ratio` | `availability_min: 1` | 可用实例数 / 实例总数 ≥ 阈值 |
| `http_error_rate` | `http_error_rate` / `ratio` | `http_error_rate_max: 0.05` | 5xx 错误率 ≤ 阈值 |
| `cpu` | `container_cpu_usage` / `cores` | `cpu_max: 1` | 5 分钟 CPU 使用核数 ≤ 阈值 |
| `memory` | `container_memory_usage` / `MiB` | `memory_max_mib: 512` | working set 内存（MiB）≤ 阈值 |

- 输入（均可由步骤 `config` 传入）：`namespace` 与 `labels`（标签过滤，`namespace` 会合并进标签）、`thresholds`（上述四个阈值键，未知键与非法值报 `invalid_input`）、`samples`（默认 3，范围 1～20）、`sample_interval_seconds`（默认 2，范围 0.001～3600）、`timeout_seconds`（单次查询超时覆盖）。
- 多次采样：每轮依次查询四个指标，取有限样本的**中位数**与阈值比较（样本数为偶数时取中间两值均值），并输出 `sample_values`、`min`、`max`、`mean`、`median`、`data_points`、`missing_samples`；单次瞬时尖峰不会导致失败。
- 基线对比：`baseline_time`（RFC3339 或 Unix 秒）或 `baseline_lookback_seconds`（相对当前时间回看，二选一）启用基线查询，每个指标在基线时刻查询一次，并在 `metrics[].baseline` 输出 `value`、`delta`、`change_ratio`、`evaluated`、`degraded`。可选 `baseline_tolerance`（相对变化容忍度，如 `0.2` 表示 20%）启用硬性对比：max 类指标超过 `baseline * (1 + tolerance)` 或 availability 低于 `baseline * (1 - tolerance)` 判 `baseline_degraded`；未配置容忍度时只报告不判定；基线无数据或基线为 0 时跳过相对判定并在结果中说明。
- 无指标数据：查询返回空结果或非有限值（NaN/±Inf）不作为工具错误，该样本记为缺失；若某指标所有样本均缺失，标记 `status: "no_data"`、`value: null`，计入 `no_data_metrics` 且整体 `healthy: false`；`availability` 中非有限序列按不可用计入分母。Prometheus API 错误仍按既有分类返回（5xx 可重试）。
- 整体 `status`：`passed`（全部通过）、`failed`（存在阈值或基线失败）、`no_data`（无失败但存在无数据指标）；`metrics[].reason` 为 `ok` / `threshold_exceeded` / `baseline_degraded` / `threshold_exceeded,baseline_degraded` / `no_data`。阈值判定与基线判定均为确定性规则，不引入动态阈值或机器学习。
- 执行上下文按「采样等待 + 最坏查询次数 × 单次查询超时 + 15s」派生，step `timeout` 更短时以 step 为准；仅做只读查询。
- 测试覆盖阈值内/超阈值、自定义阈值、多次采样抗尖峰（中位数）、无数据/NaN、基线对比（恶化/容忍内/可用性下降/基线无数据/零基线/仅报告）、lookback、输入校验与 API 错误分类；并在集成测试中经 `WorkflowExecutor` 验证，尚未在真实 Prometheus 实例验证。

## Jenkins 工具（Phase 3.4）

Phase 3.4 基于 Jenkins REST API 实现了 3 个只读工具（位于 `internal/jenkinsclient` 与 `internal/tools/jenkins`），统一返回 snake_case 的 `map[string]any`：

| 工具 | 输入 | 输出要点 |
| --- | --- | --- |
| `jenkins.job_status` | `job`（必填，可含 folder 路径如 `folder/app`） | 名称、URL、color、buildable、最近构建号与 builds 摘要 |
| `jenkins.build_status` | `job`（必填）、`build_number`（可选，省略时自动取最新构建号） | number、result、building、duration_ms、timestamp、parameters |
| `jenkins.build_log` | `job`（必填）、`build_number`（可选）、`max_bytes`（可选） | `log`、`truncated`、`total_bytes`、`returned_bytes` |

- `job` 支持 folder 路径（如 `folder/app` → `/job/folder/job/app/...`），逐段转义。
- `build_number` 省略时先查 Job 的 `lastBuildNumber` 再查对应 Build，从而把「发布任务是否完成」关联到具体 Build。
- 控制台日志默认限制 64 KiB（`jenkins.max_log_bytes`），工具可用 `max_bytes` 覆盖（上限 1 MiB）；超长时保留**尾部**并标记 `truncated: true`。
- 认证使用 Basic Auth（用户名 + API Token，二者同时设置或同时留空），凭据不出现在日志与错误信息中。
- 错误映射：`400` → `CategoryInvalidInput`；`401` / `403` / `404` → `CategoryExecution`（凭据错误与资源不存在，不重试）；请求超时、`408` / `504` → `CategoryTimeout`；`429` / `5xx` 与网络错误 → `CategoryInternal`。
- 测试使用 `httptest.Server` 覆盖 3 个工具、Build Number 自动关联、日志截断、凭据错误与分类、输入校验；尚未在真实 Jenkins 实例验证。
- 第一版只做查询与接收事件，不触发 Jenkins 构建。

### Webhook 接收

`POST /api/v1/webhooks/jenkins` 接收 Jenkins Webhook 事件并校验来源：

- 使用 `jenkins.webhook_secret` 对原始请求体计算 HMAC-SHA256，校验头 `X-Hub-Signature-256: sha256=<hex>`（常量时间比较）；签名缺失或错误返回 `401`，未配置 secret 返回 `503`。
- 校验通过后返回 `200` 与标准化事件摘要（`received`、`job`、`build_number`、`status`、`url`）；请求体上限 1 MiB。
- 仅接收事件，不触发构建、不持久化、不把 secret 写入日志。

## 集成测试（Phase 3.5）

`internal/integration` 通过一份 YAML 工作流串联 Kubernetes / Prometheus / Jenkins 三个真实工具适配器，验证统一调度与异常透传；测试夹具、场景映射与真实基础设施套件的运行方式见 [docs/INTEGRATION_TEST.md](docs/INTEGRATION_TEST.md)，串联示例见 [examples/release-verify.yaml](examples/release-verify.yaml)。

- 默认集成测试基于 fake clientset 与 `httptest.Server`，无需外部服务：`go test -count=1 ./internal/integration/...`。
- 可选真实基础设施套件通过 `OPSFLOW_INTEGRATION_*` 环境变量启用，未设置时自动跳过。

## 发布事件接入（Phase 4.1）

`POST /api/v1/webhooks/jenkins` 在验签通过后，若 `release.enabled: true` 会自动触发 OpsFlow 工作流（位于 `internal/release` 与 `internal/model/release.go`）：

- **事件提取**：从 Jenkins Webhook 载荷解析 `job_name`、`build_number`、`application`、`environment`、`status`、`build_url`；应用/环境可来自顶层字段、`build.parameters`（`APP_NAME`/`APPLICATION`/`ENV`/`ENVIRONMENT`），否则从 job 名推断。
- **触发条件**：仅当构建状态匹配 `release.trigger_on_status`（默认 `SUCCESS`，大小写不敏感）时触发；否则返回 `200` + `triggered:false` + `reason`。
- **关联工作流**：优先 `release.job_workflows[job]` 映射，否则使用默认 `release.workflow_id`。
- **去重**：`release_events.dedup_key = jenkins:<job>:<build_number>`（主键），通过 `INSERT ... ON CONFLICT DO NOTHING` 原子占位；重复事件返回 `200` + `duplicate:true`，不重复提交 run；工作流不存在/禁用或提交失败时回滚占位，允许重试。
- **run 输入**：包含 `job_name`、`build_number`、`application`、`environment`、`status`、`build_url`、`dedup_key`，供后续发布检查步骤使用。
- 不引入事件总线或消息队列，不触发 Jenkins 构建。

## 健康报告（Phase 4.4）

run 进入终态后，Worker 通过 `Observer`（`worker.RunObserver`）回调 `report.Service.RunFinished`，同步构建报告并写入 `health_reports`，再由独立 goroutine 异步触发通知。实现位于 `internal/report`、`internal/model/report.go` 与 `internal/repository/health_report.go`。

- **触发时机**：`SUCCESS` / `FAILED` / `CANCELLED` 三种终态都会生成报告；排队中的 run 被取消时由 `Worker.Cancel` 直接触发，执行中的 run 由 consumer 在 executor 返回后触发；回调使用独立的 10 秒超时 context，不受 run 取消与停机影响。
- **确定性规则**：不评分、不调用 LLM，结果只有 `passed` / `failed`。硬性失败条件：
  - run 为 `FAILED`（或 `SUCCESS` 但存在失败步骤）；
  - run 为 `CANCELLED`；
  - 任一 `kubernetes.release_check` 输出 `healthy=false`；
  - 任一 `kubernetes.diagnose` 输出 `healthy=false`；
  - 任一 `prometheus.metrics_check` 输出 `healthy=false`（含 `no_data`）；
  - run 为 `SUCCESS` 但没有任何可识别的健康检查输出（`no_health_checks`）。
- **原因码**：`run_failed`、`run_cancelled`、`kubernetes_unhealthy`、`diagnosis_unhealthy`、`prometheus_unhealthy`、`no_health_checks`，每项带中文说明。
- **报告结构**（`report.Report`）：`run_id`、`workflow_id`、`run_status`、`result`、`healthy`、`reasons[]`、`release`（从 run `input` 提取的 `job_name` / `build_number` / `build_status` / `build_url` / `application` / `environment`）、`started_at`、`finished_at`、`duration_ms`、`kubernetes`（发布检查与诊断汇总）、`prometheus`（指标检查、失败指标值/阈值、无数据指标）、`failed_steps[]`、`summary`（中文一句话结论）、`generated_at`。
- **步骤顺序**：按 `run.Steps` 的定义顺序排序，不依赖数据库返回顺序；输出同时兼容内存中的 `map[string]any` 与 JSON 往返后的 `map[string]any`（`[]any` / `float64`）。
- **持久化**：`health_reports` 以 `run_id` 为主键，`report JSONB` 保存完整报告，`Save` 使用 `ON CONFLICT (run_id) DO UPDATE` 幂等覆盖；报告生成或保存失败只记日志，不影响通知与其他流程。
- **查询**：`GET /api/v1/runs/{id}/report` 返回保存的报告 JSON；未生成返回 `404 {"error":"report not found"}`；未配置数据库返回 `503`。

## 结果通知（Phase 4.5）

`internal/notify` 实现 `report.Notifier`，由 `notify.*` 配置控制（默认 `enabled: false`）：

- **过滤**：仅当 `notify.enabled: true` 且 run 终态在 `notify.on_status` 中（大小写不敏感，默认 `SUCCESS`、`FAILED`，可加 `CANCELLED`）时发送。
- **分发方式**：每个渠道使用独立的超时 context 依次发送，单渠道失败只记录日志，不阻断其他渠道；`Notify` 异步执行并带 panic 恢复；`Service.Wait()` 供测试与优雅停机等待发送完成。
- **渠道**（按配置字段自动启用，只配置其中一个也可工作）：
  - **通用 Webhook**（`notify.webhook.url`）：`POST` JSON 信封 `{event:"workflow.report", sent_at, title, result, summary, report}`；`notify.webhook.secret` 非空时附加请求头 `X-OpsFlow-Signature: sha256=<HMAC-SHA256(secret, body) 十六进制>`；要求响应 2xx。
  - **企业微信群机器人**（`notify.wecom.group_webhook_url`）：`POST {"msgtype":"markdown","markdown":{"content":"..."}}`，校验响应 `errcode == 0`；markdown 内容按 UTF-8 边界截断至 4000 字节（截断时追加 `...(内容已截断)`）。
  - **企业微信应用消息**（`notify.wecom.app.*`）：先用 `corp_id` + `corp_secret` 调 `GET /cgi-bin/gettoken` 获取 `access_token` 并在内存缓存（TTL 为 `expires_in` 减 5 分钟余量），再 `POST /cgi-bin/message/send` 发送 `markdown` 消息（含 `touser` / `toparty` / `totag` / `agentid`）；markdown 上限 2000 字节；遇 `errcode` 40014 / 42001（token 无效或过期）强制刷新 token 重试一次，其他错误不重试；错误信息不包含 `corp_secret`。
  - **SMTP 邮件**（`notify.smtp.*`）：标准库 `net/smtp` 发送纯文本 UTF-8 邮件（正文 base64，主题 RFC 2047 Q 编码，正文复用 IM 渠道的报告 Markdown，上限 64 KiB）；`security` 支持 `ssl`（隐式 TLS，QQ 邮箱 465）、`starttls`（如 587）与 `none`（仅本地测试）；`port` 默认 465，`security` 为空时 465 推断为 `ssl`、其他端口推断为 `starttls`；`from` 省略时默认等于 `username`（仅取邮箱地址部分）；`to` 支持多个收件人，逐个执行 `RCPT TO`；使用 `AUTH PLAIN` 认证，错误信息不包含 `password`。QQ 邮箱需使用 SMTP 授权码而非登录密码。
- **消息内容**：标题为「OpsFlow 发布验证通过/失败 - <job>」或通用 run 标题，正文含工作流、Run、执行状态、结论、耗时、应用/环境/构建/构建链接、摘要、失败原因、Kubernetes 检查与诊断、Prometheus 指标（失败指标值/阈值、无数据）、失败步骤及报告详情接口路径。
- **启动校验**：`notify.enabled: true` 时至少配置一个渠道；`notify.timeout_seconds` 必须大于 0；Webhook URL 需为 http/https；`on_status` 仅允许 `SUCCESS` / `FAILED` / `CANCELLED`（大小写不敏感、自动去重）；企业微信应用凭据必须成套（`corp_id` + `corp_secret` + 正整数 `agent_id` + 至少一个接收人 `to_user` / `to_party` / `to_tag`）；SMTP 任一字段出现时要求 `host`、`username`、`password` 与至少一个 `to` 收件人齐全，端口 1～65535，`from` 与每个收件人需为合法邮箱地址，`security` 仅允许 `ssl` / `starttls` / `none`。
- 通知为尽力投递，不重试、不落发送记录表；不内置个人微信推送（个人微信无官方机器人接口，可经第三方中转或本地模拟验证）。
- **本地模拟接收端**：`go run ./cmd/mock-webhook -addr 127.0.0.1:18080 -secret <secret>` 启动本地 HTTP 接收端，校验 `X-OpsFlow-Signature` 并打印通知信封与摘要；将 `notify.webhook.url` 指向 `http://127.0.0.1:18080/hook` 即可离线验证通知链路（`-quiet` 仅打印摘要，未配置 `-secret` 时跳过验签）。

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
| `kubernetes.enabled` | `OPSFLOW_KUBERNETES_ENABLED` | `false` |
| `kubernetes.kubeconfig` | `OPSFLOW_KUBERNETES_KUBECONFIG` | 空（默认发现规则） |
| `kubernetes.namespace` | `OPSFLOW_KUBERNETES_NAMESPACE` | 空（kubeconfig 上下文或 `default`） |
| `kubernetes.timeout_seconds` | `OPSFLOW_KUBERNETES_TIMEOUT_SECONDS` | `10` |
| `prometheus.enabled` | `OPSFLOW_PROMETHEUS_ENABLED` | `false` |
| `prometheus.url` | `OPSFLOW_PROMETHEUS_URL` | 空（启用时必须设置） |
| `prometheus.username` | `OPSFLOW_PROMETHEUS_USERNAME` | 空 |
| `prometheus.password` | `OPSFLOW_PROMETHEUS_PASSWORD` | 空 |
| `prometheus.bearer_token` | `OPSFLOW_PROMETHEUS_BEARER_TOKEN` | 空（与 username 互斥） |
| `prometheus.timeout_seconds` | `OPSFLOW_PROMETHEUS_TIMEOUT_SECONDS` | `10` |
| `jenkins.enabled` | `OPSFLOW_JENKINS_ENABLED` | `false` |
| `jenkins.url` | `OPSFLOW_JENKINS_URL` | 空（启用时必须设置） |
| `jenkins.username` | `OPSFLOW_JENKINS_USERNAME` | 空 |
| `jenkins.api_token` | `OPSFLOW_JENKINS_API_TOKEN` | 空（与 username 同时设置或同时留空） |
| `jenkins.webhook_secret` | `OPSFLOW_JENKINS_WEBHOOK_SECRET` | 空（Webhook 端点不启用） |
| `jenkins.timeout_seconds` | `OPSFLOW_JENKINS_TIMEOUT_SECONDS` | `10` |
| `jenkins.max_log_bytes` | `OPSFLOW_JENKINS_MAX_LOG_BYTES` | `65536` |
| `release.enabled` | `OPSFLOW_RELEASE_ENABLED` | `false` |
| `release.workflow_id` | `OPSFLOW_RELEASE_WORKFLOW_ID` | 空 |
| `release.job_workflows` | —（仅 YAML） | 空 |
| `release.trigger_on_status` | `OPSFLOW_RELEASE_TRIGGER_ON_STATUS` | `SUCCESS` |
| `notify.enabled` | `OPSFLOW_NOTIFY_ENABLED` | `false` |
| `notify.on_status` | `OPSFLOW_NOTIFY_ON_STATUS`（逗号分隔） | `SUCCESS,FAILED` |
| `notify.timeout_seconds` | `OPSFLOW_NOTIFY_TIMEOUT_SECONDS` | `10` |
| `notify.webhook.url` | `OPSFLOW_NOTIFY_WEBHOOK_URL` | 空 |
| `notify.webhook.secret` | `OPSFLOW_NOTIFY_WEBHOOK_SECRET` | 空（不签名） |
| `notify.wecom.group_webhook_url` | `OPSFLOW_NOTIFY_WECOM_GROUP_WEBHOOK_URL` | 空 |
| `notify.wecom.app.corp_id` | `OPSFLOW_NOTIFY_WECOM_CORP_ID` | 空 |
| `notify.wecom.app.corp_secret` | `OPSFLOW_NOTIFY_WECOM_CORP_SECRET` | 空 |
| `notify.wecom.app.agent_id` | `OPSFLOW_NOTIFY_WECOM_AGENT_ID` | `0` |
| `notify.wecom.app.to_user` | `OPSFLOW_NOTIFY_WECOM_TO_USER` | `@all` |
| `notify.wecom.app.to_party` | `OPSFLOW_NOTIFY_WECOM_TO_PARTY` | 空 |
| `notify.wecom.app.to_tag` | `OPSFLOW_NOTIFY_WECOM_TO_TAG` | 空 |
| `notify.smtp.host` | `OPSFLOW_NOTIFY_SMTP_HOST` | 空 |
| `notify.smtp.port` | `OPSFLOW_NOTIFY_SMTP_PORT` | `465`（校验时补默认值） |
| `notify.smtp.username` | `OPSFLOW_NOTIFY_SMTP_USERNAME` | 空 |
| `notify.smtp.password` | `OPSFLOW_NOTIFY_SMTP_PASSWORD` | 空（推荐用环境变量注入，QQ 邮箱填授权码） |
| `notify.smtp.from` | `OPSFLOW_NOTIFY_SMTP_FROM` | 空（默认同 `username`） |
| `notify.smtp.to` | `OPSFLOW_NOTIFY_SMTP_TO`（逗号分隔） | 空 |
| `notify.smtp.security` | `OPSFLOW_NOTIFY_SMTP_SECURITY` | 空（465 默认 `ssl`，其他端口默认 `starttls`） |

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
│   ├── mock-webhook/main.go
│   └── server/main.go
├── internal/
│   ├── api/
│   │   ├── handler/
│   │   └── router/
│   ├── config/
│   ├── database/
│   ├── executor/
│   ├── integration/       # 集成测试（仅 *_test.go）
│   ├── jenkinsclient/
│   ├── k8sclient/
│   ├── model/
│   ├── notify/            # 第三方通知渠道（Webhook / 企业微信 / SMTP 邮件）
│   ├── promclient/
│   ├── release/
│   ├── report/            # 健康报告构建、持久化与通知分发
│   ├── repository/
│   ├── tools/
│   │   ├── jenkins/
│   │   ├── kubernetes/
│   │   ├── mock/
│   │   └── prometheus/
│   ├── worker/
│   └── workflow/
├── configs/
├── docs/
├── examples/
├── migrations/
├── Makefile
├── go.mod
└── README.md
```

## 已知限制

- `/readyz` 当前不检查数据库连接状态。
- Repository 集成测试需要 `OPSFLOW_TEST_DATABASE_DSN`；未设置时会跳过。
- 优雅关闭逻辑已实现，但 Windows Git Bash 下未能验证信号触发。
- 尚未实现 HTTP 鉴权、工作流更新/删除接口、分页与持久化 ID 序列生成器；405 响应由标准库路由生成（纯文本），非 JSON。
- Jenkins Webhook 可验签并自动触发工作流（需 `release.enabled: true`），但不持久化 Kafka/消息队列、不触发 Jenkins 构建。
- Worker 的 Run ID 由 `crypto/rand` 生成（进程内唯一，无持久化序列）。
- Kubernetes / Prometheus / Jenkins 工具默认不注册；`kubernetes.enabled: true` 但 kubeconfig 不可用、`prometheus.enabled: true` 但 URL 无效，或 `jenkins.enabled: true` 但 URL 无效时服务启动报错退出。
- `release.enabled: true` 时需同时配置 `jenkins.webhook_secret` 与 `release.workflow_id` / `release.job_workflows`；发布事件去重依赖 `release_events` 表（需应用 `000005` Migration）。
- `kubernetes.release_check` 为请求内无状态轮询，不持久化轮询进度、不做自动修复；等待超时以 `healthy: false` 结构化结果返回，由 Phase 4.4 健康报告汇总为整条发布工作流的结论。
- `prometheus.metrics_check` 使用固定指标的确定性阈值与中位数聚合，不做动态阈值或告警规则管理；无指标数据按 `no_data` 计入不健康，基线对比仅在配置 `baseline_tolerance` 且基线非 0 时参与失败判定；结果不持久化，由 Phase 4.4 从步骤输出汇总。
- 健康报告为确定性规则汇总，不评分、不自动修复；`health_reports` 依赖 `000006` Migration，本机无真实 PostgreSQL 未验证迁移应用；报告仅按 run 终态生成一次，不提供历史版本或重算接口。
- 通知支持通用 Webhook、企业微信群机器人、企业微信应用消息与 SMTP 邮件四类渠道，不内置个人微信推送；异步尽力投递，失败只记日志、不重试、无发送记录表；企业微信渠道仅用 `httptest.Server` 验证，SMTP 渠道仅用本地假 SMTP 服务器验证，均未接入真实外部服务测试。
- 未注册工具的 run 会失败（业务错误，不重试）。
- Kubernetes 工具与故障识别仅通过 fake clientset 故障注入测试验证，尚未在真实 K3s 集群读取资源；Prometheus 与 Jenkins 工具及集成测试仅通过 `httptest.Server` 验证，尚未在真实实例查询；可选真实基础设施测试套件需 `OPSFLOW_INTEGRATION_*` 环境变量启用。执行引擎、Worker、工作流 API 与 Schema 尚未接入真实数据库运行。
