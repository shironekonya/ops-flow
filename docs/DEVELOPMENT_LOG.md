# Development Log

## 当前进度

- 当前阶段：阶段四 发布验证工作流
- 当前任务：Phase 4.4 健康报告 + Phase 4.5 结果通知（含 SMTP 邮件渠道与本地模拟 Webhook，已完成）
- 最后完成日期：2026-12-28
- Git Commit：67b123094d1abbf1e2340881d904de47607c8182

## 已完成

### Phase 1.1 项目初始化

- [x] 初始化 Go Module
- [x] 创建项目目录
- [x] 创建 HTTP Server
- [x] 实现配置加载
- [x] 支持 YAML 配置
- [x] 支持环境变量覆盖
- [x] 实现结构化日志
- [x] 实现 `/healthz`
- [x] 实现 `/readyz`
- [x] 创建 Makefile
- [x] 编写 README

### Phase 1.2 数据模型

- [x] 定义 `Workflow`、`WorkflowRun`、`Step`、`StepRun` 数据结构
- [x] 定义共享 `Status` 状态枚举
- [x] 定义 JSON 序列化规则
- [x] 定义数据库模型与关联
- [x] 编写模型测试

### Phase 1.3 数据库

- [x] 选择 GORM 作为 ORM，追加模型 `gorm` 标签与 `TableName()`
- [x] 扩展数据库与优雅关闭配置，支持 `OPSFLOW_*` 环境变量覆盖
- [x] 创建三张表的 up/down Migration
- [x] 实现 `internal/database` 连接池、Ping 和关闭
- [x] 实现 `cmd/migrate` 与 `make migrate`
- [x] 实现 `WorkflowRepository` 的 CRUD
- [x] 实现 `WorkflowRunRepository` 的 Create / GetByID / ListByWorkflowID / Update / Delete
- [x] 实现 `StepRunRepository` 的 Create / GetByID / ListByRunID / Update / Delete
- [x] 为 `Status` 追加 `driver.Valuer` / `sql.Scanner`，保证数据库读写都校验枚举
- [x] 接入 PostgreSQL 到 server，实现 SIGINT/SIGTERM 优雅关闭
- [x] 编写三个 Repository 的输入校验测试与真实 DB 集成测试

### Phase 1.4 工具接口

- [x] 定义统一 `Tool` 接口（Name / Description / Execute）
- [x] 定义可选 `InputValidator` 接口
- [x] 定义 `ToolError` 统一错误结构、错误分类与 sentinel 错误
- [x] 实现 `ToolRegistry`：注册、查找、名称列表、参数校验、执行超时与错误包装
- [x] 实现 `internal/tools/mock` 可配置 Mock Tool
- [x] 编写 Registry 与 Mock Tool 单元测试

### Phase 2.1 工作流定义

- [x] 定义 `Definition` / `StepSpec` YAML Schema
- [x] 为 `model.Duration` 追加 `UnmarshalYAML` / `MarshalYAML`
- [x] 实现 `Parse` / `ParseFile`（严格字段、汇总校验错误）
- [x] 实现字段校验、工具名称格式校验、步骤顺序与唯一 ID 校验
- [x] 实现 `ValidateTools`（对接 ToolRegistry）与 `ToModel`
- [x] 编写三步骤示例 `examples/deployment-check.yaml` 与解析测试

### Phase 2.2 执行引擎（WorkflowExecutor）

- [x] 实现 `StepExecutor`：通过 ToolRegistry 执行单步，叠加 step.Timeout 超时控制
- [x] 实现 `WorkflowExecutor`：顺序执行、状态更新、输入输出传递、执行记录持久化、上下文取消
- [x] 定义窄持久化接口 `WorkflowRunStore` / `StepRunStore`，现有 Repository 直接满足
- [x] 修正 `ToolError.Error()` 使其包含底层错误，便于执行记录诊断
- [x] 编写 11 个执行器单元测试（顺序执行、独立记录、输入输出传递、失败终止、取消、超时、持久化错误）

### Phase 2.3 Worker

- [x] `model.WorkflowRun` 追加 `Steps` / `Input` 执行载荷字段，新增 `000002` Migration
- [x] `WorkflowRunRepository` 追加 `ListByStatus`
- [x] `WorkflowExecutor` 抽取 `executeSteps`，新增 `ExecuteExisting`
- [x] 实现 `internal/worker`：Submit、消费循环、并发控制、状态查询、重复任务保护、优雅停机、启动恢复
- [x] 编写 8 个 Worker 单元测试（立即返回、后台执行、并发上限、去重、状态查询、启动恢复、停机）

### Phase 2.4 失败处理

- [x] 追加字段：`Step.RetryInterval` / `Step.OnFailure`、`StepRun.Attempts`、`WorkflowRun.MaxExecutionTime`，新增 `FailurePolicy` 枚举与严格 JSON 校验
- [x] `workflow.Definition` / `StepSpec` 增加 `max_execution_time` / `retry_interval` / `on_failure`，补齐校验与 `ToModel` 传递
- [x] 新增 `000003_add_failure_handling.up.sql`（up/down），并让 `StepRunRepository.Update` 写入 `attempts`
- [x] 修正 Migration 命名：`000002` / `000003` 补齐 `.up` 后缀，使其被 `ApplyMigrations` 实际执行（原命名不会生效）
- [x] 放宽 `model.Duration` 允许零值（可选字段需要），"必须为正"由 Schema 对 `timeout` 单独校验
- [x] 新增 `internal/executor/failure.go`：`FailureClass` 分类、`ClassifyError`、`StepFailure` 与 sentinel 错误
- [x] `StepExecutor` 实现重试次数、重试间隔、业务/系统错误判定、取消中断，返回实际尝试次数
- [x] `WorkflowExecutor` 实现失败终止 / 失败跳过、最大执行时间、attempts 落库；抽取 `withPersistTimeout`
- [x] `Worker` 增加 `running` 上下文表与 `Cancel`，覆盖执行中与排队中任务
- [x] 编写失败场景测试（错误分类、重试次数/间隔、业务错误不重试、超时、取消、skip/fail 策略、最大执行时间、attempts、Schema 新字段、Worker 取消）

### Phase 2.5 工作流 API

- [x] `model.Workflow` 追加 `MaxExecutionTime`，新增 `000004` Migration；`WorkflowRepository.Update` 追加该列
- [x] `workflow.Definition` / `StepSpec` 追加 JSON 标签，新增 `ParseJSON`（严格未知字段、复用 `Validate`）；`ToModel` 传递最大执行时间
- [x] 实现 `internal/api/handler/workflow.go` 的 7 个端点与窄接口依赖（WorkflowStore / RunStore / StepRunStore / Runner）
- [x] 统一错误映射：`404` 未找到、`409` 重复 run 或不可取消、`400` 校验错误、`503` 未配置数据库、`500` 内部错误
- [x] `router.New` 接入 7 个方法路由；`cmd/server` 在 DSN 非空时装配 Repository + 空 ToolRegistry + Executor + Worker 并启停，DSN 为空时 API 返回 `503`
- [x] 编写端到端 HTTP 测试（创建→执行→查询 run/steps→取消）、参数校验/404/405/409/503 测试
- [x] 真实服务冒烟：无 DB 时 `/healthz` 200、`/api/v1/workflows` 503、`DELETE /api/v1/workflows` 405

### Phase 3.1 Kubernetes 接入

- [x] 引入 `k8s.io/client-go` / `api` / `apimachinery` v0.31.4，固定间接依赖，维持 `go 1.22.0`
- [x] 新增 `internal/k8sclient`：kubeconfig / 默认发现 / in-cluster 初始化、默认 namespace（取 kubeconfig 上下文）、请求超时、统一 `ToolError` 错误映射，支持注入 `kubernetes.Interface`
- [x] 新增 `internal/tools/kubernetes`：4 个只读工具 `deployment_status`（含关联 ReplicaSet）、`pod_status`、`pod_events`、`rollout_status`，统一 snake_case 返回与输入校验，`RegisterAll` 注册
- [x] 扩展 `config.KubernetesConfig`（enabled / kubeconfig / namespace / timeout_seconds）与 `OPSFLOW_KUBERNETES_*` 覆盖
- [x] `cmd/server` 在 `kubernetes.enabled: true` 时初始化客户端并注册工具，失败则启动报错退出
- [x] 编写 fake clientset 测试（客户端初始化、错误分类、4 个工具正常输出、参数校验、namespace 覆盖、不存在/权限/超时）

### Phase 3.2 Kubernetes 故障识别

- [x] 新增纯函数 `internal/tools/kubernetes/diagnosis.go`：`Fault` 结构与 7 类故障 code，`DetectPodFaults` / `DetectDeploymentFaults`
- [x] 追加 `faults` 到 `pod_status`（每 pod 故障码 + 顶层汇总）、`deployment_status`、`rollout_status`
- [x] 新增聚合诊断工具 `kubernetes.diagnose`：一次查询 Deployment/Pods/Events，输出 `healthy`、`fault_count`、`faults`、事件摘要，并加入 `RegisterAll`
- [x] 编写故障注入测试（7 类故障、正常无故障、faults 字段接入、diagnose 聚合与校验）

### Phase 3.3 Prometheus 接入

- [x] 新增 `internal/promclient`：基于标准库 `net/http` 的 Prometheus HTTP API 客户端（`/api/v1/query`、`/api/v1/query_range`），支持 Basic / Bearer 认证、默认超时与调用方 deadline 覆盖、`vector`/`matrix`/`scalar`/`string` 结果归一化、统一 `ToolError` 错误映射
- [x] 新增 `internal/tools/prometheus`：`prometheus.query`、`prometheus.query_range` 与 `RegisterAll`，统一 snake_case 返回、输入校验、非有限值 JSON 安全处理
- [x] 新增 `templates.go`：内置 `up` / `http_error_rate` / `container_cpu_usage` 三个 PromQL 模板，`template_vars` 标签名校验与值转义防注入；`query` 与 `template` 二选一
- [x] 扩展 `config.PrometheusConfig`（enabled / url / username / password / bearer_token / timeout_seconds）与 `OPSFLOW_PROMETHEUS_*` 覆盖；`cmd/server` 在 `prometheus.enabled: true` 时初始化客户端并注册工具，失败则启动报错退出
- [x] 编写 `httptest.Server` 测试（三类重点指标、Query/QueryRange 解析、模板渲染与转义、空结果、超时、认证头、HTTP 错误分类与配置校验）

### Phase 3.4 Jenkins 接入

- [x] 新增 `internal/jenkinsclient`：基于标准库 `net/http` 的 Jenkins REST API 客户端（Job / Build / ConsoleText），Basic Auth、folder 路径逐段转义、默认超时与调用方 deadline 覆盖、日志长度尾部截断、统一 `ToolError` 错误映射；凭据不写入日志与错误信息
- [x] 新增 `internal/tools/jenkins`：`jenkins.job_status`、`jenkins.build_status`、`jenkins.build_log` 与 `RegisterAll`；`build_number` 省略时自动查 Job 的 `lastBuildNumber`；`max_bytes` 覆盖默认日志上限（1 MiB 封顶）
- [x] 新增 `internal/api/handler/jenkins.go`：`POST /api/v1/webhooks/jenkins`，HMAC-SHA256（`X-Hub-Signature-256`）常量时间签名校验、1 MiB 请求体上限、事件摘要响应；`router.New` 追加 webhooks 参数
- [x] 扩展 `config.JenkinsConfig`（enabled / url / username / api_token / webhook_secret / timeout_seconds / max_log_bytes）与 `OPSFLOW_JENKINS_*` 覆盖；`cmd/server` 在 `jenkins.enabled: true` 时初始化客户端并注册工具，Webhook handler 始终挂载（未配置 secret 时 503）
- [x] 编写 `httptest.Server` 测试（客户端、3 个工具、Build Number 关联、日志截断、凭据错误与分类、Webhook 签名校验与载荷校验、配置校验）

### Phase 3.5 集成测试

- [x] 新增 `internal/integration`（仅 `*_test.go`）：`testbed` 统一夹具，fake clientset + `httptest.Server` 模拟三基础设施，三个 `RegisterAll` 注册到同一 `ToolRegistry`，走 `workflow.Parse → ValidateTools → ToModel → WorkflowExecutor.Execute` 完整链路
- [x] 编写 10 个集成测试：`TestWorkflowChainsAllThreeTools`（一份 YAML 串联 K8s/Prometheus/Jenkins）、K8s 连接与 reactor 超时/权限、Prometheus 三重点指标与空结果、Jenkins Build/Log、超时与 `max_execution_time`、认证失败、资源不存在、畸形/500 响应与重试、`on_failure=skip` 跨工具
- [x] 新增可选真实基础设施套件 `live_test.go`（`OPSFLOW_INTEGRATION_*` 环境变量启用，未设置自动跳过，凭据仅从环境变量读取）
- [x] 修复集成中发现的缺陷：`internal/tools/prometheus/common.go` 的 `stringMap` 支持 YAML 解码的 `model.JSONObject` 类型 `template_vars`（原静默失效），新增 `TestTemplateVarsAcceptsJSONObject` 回归测试；未改动工具接口签名
- [x] 新增 `docs/INTEGRATION_TEST.md`（分层、场景映射、缺陷记录、运行方式）与 `examples/release-verify.yaml`

### Phase 4.1 发布事件接入

- [x] 新增 `internal/model/release.go`：`ReleaseEvent` 与 `ReleaseDedupKey(job, number)`（`jenkins:<job>:<number>`）、`Input()` 生成工作流输入
- [x] 新增 `migrations/000005_release_events.{up,down}.sql` 与 `internal/repository/release_event.go`（`Claim` 用 `ON CONFLICT DO NOTHING` 原子占位、`GetByDedupKey`、`Update`、`Delete`）
- [x] 新增 `internal/release`：纯函数 `ParseEvent`（提取 Job/Build/应用/环境/status/URL，支持顶层字段与 `build.parameters`、job 名推断）、`IsSuccessful`、`Trigger`（窄接口 `WorkflowStore`/`Runner`/`EventStore`，关联工作流、原子去重、提交 run、失败回滚占位、状态过滤）
- [x] 扩展 `JenkinsWebhookHandler.WithTrigger`（保留 2 参数构造函数兼容既有测试），响应追加 `triggered`/`duplicate`/`run_id`/`workflow_id`/`application`/`environment`/`dedup_key`/`reason`
- [x] 扩展 `config.ReleaseConfig`（enabled / workflow_id / job_workflows / trigger_on_status）与 `OPSFLOW_RELEASE_*`；`cmd/server` 在 `release.enabled: true` 时装配触发器并注入 Webhook
- [x] 编写测试：`model`、`release`（提取与触发 7 个用例）、`api/handler`（三项必测：正常触发、来源校验失败、重复去重 + 非成功状态）、`config`（默认值/覆盖/非法）、`integration` 端到端（验签 Webhook → 触发 → Worker 执行 → 重复去重）

### Phase 4.2 Kubernetes 发布检查

- [x] 新增 `kubernetes.release_check` 工具（`internal/tools/kubernetes/release_check.go`）：每轮获取 Deployment 并列出匹配 selector 的非终止 Pod，检查 `generation_observed`、`desired_replicas`、`updated_replicas`、`available_replicas`、`pods_ready`、`restart_count`、`rollout_complete` 共 7 项
- [x] 可配置参数：`timeout_seconds`（默认 60）、`interval_seconds`（默认 2，最小 0.001）、`max_restarts`（默认 5）；`namespace` 沿用默认与覆盖规则
- [x] 轮询与等待超时：循环检查直至全部通过或达到等待超时；超时返回结构化失败（`healthy:false`、`status:"timeout"`、`timed_out:true`、`failed_checks`），不抛工具错误；API 错误仍按既有分类返回
- [x] 扩展 `kubernetes.Tool`：新增可选 `validate` 与 `prepare` 上下文钩子；`release_check` 用 `timeout_seconds + 15s` 余量派生执行上下文，避免被客户端默认 10s 超时截断，step `timeout` 更短时以 step 为准
- [x] 编写测试：单元测试 7 个（正常 Ready、副本不足超时、轮询后 Ready、重启阈值、Rollout stalled、期望副本为 0 与终止中 Pod、输入校验与错误分类），集成测试 2 个（经 `WorkflowExecutor` 调度 ready 与 timeout 场景）；`tools_test` 工具名列表同步加入 `kubernetes.release_check`

### Phase 4.3 Prometheus 指标验证

- [x] 新增 `prometheus.metrics_check` 工具（`internal/tools/prometheus/metrics_check.go`）：一次调用内对 `availability`（`up`）、`http_error_rate`、`cpu`、`memory` 四个核心指标多次采样并判定
- [x] 新增内置模板 `container_memory_usage`（`sum(container_memory_working_set_bytes{...}) / 1048576`，单位 MiB）；`templates.go` 模板数由 3 增至 4
- [x] 阈值配置：`thresholds.availability_min`（默认 `1`）、`http_error_rate_max`（默认 `0.05`）、`cpu_max`（默认 `1` core）、`memory_max_mib`（默认 `512` MiB）；支持 `model.JSONObject` / `map[string]any`，拒绝未知键、负数、非数值与 `availability_min > 1`
- [x] 多次采样抗抖动：`samples`（默认 3，1～20）与 `sample_interval_seconds`（默认 2，0.001～3600）；每轮依次查询四个指标，取有限样本中位数与阈值比较，输出 `sample_values` / `min` / `max` / `mean` / `median` / `data_points` / `missing_samples`，单次尖峰不影响结果
- [x] 发布前后基线对比：`baseline_time`（RFC3339 或 Unix 秒）或 `baseline_lookback_seconds`（二选一）在基线时刻查询各指标，输出 `value` / `delta` / `change_ratio` / `evaluated` / `degraded`；`baseline_tolerance` 启用相对变化硬性判定（max 指标超 `baseline*(1+ tol)` 或 availability 低于 `baseline*(1-tol)`），未配置时仅报告；基线无数据或基线为 0 跳过相对判定
- [x] 无指标数据处理：空结果与 NaN/±Inf 记为缺失样本；指标全部样本缺失时 `status:"no_data"`、`value:null`、计入 `no_data_metrics` 且整体 `healthy:false`，不抛工具错误；`availability` 非有限序列按不可用计入分母；Prometheus API 错误仍按既有分类返回
- [x] 输出结构沿用 `kubernetes.release_check` 风格：`healthy`、`status`（`passed`/`failed`/`no_data`）、`reason`、`metrics[].reason`（`ok`/`threshold_exceeded`/`baseline_degraded`/`no_data`）、`failed_metrics`、`no_data_metrics`、`summary`、`baseline`
- [x] 扩展 `prometheus.Tool`：新增可选 `prepare` 上下文钩子；`metrics_check` 按「采样等待 + 最坏查询次数 × 单次查询超时 + 15s」派生执行上下文，单次查询仍应用 `timeout_seconds` 覆盖或客户端默认超时
- [x] 编写测试：单元测试 8 组（健康默认值、阈值与自定义阈值/可用性不足、多次采样尖峰与多数超阈值/偶数中位数、无数据/NaN/混合失败、基线对比 6 个场景、lookback、输入校验 27 用例、API 错误分类），集成测试 2 个（YAML 经 `WorkflowExecutor` 调度含基线/阈值/标签场景、阈值失败 + 无数据结构化结果）；`TestRegisterAllAndToolNames` 与 `TestTemplatesRender` 同步更新，集成夹具 `defaultPromHandler` 增加内存查询分支

### Phase 4.4 健康报告

- [x] 新增数据表 `health_reports`（`migrations/000006_health_reports.up.sql` / `.down.sql`）：`run_id` 主键、`workflow_id`、`result`（CHECK `passed`/`failed`）、`healthy`、`report JSONB`、`created_at`，并建 `workflow_id` 索引
- [x] 新增模型 `model.HealthReport`（`internal/model/report.go`）与 `repository.HealthReportRepository`（`Save` 按 `run_id` 幂等 upsert、`GetByRunID` 未找到返回 `ErrNotFound`）
- [x] 新增报告构建 `internal/report/builder.go`：`Build(run, steps, now)` 按 `run.Steps` 定义顺序汇总步骤输出；硬性失败条件 = run 为 FAILED（或 SUCCESS 但含失败步骤）、CANCELLED、任一 `kubernetes.release_check`/`kubernetes.diagnose`/`prometheus.metrics_check` 输出 `healthy:false`（含 `no_data`）、SUCCESS 但无任何健康检查输出（`no_health_checks`）；生成中文 `summary`、带原因码的 `reasons`、Kubernetes/Prometheus 汇总、`failed_steps` 与 `release` 信息
- [x] 输出解析兼容内存类型与 JSON 往返后的 `[]any`/`float64`；只汇总 `status == SUCCESS` 且输出含 bool `healthy` 的步骤，畸形输出忽略
- [x] 新增 `report.Service`（`internal/report/service.go`）：实现 `worker.RunObserver` 的 `RunFinished(ctx, runID)`，忽略非终态 run，同步构建并落库（失败仅记日志），再以独立 goroutine 异步调用 `Notifier` 并带 panic 恢复；`Wait()` 供测试与优雅停机等待
- [x] Worker 扩展：`worker.Config.Observer` + `RunObserver` 接口；成功/失败/取消终态通过独立 10 秒超时 context 回调 Observer；排队 run 被 Cancel 直接回调，执行中 run 由 consumer 在 executor 返回后回调，避免重复与遗漏
- [x] API 扩展：`GET /api/v1/runs/{id}/report`（未生成 `404`、无 DB/未配置 `503`、非 GET `405`），`WorkflowHandler.WithReports`
- [x] 编写测试：`internal/report/builder_test.go`（11 个：全通过、发布检查失败、Prometheus 失败与 no_data、诊断失败、run 失败与失败步骤、SUCCESS 含失败步骤、取消、无健康检查、畸形输出忽略、JSON 往返、无 release/nil run）、`service_test.go`（落库+通知、跳过非终态、无 notifier 仍落库、保存失败仍通知、列步骤失败跳过、panic 恢复、构造校验）、`repository/health_report_test.go`、`api/handler/report_test.go`（200/404/500/405/503）、`worker/observer_test.go`（成功/失败/排队取消/运行中取消）、`integration/report_notify_test.go` 端到端

### Phase 4.5 结果通知

- [x] 新增 `internal/notify`：`Service` 实现 `report.Notifier`，按 `notify.enabled` 与 `on_status`（默认 `SUCCESS`+`FAILED`，可选 `CANCELLED`）过滤，按已配置字段启用渠道，逐渠道独立超时顺序发送、失败隔离并记录日志
- [x] 通用 Webhook 渠道：`POST` JSON 信封 `{event:"workflow.report", sent_at, title, result, summary, report}`；`secret` 非空时加 `X-OpsFlow-Signature: sha256=<HMAC-SHA256 hex>`；要求 2xx，响应体读取限 4 KiB
- [x] 企业微信群机器人渠道：`POST {"msgtype":"markdown","markdown":{"content":"..."}}`，校验 `errcode == 0`，markdown 按 UTF-8 边界截断至 4000 字节并追加 `...(内容已截断)`
- [x] 企业微信应用消息渠道：`gettoken` 获取并内存缓存 `access_token`（TTL 为 `expires_in` 减 5 分钟余量，`now` 可注入），`message/send` 发送 markdown（上限 2000 字节，含 `touser`/`toparty`/`totag`/`agentid`）；`errcode` 40014/42001 刷新 token 重试一次（加锁避免并发重复请求），其他错误不重试；错误信息不泄露 `corp_secret`；`WeComBaseURL` 仅供测试覆盖
- [x] 中文 Markdown 渲染（`internal/notify/render.go`）：标题「OpsFlow 发布验证通过/失败 - <job>」，正文含工作流/Run/状态/结论/耗时、应用/环境/构建、摘要、失败原因、K8s 检查与诊断、Prometheus 指标（失败值/阈值、无数据）、失败步骤与报告详情接口
- [x] 配置扩展：`config.NotifyConfig` 与 `notify.*` YAML 段、`OPSFLOW_NOTIFY_*` 环境变量（`on_status` 为逗号分隔 CSV），启动校验 URL、状态枚举、超时为正、企业微信应用凭据成套、启用时至少一个渠道；`configs/config.yaml` 与 `config.example.yaml` 同步追加 `notify` 段（YAML `KnownFields` 会拒绝未知字段）
- [x] `cmd/server` 接线：装配 `notify.Service` 与 `report.Service`，`notify.enabled: true` 时注入 Notifier 并打印 `notifications enabled`；停机时先停 Worker，再在剩余预算内 `reportSvc.Wait()`
- [x] 编写测试：`render_test.go`（含 UTF-8 截断字节断言、最小通过报告不出现失败段）、`notify_test.go`（过滤、失败继续、超时、构造校验）、`webhook_test.go`（签名/无签名/非 2xx/超时）、`wecom_group_test.go`、`wecom_app_test.go`（token 缓存、过期刷新、42001 重试一次、非 token 错误不重试、gettoken 错误不泄露 secret）、`service_wiring_test.go`（三渠道全链路）与 `config_test.go` 新增默认值/YAML+环境变量覆盖/8 个非法用例

### Phase 4.5 补充：SMTP 邮件渠道与本地模拟 Webhook

- [x] 新增 SMTP 通知渠道（`internal/notify/smtp.go`）：`SMTPChannel` 支持 `ssl`（隐式 TLS，QQ 邮箱 465）、`starttls`（587）与 `none`（本地测试）；端口默认 465，`security` 为空时 465 推断 `ssl`、其他端口推断 `starttls`；`from` 默认取 `username`
- [x] 邮件格式：UTF-8 纯文本（`Content-Type: text/plain; charset=UTF-8`）、base64 正文（76 列换行）、RFC 2047 Q 编码主题（`OpsFlow 发布验证通过/失败 - <job>`）、正文复用报告 Markdown（上限 64 KiB）；`net/smtp` + `AUTH PLAIN`，发送流程支持 context 取消/截止时间；错误信息不包含授权码/密码
- [x] 配置扩展：`config.NotifySMTPConfig`（`notify.smtp.host/port/username/password/from/to/security`）与 `OPSFLOW_NOTIFY_SMTP_*` 环境变量（`to` 为逗号分隔 CSV）；校验任一字段出现时 host/username/password/to 齐全、端口 1～65535、邮箱地址合法、security 枚举合法；`configs/config.yaml` 与 `config.example.yaml` 同步追加 `smtp` 段
- [x] `cmd/server` 接线：把 `notify.smtp.*` 映射到 `notify.SMTPConfig`，`notify.New` 按字段是否配置自动装配渠道
- [x] 新增本地模拟 Webhook 接收命令 `cmd/mock-webhook`：默认监听 `127.0.0.1:18080`、路径 `/hook`，仅接受 POST，打印时间/方法/路径/签名校验状态与美化后的 JSON 信封；`-secret`（或 `MOCK_WEBHOOK_SECRET`）非空时校验 `X-OpsFlow-Signature`，不匹配返回 401；`-quiet` 只打印摘要行
- [x] 编写测试：`internal/notify/smtp_test.go` 6 组测试（隐式 TLS 发送与邮件头/主题/正文断言、STARTTLS、明文本地 + `New` 接线、认证失败不泄露密码、构造校验与默认值、拨号/取消 context 错误），内置假 SMTP 服务器覆盖 220/EHLO/STARTTLS/AUTH PLAIN/MAIL/RCPT/DATA/QUIT；`cmd/mock-webhook/main_test.go` 4 个测试（有效签名、无效签名、无 secret、非 POST）；`internal/config/config_test.go` 新增 SMTP 默认值/仅 SMTP 启用测试与 7 个非法用例

## 进行中

- [ ] 无

## 未完成

- [ ] 持久化 ID 生成（当前 Workflow ID / Run ID 均由 crypto/rand 生成）
- [ ] `/readyz` 数据库健康检查
- [ ] 真实 PostgreSQL 上的集成测试执行
- [ ] 在真实 K3s 集群验证 Kubernetes 工具（本机无 kubeconfig / kubectl / k3s）
- [ ] 在真实 Prometheus 实例验证查询（本机无 prometheus、9090 未监听）
- [ ] 在真实 Jenkins 实例验证 Job/Build 查询（本机无 Jenkins）
- [ ] 在真实基础设施上运行 `OPSFLOW_INTEGRATION_*` 套件（本机无 K8s / Prometheus / Jenkins）
- [ ] 在真实 PostgreSQL 上应用 `000005`、`000006` Migration 并验证 `release_events` 去重与 `health_reports` upsert
- [ ] 在真实企业微信群机器人 / 企业微信自建应用 / 外部 Webhook 接收端验证通知投递与签名校验
- [ ] 在真实 QQ 邮箱验证 SMTP 邮件投递（需用户提供 QQ 邮箱地址与 SMTP 授权码，经环境变量注入）
- [ ] 个人微信推送（无官方机器人接口，未内置；可经 PushPlus/Server酱等第三方中转或本地模拟验证）

## 测试结果

- 单元测试：通过（`go build ./...`、`go vet ./...`、`go test -count=1 ./...` 全部通过）
  - `internal/executor`：原有 11 个 + 新增 16 个测试（错误分类 10 个子用例、StepFailure、4 个重试用例、5 个失败场景）全部通过
  - `internal/worker`：原有 8 个 + 新增 4 个测试（取消执行中、取消排队中、取消参数校验、最大执行时间载荷）全部通过
  - `internal/model`：新增 `TestFailurePolicyJSON`；`TestDurationJSON` 更新为零值合法
  - `internal/workflow`：新增 3 个失败处理字段测试（含 3 个非法用例）
  - `internal/api/router`：新增 4 个端到端 HTTP 测试（生命周期、取消、参数校验与错误码、无 DB 503），全部通过
  - `internal/config`：新增 `TestKubernetesDefaultsAndOverrides`、`TestKubernetesInvalidConfig`
  - `internal/k8sclient`：6 个测试（kubeconfig 加载、默认值、错误分类 7 子用例、fake reactor）
  - `internal/tools/kubernetes`：原有 7 个 + Phase 3.2 新增 6 个测试（7 类故障注入、正常无故障、faults 字段接入、diagnose 聚合与校验）
  - `internal/promclient`：7 个测试（配置校验、Query vector/scalar/string/空结果、QueryRange matrix、认证头、错误分类 10 子用例、取消与 deadline 覆盖、畸形响应）
  - `internal/tools/prometheus`：7 个测试（注册、模板渲染与转义、三类重点指标、输入选项与 NaN 序列化、QueryRange、错误分类、超时覆盖、模板注入防护）
  - `internal/config`：新增 `TestPrometheusDefaultsAndOverrides`、`TestPrometheusInvalidConfig`
  - `internal/jenkinsclient`：5 个测试（配置校验、Job/Build/ConsoleText 与 folder 转义、日志尾部截断、ParseBuildNumber、错误分类 8 子用例、deadline 覆盖）
  - `internal/tools/jenkins`：6 个测试（注册、Job/Build/Log 工具、Build Number 自动关联、日志截断、输入校验、凭据错误与分类、畸形 JSON）
  - `internal/api/handler`：新增 5 个 Webhook 测试（合法签名、6 类非法签名、未配置 503、方法/载荷校验、超限 413）
  - `internal/config`：新增 `TestJenkinsDefaultsAndOverrides`、`TestJenkinsInvalidConfig`
  - `internal/integration`：新增 10 个集成测试（三工具串联、K8s 连接/超时/权限、Prometheus 指标与空结果、Jenkins Build/Log、超时与 deadline、认证失败、资源不存在、畸形/500 与重试、skip 策略）+ 3 个真实基础设施跳过用例
  - `internal/tools/prometheus`：新增 `TestTemplateVarsAcceptsJSONObject` 回归测试
  - `internal/model`：新增 `TestReleaseDedupKeyAndInput`
  - `internal/release`：新增 11 个测试（提取 5 个、触发去重 7 个）
  - `internal/api/handler`：新增 4 个触发测试（正常触发、来源校验失败、重复去重、非成功状态不触发）
  - `internal/config`：新增 `TestReleaseDefaultsAndOverrides`、`TestReleaseInvalidConfig`
  - `internal/integration`：新增 `TestWebhookTriggersWorkflowEndToEnd`（验签 Webhook → 触发 → Worker 执行 → 重复去重）
  - `internal/tools/kubernetes`：新增 7 个发布检查测试（正常 Ready、副本不足超时、轮询后 Ready、重启阈值、Rollout stalled、期望副本为 0 与终止中 Pod、输入校验与错误分类）
  - `internal/integration`：新增 `TestReleaseCheckThroughWorkflow`、`TestReleaseCheckTimesOutThroughWorkflow`
  - `internal/tools/prometheus`：新增 8 组指标验证测试（健康默认值、阈值/自定义阈值、多次采样中位数抗尖峰、无数据/NaN/混合失败、基线对比 6 场景、基线 lookback、输入校验 27 用例、API 错误分类）；`TestRegisterAllAndToolNames` 与 `TestTemplatesRender`（4 模板）同步更新
  - `internal/integration`：新增 `TestMetricsCheckThroughWorkflow`、`TestMetricsCheckFailureThroughWorkflow`
  - `internal/report`：新增 11 个构建测试与 7 个 Service 测试（落库、通知、失败隔离、panic 恢复、构造校验）
  - `internal/notify`：新增渲染（截断/UTF-8/最小报告）、过滤与超时、Webhook 签名与错误、企业微信群机器人、企业微信应用 token 缓存/刷新/重试、配置构造校验与三渠道全链路测试
  - `internal/worker`：新增 4 个 Observer 回调测试（成功、失败、排队取消、运行中取消）
  - `internal/api/handler`：新增 6 个报告端点测试（200/404/500/405/503 两场景）
  - `internal/repository`：新增 `health_report_test.go`（非法输入与 nil DB 校验）
  - `internal/config`：新增 `TestNotifyDefaults`、`TestNotifyYAMLAndEnvironmentOverrides`、`TestNotifyInvalidConfig`（8 个非法用例）
  - `internal/integration`：新增 `TestWorkerReportAndNotificationEndToEnd`（Worker 执行 → 报告落库 → Webhook 带签名收到信封）
  - `internal/notify`：新增 `smtp_test.go` 6 组测试（隐式 TLS、STARTTLS、明文本地与 New 接线、认证失败不泄露密码、校验与默认值、拨号/取消 context 错误）
  - `cmd/mock-webhook`：新增 4 个 HTTP 处理测试（有效签名、无效签名 401、无 secret 摘要输出、非 POST 405）
  - `internal/config`：新增 SMTP 仅启用默认值测试与 7 个 SMTP 非法配置用例
- 集成测试：跳过（`OPSFLOW_TEST_DATABASE_DSN` 未设置；未用 Mock 代替真实数据库）
- 编译结果：通过（`go build ./...`、`go vet ./...`）
- 接口冒烟：无 DB 下 `/healthz` 200、`/api/v1/workflows` 503、`GET /api/v1/runs/run-1/report` 503、`POST /api/v1/runs/run-1/report` 405、`POST /api/v1/webhooks/jenkins` 503
- 优雅关闭：代码已实现；Windows Git Bash 下发送 SIGTERM/SIGINT 未能触发 Go 信号处理，未在本机确认

## 技术问题

- 本机无 psql / sqlc / Docker；`127.0.0.1:5432` 有监听但未提供 DSN，因此 Repository 集成测试默认跳过，未用 Mock 冒充真实数据库。
- Windows Git Bash 中向进程发送 SIGTERM/SIGINT 未触发服务的优雅关闭日志，该项未在本机验证。
- 本机无 gcc，无法启用 cgo，因此 `go test -race` 竞态检测未执行；本阶段 `Worker.Cancel` 与 `running` 上下文表的并发安全性仅通过逻辑审查与并发测试覆盖。
- `model.Duration` 由"必须为正"调整为"非负"，属于为支持 `retry_interval` / `max_execution_time` 零值而做的行为变更；`timeout` 的正数约束仍在 `workflow.Validate` 中。
- `ApplyMigrations` 只执行 `*.up.sql`；Phase 2.3 追加的 `000002` 与 Phase 2.4 的 `000003` 原文件名均缺少 `.up` 后缀，Phase 2.4 已统一命名修复，未改动执行器代码。真实数据库上的 Migration 应用仍未验证（无 DSN）。
- `405 Method Not Allowed` 由 Go 1.22 `http.ServeMux` 生成（纯文本），其余错误统一为 JSON `{"error":"..."}`。
- 本机无 kubeconfig / kubectl / k3s 且 6443 未监听，Phase 3.1 / 3.2 使用 client-go `fake` clientset 做故障注入验证，未做真实 K3s 集群读取或真实故障注入。
- 本机无 prometheus 且 9090 未监听，Phase 3.3 使用 `httptest.Server` 做真实 HTTP 层验证，未对真实 Prometheus 实例查询；未引入 Prometheus Go client，直接用标准库 `net/http` 调用其 HTTP API（符合 Day 12「不引入复杂查询框架」）。
- 本机无 Jenkins，Phase 3.4 使用 `httptest.Server` 模拟 Jenkins REST API 做验证，未对真实 Jenkins 实例查询；Webhook 使用 HMAC-SHA256 签名校验来源，仅接收事件，不触发构建、不持久化。
- 集成测试发现 `prometheus.stringMap` 未识别 YAML 解码的 `model.JSONObject` 类型 `template_vars`，导致工作流 YAML 中模板变量静默失效；已修复并加回归测试，未改工具接口签名。
- 步骤间输入传递：`WorkflowExecutor` 将上一步输出作为下一步输入并与 `Config` 合并，因此连续两个 `prometheus.query` 会因前一步输出含 `query` 而与后一步 `template` 互斥；串联不同工具或显式覆盖 `query` 可规避，已在 `docs/INTEGRATION_TEST.md` 说明。
- Phase 4.1 去重依赖 `release_events` 表；本机无真实 PostgreSQL，Repository 的 `ON CONFLICT DO NOTHING` 原子性未做真实数据库验证（测试用内存实现）。服务启动时的 `release` 配置校验已冒烟验证。
- Phase 4.2 发布检查为请求内无状态轮询，使用 fake clientset 与短间隔（10～20ms）验证；本机无真实 K3s 集群，未做真实滚动发布期间的轮询验证。
- `kubernetes.release_check` 的等待超时返回结构化失败（`healthy:false`）而非工具错误，避免 executor 重试把等待时间翻倍，也便于 Phase 4.4 汇总诊断；仅当工作流 step `timeout` 更短时才以超时错误结束。
- Phase 4.3 指标验证使用 `httptest.Server` 验证多次采样、基线时间查询与无数据场景，未在真实 Prometheus 实例验证；`metrics_check` 阈值/基线均为确定性规则（中位数聚合、无量纲百分比容忍度），无指标数据计入 `no_data` 并判 `healthy:false`，基线为 0 或无数据时不参与相对判定；结果不持久化，交由 Phase 4.4 汇总。
- Phase 4.4 报告落库与查询依赖 `health_reports` 表（`000006` Migration）；本机无真实 PostgreSQL，Repository 的 `ON CONFLICT (run_id) DO UPDATE` 与报告端点仅用内存实现验证，未验证真实迁移与表结构。
- 报告异步通知通过独立 goroutine 发送，未引入消息队列；通知失败只记日志、不重试、不持久化发送记录，属尽力投递；`report.Service.Wait()` 在优雅停机时只使用剩余停机预算，超时未发完的通知会丢弃。
- 个人微信没有官方机器人接口，未内置个人微信渠道；个人邮箱通过 SMTP 渠道（QQ 邮箱需授权码）、邮件真实投递未在本机验证，本机用假 SMTP 服务器验证协议与邮件格式。
- Phase 4.5 企业微信渠道仅用 `httptest.Server` 模拟 `gettoken` / `message/send` / 群机器人接口验证，未对真实企业微信测试；`corp_secret` 不会出现在错误信息或日志中。
- SMTP 渠道不引入第三方邮件库，使用标准库 `net/smtp` + `crypto/tls`；`security: none` 仅用于本地假 SMTP 测试，生产使用 `ssl`（465）或 `starttls`（587）；认证失败错误只包含 SMTP 服务器响应，不包含授权码。
- `cmd/mock-webhook` 仅用于本地调试：只接受 POST、请求体上限 4 MiB、校验可选 `X-OpsFlow-Signature`，无鉴权与 TLS，不应暴露到生产网络。
- `Worker.Cancel` 对排队中的 run 直接回调 Observer，而执行中的 run 由 consumer 在 executor 返回后回调，二者通过「是否已被 consumer 接管」互斥，避免重复生成报告；该并发边界依赖锁保护，未运行 `go test -race`（本机无 gcc）。

## 下一步

- 在具备 PostgreSQL 的环境应用 `000001`～`000006` 迁移，按 [DEPLOYMENT.md](DEPLOYMENT.md) 第 10 节完成端到端验收（含报告查询与通知渠道）。
- 使用本地模拟 Webhook（`go run ./cmd/mock-webhook -secret ...`）与 QQ 邮箱 SMTP 完成一次真实的报告通知验证：配置 `OPSFLOW_NOTIFY_*` 与 `OPSFLOW_NOTIFY_SMTP_*` 后触发一条工作流，确认模拟接收端签名校验通过、QQ 邮箱收到报告邮件。
- 可选增强（需用户确认后再做）：通知失败重试与发送记录表、历史报告/重算接口、PushPlus / Server酱等个人微信中转渠道。
