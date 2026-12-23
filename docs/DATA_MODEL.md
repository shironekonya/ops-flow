# OpsFlow 数据模型

本文件描述 Phase 1.2 定义的数据模型与 JSON 规则，以及 Phase 1.3 落地的表结构。仓库使用 GORM 作为 ORM，Migration 文件位于 `migrations/`，可通过 `make migrate` 应用。

## 类型约定

- 所有实体 ID 均为 `string`，由后续 Repository 分配，本阶段不实现生成逻辑。
- 时间统一使用 `time.Time`，JSON 格式为 RFC3339；可空时间使用指针，JSON 中显式输出 `null`。
- `Status` 是字符串枚举，只接受大写值。
- `Duration` 在 JSON 中表示为 Go duration 字符串，例如 `"30s"`。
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

字段：`id`、`name`、`description`、`version`、`enabled`、`steps`、`created_at`、`updated_at`。

`Steps` 是内嵌在 Workflow 定义中的有序步骤列表，不对应独立的 `steps` 表。这样与 Phase 1.3 的仓库规划保持一致：只实现 Workflow / WorkflowRun / StepRun Repository。

### Step

字段：`id`、`name`、`type`、`config`、`retry`、`timeout`。

- `id` 是工作流内部的逻辑步骤 ID，例如 `check-pods`。
- `type` 是工具名称，例如 `kubernetes.pod_status`。
- `config` 是工具参数对象。
- `retry` 表示重试次数。
- `timeout` 表示单步超时时间。

## WorkflowRun

字段：`id`、`workflow_id`、`status`、`started_at`、`finished_at`、`created_at`。

`workflow_id` 关联到 `Workflow.id`。

## StepRun

字段：`id`、`run_id`、`step_id`、`status`、`input`、`output`、`error`、`started_at`、`finished_at`。

- `run_id` 关联到 `WorkflowRun.id`。
- `step_id` 关联到 `Workflow.Steps[].id`，这是逻辑引用，不是数据库外键。
- `error` 为 `null` 表示没有错误。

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
| created_at | TIMESTAMPTZ | NOT NULL |
| updated_at | TIMESTAMPTZ | NOT NULL |

### workflow_runs

`steps` 与 `input` 由 `000002_add_workflow_run_payload.sql` 追加，保存提交时的执行快照，用于 Worker 启动恢复。

| 列 | 类型 | 约束 |
| --- | --- | --- |
| id | TEXT | PRIMARY KEY |
| workflow_id | TEXT | NOT NULL, REFERENCES workflows(id) |
| status | TEXT | NOT NULL |
| steps | JSONB | NULL |
| input | JSONB | NULL |
| started_at | TIMESTAMPTZ | NULL |
| finished_at | TIMESTAMPTZ | NULL |
| created_at | TIMESTAMPTZ | NOT NULL |

### step_runs

| 列 | 类型 | 约束 |
| --- | --- | --- |
| id | TEXT | PRIMARY KEY |
| run_id | TEXT | NOT NULL, REFERENCES workflow_runs(id) |
| step_id | TEXT | NOT NULL |
| status | TEXT | NOT NULL |
| input | JSONB | NULL |
| output | JSONB | NULL |
| error | TEXT | NULL |
| started_at | TIMESTAMPTZ | NULL |
| finished_at | TIMESTAMPTZ | NULL |

`status` 列在 Migration 中已增加 CHECK 约束，只允许上表中的六个枚举值。
