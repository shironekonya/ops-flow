# Ops Automation Platform

最小可用的异步任务平台（Go 单体）。先把任务模型、存储、执行器、Worker Pool 和 HTTP API 跑通，作为后续工作流编排与 AIOps 能力的底座。

## 架构

```text
Client
  │ POST /api/v1/tasks        GET /api/v1/tasks/{id}
  ▼
HTTP API (net/http)
  │ 生成 task_id，写 PostgreSQL(status=pending)，塞进队列
  ▼
Task Queue (带缓冲 channel)
  ▼
Worker Pool (N 个 goroutine)
  │ 取任务 → 条件更新抢占 → 执行 shell / go_inspect → 收集 stdout+stderr
  ▼
PostgreSQL：status、started_at、finished_at、exit_code、log
```

- API 落库后立即返回 `202 + task_id`，不等执行完成。
- 任务通过带缓冲 channel 进入 Worker Pool，并发数固定为 `OPS_TASK_WORKERS`。
- worker 用 `UPDATE tasks SET status='running' WHERE id=$1 AND status='pending'` 抢占任务，天然防重复执行。
- 状态严格单向：`pending → running → success | failed`。

## 目录结构

```text
ops-platform/
├── cmd/
│   ├── server/main.go              # 组装：配置 → Store → Executor → Worker Pool → HTTP → 优雅退出
│   ├── jenkins-check/main.go       # 触发 Jenkins job 并轮询到最终结果
│   ├── k8s-check/main.go           # 改 Deployment 镜像并等 Ready
│   └── prom-check/main.go          # 执行一次 PromQL 即时查询
├── internal/
│   ├── config/                     # 环境变量配置
│   ├── task/task.go                # Task 模型、状态枚举、ID 生成、创建校验
│   ├── jenkinsclient/              # Jenkins 远程 API 客户端（触发/队列/构建状态）
│   ├── k8sclient/                  # Kubernetes 客户端（改镜像 + 等 rollout）
│   ├── promclient/                 # Prometheus HTTP API 客户端（即时查询）
│   ├── store/
│   │   ├── store.go                # Store 接口与 Filter / Finish
│   │   ├── postgres.go             # PostgreSQL 实现（pgx v5）
│   │   ├── schema.sql              # tasks 表结构，启动时幂等执行
│   │   ├── storetest/fake.go       # 供测试使用的内存 Store
│   │   └── postgres_test.go        # 需要 OPS_TASK_DSN 的集成测试
│   ├── executor/
│   │   ├── registry.go             # map[type]Handler 注册表
│   │   ├── shell.go                # 外部命令执行（合并 stdout/stderr、超时、日志截断）
│   │   ├── inspect.go              # go_inspect 同进程巡检工具（内置 runtime_info）
│   │   ├── jenkins_build.go        # jenkins_build：触发 job + 等结果
│   │   ├── k8s_deploy.go           # k8s_deploy：改镜像 + 等 Ready，回传 previous_image
│   │   ├── prometheus_verify.go    # prometheus_verify：查指标 + 阈值判定
│   │   └── output.go               # 日志限长缓冲
│   ├── release/                    # 发布编排：顺序子任务、失败中止、自动回滚
│   ├── worker/pool.go              # 固定 N 个 goroutine + 带缓冲 channel
│   └── api/server.go               # REST 接口（tasks / releases）
└── README.md
```

## 数据模型

```go
type Task struct {
    ID         string     `json:"id"`
    Name       string     `json:"name"`
    Type       string     `json:"type"`       // "go_inspect" | "shell"
    Command    string     `json:"command"`    // 脚本路径或巡检工具名
    Args       []string   `json:"args"`
    Status     Status     `json:"status"`     // pending | running | success | failed
    ExitCode   int        `json:"exit_code"`
    Log        string     `json:"log"`        // 合并 stdout/stderr，超长截断
    CreatedAt  time.Time  `json:"created_at"`
    StartedAt  *time.Time `json:"started_at"`
    FinishedAt *time.Time `json:"finished_at"`
    Error      string     `json:"error,omitempty"`
}
```

任务 ID 形如 `task-<16 位十六进制>`；`args` 以 JSONB 存库；时间字段为 `TIMESTAMPTZ`，JSON 序列化为 RFC3339Nano。

## API

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/v1/tasks` | 创建任务，返回 `202 {"id":"task-...","status":"pending"}` |
| GET | `/api/v1/tasks/{id}` | 查询单个任务，不存在返回 404 |
| GET | `/api/v1/tasks?status=&limit=` | 列表，默认 `limit=20`，上限 200 |
| POST | `/api/v1/releases` | 创建发布编排，返回 `202 {"id":"rel-...","status":"pending"}` |
| GET | `/api/v1/releases?status=&limit=` | 发布列表，默认 `limit=20`，上限 200，按 `created_at` 倒序 |
| GET | `/api/v1/releases/{id}` | 查询发布及其子任务（含回滚任务） |

创建请求体：

```json
{"name": "pod 巡检", "type": "shell", "command": "echo", "args": ["hi"]}
```

- `type` 必须是已注册的执行器类型，否则 400。
- `command` 必填；`name` 省略时取 `command`。
- 未知字段会被拒绝，便于尽早发现调用方拼写错误。
- 队列已满时返回 503，并把该任务直接记为 `failed`（`error` 说明原因），不会留下永远 pending 的孤儿记录。

```bash
curl -s -X POST localhost:8080/api/v1/tasks \
  -H 'Content-Type: application/json' \
  -d '{"type":"shell","command":"sh","args":["-c","echo hello; echo oops >&2; exit 3"]}'
curl -s localhost:8080/api/v1/tasks/task-xxxxxxxxxxxxxxxx
```

## 发布编排（releases）

`POST /api/v1/releases` 按顺序把每一步变成普通子任务塞进同一个 worker 队列，**前一步 `success` 才会创建下一步**；任一步失败立即中止并进入回滚。

```bash
curl -s -X POST localhost:8080/api/v1/releases -H 'Content-Type: application/json' -d '{
  "name": "deploy demo-app",
  "steps": [
    {"type": "jenkins_build", "command": "构建任务", "params": {"param.BRANCH": "main"}},
    {"type": "k8s_deploy", "params": {"namespace": "default", "deployment": "demo-app", "image": "nginx:1.26-alpine", "timeout": "3m"}},
    {"type": "prometheus_verify", "params": {"query": "up", "operator": ">=", "threshold": "1"}}
  ]
}'
curl -s localhost:8080/api/v1/releases?limit=5 | jq .
curl -s localhost:8080/api/v1/releases/rel-xxxxxxxxxxxxxxxx | jq .
```

状态机：`pending → running → success`，失败时 `running → rolling_back → rolled_back | rollback_failed`，无可回滚步骤时停在 `failed`。

回滚策略：

1. 请求里显式给了 `rollback`，就按给定顺序执行；
2. 否则自动回滚——把所有已成功的 `k8s_deploy` 步骤按逆序重放，镜像取该步骤 handler 回传的 `result.previous_image`，命名空间/Deployment/容器沿用原步骤参数。

子任务通过 `tasks.release_id / release_kind(step|rollback) / release_position` 与发布关联，`GET /api/v1/releases/{id}` 会连带返回它们的 `status / exit_code / error / result / log`。

## 执行器

- `shell`：`exec.CommandContext` 直接执行 `command` + `args`，不经过 shell 解析；stdout/stderr 合并成 `log`；超过 `OPS_TASK_MAX_LOG_BYTES`（默认 64 KiB）截断并附截断提示；超时后 `exit_code=-1`，`error` 说明超时。
- `go_inspect`：同进程巡检工具，`command` 即工具名，当前内置 `runtime_info`（Go 版本、goroutine 数、堆内存、GC 次数）。新增工具只需在 `executor.BuiltinTools()` 注册。
- `jenkins_build`：参数 `job`（缺省取 `command`）、`param.<NAME>` 作为构建参数、`timeout`、`poll`；结果写入 `result.job/build_number/result`，非 `SUCCESS` 即判失败。仅当配置了 `OPS_TASK_JENKINS_URL` 时注册。
- `k8s_deploy`：参数 `namespace`、`deployment`、`image`（必填）、`container`、`timeout`、`poll`；先记录当前镜像再滚动更新并等 Ready，`result.previous_image` 供回滚使用。仅当有 kubeconfig 或 in-cluster 配置时注册。
- `prometheus_verify`：参数 `query`（缺省取 `command`）、`operator`（`>= > <= < == !=`，默认 `>=`）、`threshold`（默认 1）、`timeout`；所有样本都满足才算成功，空结果视为失败。仅当配置了 `OPS_TASK_PROM_URL` 时注册。
- 前两种执行器共用一个超时（`OPS_TASK_TIMEOUT`，默认 5m），可按需在各 handler 或任务 `params.timeout` 上单独收窄。

## 三个客户端自检工具

三个客户端各自独立、互不依赖，都可以单独跑通；任一不可用时其余仍能工作。

```bash
# Jenkins：触发 → 队列 → 构建号 → 结果
JENKINS_URL=http://jenkins.example.com:8080 JENKINS_USER=ops JENKINS_TOKEN=xxx \
  go run ./cmd/jenkins-check -job folder/deploy-job -param BRANCH=main -timeout 10m

# Kubernetes：改镜像 → 等 Ready →（可选）回滚
go run ./cmd/k8s-check -namespace ops-verify -deployment demo-app \
  -image nginx:1.26-alpine -timeout 3m -poll 2s -restore

# Prometheus：即时查询
PROM_URL=http://127.0.0.1:9090 go run ./cmd/prom-check -query 'count(up)'
```

| 客户端 | 能力 | 关键点 |
| --- | --- | --- |
| `internal/jenkinsclient` | `GetJob` / `TriggerBuild` / `WaitForBuild` / `WaitFinish` / `TriggerAndWait` | 支持 `folder/job` 路径与非 ASCII job 名、CSRF crumb、302 队列地址（绝对/相对）、基础认证；自动识别参数化 job 并改走 `buildWithParameters`（否则 Jenkins 返回 `400 Nothing is submitted`） |
| `internal/k8sclient` | `SetImage` / `WaitReady` / `ContainerImage` | 走 kubeconfig 或 in-cluster；单容器可省 `-container`；镜像未变时不触发无意义滚动更新；Ready 判定含 `observedGeneration >= generation` |
| `internal/promclient` | `InstantQuery` | `vector`/`matrix`/`scalar` 归一化为样本；支持 Basic / Bearer 认证 |

本地集群验证结果：`prom-check` 查到 20 个 `up` target；`k8s-check` 在临时命名空间把 `nginx:1.25-alpine → 1.26-alpine` 滚动完成（`desired=2 updated=2 available=2`）并回滚验证后已删除该命名空间；`jenkins-check` 对本地 Jenkins 的 `ci-cd test` 跑通 触发 → 队列 228 → 构建 #1 → `FAILURE`（该 job 无 script），非 SUCCESS 时工具退出码为 1。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `OPS_TASK_ADDR` | `:8080` | HTTP 监听地址 |
| `OPS_TASK_DSN` | 必填 | PostgreSQL DSN，例如 `postgres://user:pass@localhost:5432/ops?sslmode=disable` |
| `OPS_TASK_WORKERS` | `4` | worker goroutine 数量 |
| `OPS_TASK_QUEUE_SIZE` | `256` | 队列缓冲长度 |
| `OPS_TASK_TIMEOUT` | `5m` | 单个任务执行超时 |
| `OPS_TASK_MAX_LOG_BYTES` | `65536` | 单条任务日志上限 |
| `OPS_TASK_SHUTDOWN_TIMEOUT` | `30s` | 优雅退出总时长 |
| `OPS_TASK_RELEASE_POLL` | `1s` | 发布编排轮询子任务状态的间隔 |
| `OPS_TASK_JENKINS_URL` | 空 | Jenkins 地址；留空则不注册 `jenkins_build` |
| `OPS_TASK_JENKINS_USER` / `OPS_TASK_JENKINS_TOKEN` | 空 | Jenkins 账号与 API Token |
| `OPS_TASK_PROM_URL` | 空 | Prometheus 地址；留空则不注册 `prometheus_verify` |
| `OPS_TASK_PROM_USER` / `OPS_TASK_PROM_PASSWORD` / `OPS_TASK_PROM_TOKEN` | 空 | Prometheus Basic / Bearer 认证 |
| `OPS_TASK_KUBECONFIG` / `OPS_TASK_KUBE_CONTEXT` | 空 | kubeconfig 路径与 context；留空依次尝试 `KUBECONFIG`、`~/.kube/config`、in-cluster |

## 运行

服务启动时会幂等执行 `internal/store/schema.sql`（`CREATE TABLE/INDEX IF NOT EXISTS`），无需单独的迁移步骤。

```bash
go build -o bin/server ./cmd/server
OPS_TASK_DSN='postgres://user:pass@localhost:5432/ops?sslmode=disable' ./bin/server
```

优雅退出：收到 `SIGINT`/`SIGTERM` 后先停止接收新请求与新任务，再等正在执行的任务结束；超过 `OPS_TASK_SHUTDOWN_TIMEOUT` 仍未结束则取消执行上下文并落库为失败。

## 验证

```bash
go build ./...
go vet ./...
go test -count=1 ./...
# 需要真实 PostgreSQL 的 Store 集成测试
OPS_TASK_DSN='postgres://user:pass@localhost:5432/ops?sslmode=disable' go test -count=1 ./internal/store/
```

验收自测清单：

1. `curl -X POST` 创建任务，立刻拿到 `task_id` 且状态为 `pending`。
2. 轮询 `GET` 能看到 `pending → running → success` 的变化。
3. 故意提交会失败的命令，状态变 `failed`，`exit_code` 非零、日志里有 stderr。
4. 连续提交 50 个任务，并发数不超过 worker 数，且全部有最终状态（`GET /api/v1/tasks?limit=50`）。
5. 发布链路（真实环境跑过）：
   - 成功：`k8s_deploy`（nginx 1.25→1.26）+ `prometheus_verify`（`up >= 1`）→ `success`；
   - 失败自动回滚：`k8s_deploy`（1.26→1.25）+ `prometheus_verify`（`vector(0) >= 1`）→ 第 2 步失败 → 自动生成 `rollback` 任务把镜像改回 `nginx:1.26-alpine` → `rolled_back`；
   - 失败中止：`jenkins_build`（`ci-cd test`）构建 `FAILURE` → 发布 `failed`，后续步骤不再创建。

## V1 刻意不做

优先级队列、失败重试、分布式 Worker、MQ、容器化执行。日志先直接存 DB 字段，等单条日志超过几十 KB 再考虑挪到对象存储。

## 已知边界

- 单机单体：队列在进程内，重启后 DB 中仍为 `pending` 的任务不会自动重跑（重启恢复留待后续版本）。
- `shell` 执行器面向受信任的内部调用者，未做沙箱隔离；超时只终止直接子进程（`cmd.WaitDelay` 保证 Wait 及时返回，孙进程可能存活）。
- 无鉴权、无多租户、无指标/追踪导出。
- 最新一条任务的 `log` 会随 `GET` 一起返回，超大日志按 `OPS_TASK_MAX_LOG_BYTES` 截断。
