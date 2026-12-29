# OpsFlow 数据模型

本文件描述 Phase 1.2 定义的数据模型与 JSON 规则、Phase 1.3 落地的表结构，以及 Phase 2.3 / 2.4 / 2.5 追加的执行载荷、失败处理与工作流级最大执行时间字段，以及 Phase 4.1 追加的发布事件表。仓库使用 GORM 作为 ORM，Migration 文件位于 `migrations/`，可通过 `make migrate` 应用。

## 类型约定

- 所有实体 ID 均为 `string`，由后续 Repository 分配，本阶段不实现生成逻辑。
- 时间统一使用 `time.Time`，JSON 格式为 RFC3339；可空时间使用指针，JSON 中显式输出 `null`。
- `Status` 是字符串枚举，只接受大写值。
- `Duration` 在 JSON / YAML 中表示为 Go duration 字符串，例如 `"30s"`；允许 `"0s"` 表示可选字段未设置，拒绝负值，"必须为正"由工作流 Schema 对 `timeout` 单独校验。作为独立数据库列时按纳秒存储为 `BIGINT`。
- `FailurePolicy` 是字符串枚举 `fail`（默认）/ `skip`，空字符串表示使用默认值；JSON 反序列化会拒绝其他取值。
- `JSONObject` 表示 JSON object；`null` 表示未设置。

## 状态枚举

`Status` 被 `WorkflowRun` 和 `StepRun` 共用：

| 值 | 含义 |
| --- | --- |
| `PENDING` | 已创建，尚未执行 |
| `RUNNING` | 正在执行 |
| `SUCCESS` | 执行成功 |
| `FAILED` | 执行失败 |
| `WAITING_APPROVAL` | 等待人工审批 |
| `CANCELLED` | 已取消 |

## Workflow

字段：`id`、`name`、`description`、`version`、`enabled`、`steps`、`max_execution_time`、`created_at`、`updated_at`。

`Steps` 是内嵌在 Workflow 定义中的有序步骤列表，不对应独立的 `steps` 表。这样与 Phase 1.3 的仓库规划保持一致：只实现 Workflow / WorkflowRun / StepRun Repository。

`max_execution_time` 是整条 run 的执行上限（纳秒，`0` 表示不设额外上限），提交执行时由 API 复制到 `WorkflowRun.MaxExecutionTime`。

### Step

字段：`id`、`name`、`type`、`config`、`retry`、`retry_interval`、`on_failure`、`timeout`。

- `id` 是工作流内部的逻辑步骤 ID，例如 `check-pods`。
- `type` 是工具名称，例如 `kubernetes.pod_status`。
- `config` 是工具参数对象。
- `retry` 表示额外重试次数（总尝试次数 = `retry + 1`）。
- `retry_interval` 表示两次尝试之间的等待时间，`0` 表示不等待。
- `on_failure` 是失败策略：`fail` 终止工作流，`skip` 记录失败后继续下一步（整条 run 最终仍为 `FAILED`）。
- `timeout` 表示单次尝试的超时时间。

## WorkflowRun

字段：`id`、`workflow_id`、`status`、`steps`、`input`、`max_execution_time`、`started_at`、`finished_at`、`created_at`。

- `workflow_id` 关联到 `Workflow.id`。
- `steps` 与 `input` 是提交时的执行快照，供 Worker 启动恢复使用。
- `max_execution_time` 是整条 run 的执行上限（纳秒），`0` 表示不设额外上限。

## StepRun

字段：`id`、`run_id`、`step_id`、`status`、`input`、`output`、`error`、`attempts`、`started_at`、`finished_at`。

- `run_id` 关联到 `WorkflowRun.id`。
- `step_id` 关联到 `Workflow.Steps[].id`，这是逻辑引用，不是数据库外键。
- `error` 为 `null` 表示没有错误。
- `attempts` 记录该步骤的实际尝试次数（含重试）。

## 数据库模型（Phase 1.3 实现 Migration）

### workflows

| 列 | 类型 | 约束 |
| --- | --- | --- |
| id | TEXT | PRIMARY KEY |
| name | TEXT | NOT NULL |
| description | TEXT | NOT NULL |
| version | INTEGER | NOT NULL |
| enabled | BOOLEAN | NOT NULL |
| steps | JSONB | NOT NULL |
| max_execution_time | BIGINT | NOT NULL, DEFAULT 0（纳秒） |
| created_at | TIMESTAMPTZ | NOT NULL |
| updated_at | TIMESTAMPTZ | NOT NULL |

`max_execution_time` 由 `000004_add_workflow_max_execution_time.up.sql` 追加。

### workflow_runs

`steps` 与 `input` 由 `000002_add_workflow_run_payload.up.sql` 追加，保存提交时的执行快照，用于 Worker 启动恢复；`max_execution_time` 由 `000003_add_failure_handling.up.sql` 追加。

| 列 | 类型 | 约束 |
| --- | --- | --- |
| id | TEXT | PRIMARY KEY |
| workflow_id | TEXT | NOT NULL, REFERENCES workflows(id) |
| status | TEXT | NOT NULL |
| steps | JSONB | NULL |
| input | JSONB | NULL |
| max_execution_time | BIGINT | NOT NULL, DEFAULT 0（纳秒） |
| started_at | TIMESTAMPTZ | NULL |
| finished_at | TIMESTAMPTZ | NULL |
| created_at | TIMESTAMPTZ | NOT NULL |

### step_runs

`attempts` 由 `000003_add_failure_handling.up.sql` 追加。

| 列 | 类型 | 约束 |
| --- | --- | --- |
| id | TEXT | PRIMARY KEY |
| run_id | TEXT | NOT NULL, REFERENCES workflow_runs(id) |
| step_id | TEXT | NOT NULL |
| status | TEXT | NOT NULL |
| input | JSONB | NULL |
| output | JSONB | NULL |
| error | TEXT | NULL |
| attempts | INTEGER | NOT NULL, DEFAULT 0 |
| started_at | TIMESTAMPTZ | NULL |
| finished_at | TIMESTAMPTZ | NULL |

`status` 列在 Migration 中已增加 CHECK 约束，只允许上表中的六个枚举值。

### release_events

由 `000005_release_events.up.sql` 创建，记录 Jenkins 发布事件与工作流的关联，并用主键实现幂等去重。

| 列 | 类型 | 约束 |
| --- | --- | --- |
| dedup_key | TEXT | PRIMARY KEY（`jenkins:<job>:<build_number>`） |
| job_name | TEXT | NOT NULL |
| build_number | INTEGER | NOT NULL |
| application | TEXT | NOT NULL, DEFAULT '' |
| environment | TEXT | NOT NULL, DEFAULT '' |
| status | TEXT | NOT NULL, DEFAULT '' |
| build_url | TEXT | NOT NULL, DEFAULT '' |
| workflow_id | TEXT | NOT NULL, DEFAULT '' |
| run_id | TEXT | NOT NULL, DEFAULT '' |
| created_at | TIMESTAMPTZ | NOT NULL |

`Claim` 使用 `INSERT ... ON CONFLICT DO NOTHING` 原子占位；若同一构建重复到达，返回 `repository.ErrDuplicateEvent`。触发失败时 `Delete` 回滚占位以允许重试。

### health_reports

由 `000006_health_reports.up.sql` 创建，每个 run 至多一份健康报告（Phase 4.4），由 `report.Service` 在 run 进入终态后写入。

| 列 | 类型 | 约束 |
| --- | --- | --- |
| run_id | TEXT | PRIMARY KEY, REFERENCES workflow_runs(id) ON DELETE CASCADE |
| workflow_id | TEXT | NOT NULL |
| result | TEXT | NOT NULL, CHECK (result IN ('passed', 'failed')) |
| healthy | BOOLEAN | NOT NULL |
| report | JSONB | NOT NULL（完整 `report.Report` 结构，含原因、K8s/Prometheus 汇总与失败步骤） |
| created_at | TIMESTAMPTZ | NOT NULL |

- 索引 `idx_health_reports_workflow_id` 支持按工作流查询报告。
- `Save` 使用 `INSERT ... ON CONFLICT (run_id) DO UPDATE` 幂等覆盖；`GetByRunID` 未找到返回 `repository.ErrNotFound`。
- run 被删除时报告随之级联删除。
