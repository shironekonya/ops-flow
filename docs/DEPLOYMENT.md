# OpsFlow 部署指南

本文件描述 OpsFlow 服务端与迁移命令的部署步骤，覆盖环境准备、构建产物、PostgreSQL 初始化、配置与凭据、外部系统权限、systemd 托管、反向代理、验收、升级回滚与故障排查。

> 说明：仓库目前对 Kubernetes / Prometheus / Jenkins / PostgreSQL 的行为主要通过 fake clientset、`httptest.Server` 与内存存储验证（见 [REFERENCE.md](REFERENCE.md)「已知限制」）。下文的运行方式与代码实现（`cmd/server`、`cmd/migrate`、`internal/config`）一致，但首次上线请在测试环境按「验收」一节逐项确认。

## 1. 部署拓扑

OpsFlow 是单个无状态 HTTP 进程加一个一次性迁移命令，状态全部落在 PostgreSQL：

```text
                 ┌──────────────────────────────┐
  Jenkins ──────▶│  反向代理（可选，TLS/白名单）  │──┐
  （Webhook）     └──────────────────────────────┘  │
                                                    ▼
  运维/CI ───────▶ 反向代理 ──────────────────▶ opsflow (:8080)
   （工作流 API）                                │  ├─ PostgreSQL（工作流、run、步骤、发布去重、健康报告）
                                                 │  ├─ Kubernetes API（只读）
                                                 │  ├─ Prometheus HTTP API（只读查询）
                                                 │  ├─ Jenkins REST API（只读查询）
                                                 │  └─ 通知目标（可选：通用 Webhook / 企业微信 / SMTP 邮件）
                                                 │
                              opsflow-migrate ───┘（一次性，执行 migrations/*.up.sql）
```

| 组件 | 形态 | 说明 |
| --- | --- | --- |
| `opsflow` | 常驻进程 | HTTP 服务（`/healthz`、`/readyz`、`/api/v1/*`）+ 进程内 Worker（异步执行工作流） |
| `opsflow-migrate` | 一次性命令 | 按文件名顺序执行 `migrations/*.up.sql`，不会随服务启动自动运行 |
| PostgreSQL | 外部依赖 | 必需；`database.dsn` 为空时服务仍可启动，但工作流 API 全部返回 `503` |
| K8s / Prometheus / Jenkins | 外部依赖 | 可选；对应 `.enabled: true` 才注册工具，否则工作流引用这些工具会失败 |

**安全前提**：当前版本没有内置 HTTP 鉴权，也不提供 TLS。管理 API（创建工作流、提交/取消 run、查询运行记录）必须只在内网或回环地址暴露，对外统一通过反向代理做 TLS、访问控制或认证；Webhook 端点依赖 HMAC-SHA256 验签，但仍建议限制来源 IP。

## 2. 前置条件

### 构建环境

- Go 1.22 或更高版本（`go.mod` 声明 `go 1.22.0`）。
- 建议在 Linux 上构建；Windows 下 `make build` 会产出 `bin/opsflow.exe`，正式环境推荐交叉编译 Linux 静态二进制（见第 3 节）。

### 运行环境

- Linux（x86_64 或 arm64）。使用 `CGO_ENABLED=0` 构建的二进制不依赖 glibc/Go 运行时。
- PostgreSQL 12 及以上（迁移脚本用到 `JSONB`、`TIMESTAMPTZ` 与 `ADD COLUMN IF NOT EXISTS`）。
- 磁盘：仅需存放二进制、配置与 `migrations/` 目录；日志默认输出到 stdout，由 journald 或容器运行时收集。

### 网络连通性

| 方向 | 目标 | 默认端口 | 用途 |
| --- | --- | --- | --- |
| opsflow → PostgreSQL | 数据库地址 | 5432 | 全部持久化 |
| opsflow → K8s API Server | API Server（或 in-cluster Service） | 6443 | 只读查询 Deployment / Pod / Event / ReplicaSet |
| opsflow → Prometheus | `prometheus.url` | 9090（按实际） | 查询与指标验证 |
| opsflow → Jenkins | `jenkins.url` | 80/443（按实际） | Job / Build / 控制台日志查询 |
| opsflow → 通用 Webhook | `notify.webhook.url` | 80/443（按实际） | 推送健康报告（已启用时） |
| opsflow → 企业微信 | `qyapi.weixin.qq.com`（固定域名） | 443 | 群机器人 Webhook 与自建应用消息（已启用时） |
| opsflow → SMTP 邮件服务器 | `notify.smtp.host`（如 QQ 邮箱 `smtp.qq.com`） | 465（ssl）或 587（starttls） | 发送健康报告邮件（已启用时） |
| Jenkins → opsflow | `POST /api/v1/webhooks/jenkins` | 8080 或反代 443 | 发布事件回调 |
| 运维/CI → opsflow | `/api/v1/*`、`/healthz`、`/readyz` | 8080 或反代 443 | 工作流管理与健康探测 |

### 凭据清单

| 凭据 | 用途 | 最小权限 |
| --- | --- | --- |
| 数据库 DSN | `database.dsn` / `OPSFLOW_DATABASE_DSN` | 目标库的连接、读写与建表权限（建表仅迁移时需要） |
| kubeconfig | `kubernetes.kubeconfig` | 目标命名空间的只读权限，见第 6.1 节 |
| Prometheus 账号或 Token | `prometheus.username/password` 或 `prometheus.bearer_token` | 只读查询接口（`/api/v1/query`、`/api/v1/query_range`） |
| Jenkins 用户名 + API Token | `jenkins.username` / `jenkins.api_token` | 只读（查看 Job、Build 与构建日志） |
| Webhook Secret | `jenkins.webhook_secret` | 与 Jenkins Webhook 配置中的 Secret 相同，随机生成（如 `openssl rand -hex 32`） |
| 通知 Webhook Secret | `notify.webhook.secret` | 可选；非空时用于生成 `X-OpsFlow-Signature`，由接收端校验 |
| 企业微信群机器人 Key | `notify.wecom.group_webhook_url` | 群机器人 Webhook 地址，视为敏感凭据 |
| 企业微信自建应用凭据 | `notify.wecom.app.corp_id` / `corp_secret` / `agent_id` | 仅允许发送消息的应用，`corp_secret` 需严格保密 |
| QQ 邮箱 SMTP 授权码 | `notify.smtp.password` / `OPSFLOW_NOTIFY_SMTP_PASSWORD` | 在 QQ 邮箱「设置 → 账号 → POP3/IMAP/SMTP 服务」开启 SMTP 后生成，不是 QQ 登录密码；只填 `smtp.qq.com` 的发送账号与收件人 |

## 3. 构建产物

仓库需要**两个**二进制：服务端 `opsflow` 与迁移命令 `opsflow-migrate`（`make build` 只构建服务端）。

```bash
# 服务端（make build 等价于 go build -o bin/opsflow ./cmd/server）
make build

# 迁移命令需要单独构建
go build -o bin/opsflow-migrate ./cmd/migrate
```

在 Windows / macOS 构建机上交叉编译 Linux 产物：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/opsflow ./cmd/server
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/opsflow-migrate ./cmd/migrate
```

注意事项：

- 迁移 SQL **没有**打包进二进制，部署时必须一并拷贝 `migrations/` 目录（`opsflow-migrate -dir` 默认使用当前目录下的 `migrations`）。
- 服务端不会自动执行迁移，升级时需显式运行 `opsflow-migrate`。
- `configs/config.example.yaml` 可作为配置模板一并分发。

## 4. 目录与运行账号

推荐布局（可按运维规范调整）：

```bash
sudo useradd --system --home-dir /opt/opsflow --shell /usr/sbin/nologin opsflow
sudo mkdir -p /opt/opsflow/bin /etc/opsflow
sudo install -m 0755 dist/opsflow /opt/opsflow/bin/opsflow
sudo install -m 0755 dist/opsflow-migrate /opt/opsflow/bin/opsflow-migrate
sudo cp -r migrations /opt/opsflow/migrations
sudo chown -R opsflow:opsflow /opt/opsflow
```

最终布局：

```text
/opt/opsflow/
├── bin/
│   ├── opsflow
│   └── opsflow-migrate
└── migrations/
    ├── 000001_create_phase1_tables.up.sql
    ├── ...
    ├── 000005_release_events.up.sql
    └── 000006_health_reports.up.sql
/etc/opsflow/
├── config.yaml        # 非敏感配置，0640 root:opsflow
└── opsflow.env        # 敏感环境变量，0600 root:opsflow
```

## 5. 数据库初始化

### 5.1 创建用户与库

```sql
CREATE ROLE opsflow WITH LOGIN PASSWORD '<强密码>';
CREATE DATABASE opsflow OWNER opsflow ENCODING 'UTF8';
```

如希望迁移账号与运行账号分离，可额外创建一个仅具备 DML 权限的运行账号；当前版本两种账号共用同一份 `database.dsn`，迁移时再切换配置即可。

### 5.2 配置 DSN 并执行迁移

DSN 走环境变量，避免密码写入 YAML：

```bash
OPSFLOW_DATABASE_DSN='postgres://opsflow:<URL编码后的密码>@db.internal:5432/opsflow?sslmode=require' \
  /opt/opsflow/bin/opsflow-migrate -config /etc/opsflow/config.yaml -dir /opt/opsflow/migrations
```

- 成功输出 `migrations applied`，退出码 0。
- 密码含 `@`、`:`、`/`、`#` 等字符时必须做 URL 编码。
- 生产环境建议 DSN 带 `sslmode=require`（或 `verify-full`）；同机部署才考虑 `disable`。
- 迁移文件全部使用 `IF NOT EXISTS` 写法，重复执行不会破坏已有表结构；但仓库**没有**迁移版本记录表，不会跳过已应用文件，而是全部重放。不要手工修改已发布的迁移文件。
- 迁移后数据库表：`workflows`、`workflow_runs`、`step_runs`、`release_events`、`health_reports`。字段说明见 [DATA_MODEL.md](DATA_MODEL.md)。
- 迁移命令连接数据库的 Ping 超时为 5 秒，整体执行超时 30 秒；连不上会直接报错退出。

### 5.3 服务启动时的数据库行为

- `database.dsn` 非空：启动时连接并 Ping（5 秒超时），失败则进程退出（退出码 1），不会自动重试；由 systemd 的 `Restart` 接管重试。
- `database.dsn` 为空：打印 `database disabled: database.dsn is empty`，跳过数据库与 Worker，`/api/v1/*` 返回 `503`，仅健康检查可用。

## 6. 配置

### 6.1 生产配置示例

`/etc/opsflow/config.yaml`（敏感项留空，由 `/etc/opsflow/opsflow.env` 注入）：

```yaml
server:
  # 走反向代理时只监听回环；直接对外时改为内网地址，如 "10.0.1.10:8080"
  addr: "127.0.0.1:8080"
  read_timeout_seconds: 5
  write_timeout_seconds: 10
  idle_timeout_seconds: 60
  # 优雅停机总预算：同时用于 HTTP Shutdown 与 Worker 停止
  shutdown_timeout_seconds: 10

log:
  level: info
  format: json

database:
  dsn: ""                 # 由 OPSFLOW_DATABASE_DSN 注入
  max_open_conns: 10
  max_idle_conns: 5
  conn_max_lifetime_seconds: 300

kubernetes:
  enabled: true
  kubeconfig: "/etc/opsflow/kubeconfig"   # 集群内运行时可留空，自动使用 in-cluster 配置
  namespace: "prod"                        # 工具默认命名空间，可按步骤参数覆盖
  timeout_seconds: 10

prometheus:
  enabled: true
  url: "http://prometheus.internal:9090"
  username: ""            # 与 bearer_token 互斥，由环境变量注入其一
  password: ""
  bearer_token: ""
  timeout_seconds: 10

jenkins:
  enabled: true
  url: "https://jenkins.internal"
  username: ""            # 与 api_token 必须成对设置，由环境变量注入
  api_token: ""
  webhook_secret: ""      # 由环境变量注入；为空时 Webhook 端点返回 503
  timeout_seconds: 10
  max_log_bytes: 65536

release:
  enabled: true
  workflow_id: "wf-xxxxxxxx"          # 默认触发的工作流 ID
  job_workflows:                      # 按 Jenkins Job 覆盖，注意仅支持 YAML（无环境变量）
    deploy-app: "wf-yyyyyyyy"
  trigger_on_status: SUCCESS

notify:
  enabled: true                        # 关闭时仍会生成并持久化健康报告，但不推送
  on_status: [SUCCESS, FAILED]         # 终态过滤，可加 CANCELLED；大小写不敏感
  timeout_seconds: 10                  # 单个渠道的发送超时
  webhook:
    url: ""                            # 通用 Webhook 地址，由环境变量注入或直接填写
    secret: ""                         # 非空时加 X-OpsFlow-Signature: sha256=<hmac>
  wecom:
    group_webhook_url: ""              # 群机器人 Webhook，由环境变量注入
    app:                               # 企业微信自建应用消息，三个凭据需成套
      corp_id: ""
      corp_secret: ""
      agent_id: 0                      # 正整数，如 1000002
      to_user: "@all"                  # 默认 @all；也可填 to_party / to_tag
      to_party: ""
      to_tag: ""
  smtp:                                # QQ 邮箱示例；不需要邮件渠道时整段留空即可
    host: "smtp.qq.com"                # 按实际邮箱服务商填写，QQ 邮箱为 smtp.qq.com
    port: 465                          # 465=ssl（隐式 TLS），587=starttls
    username: ""                       # 发件邮箱地址，由环境变量注入
    password: ""                       # SMTP 授权码，由环境变量注入
    from: ""                           # 省略时使用 username
    to: []                             # 一个或多个收件人邮箱
    security: "ssl"                    # ssl / starttls / none（仅本地测试）
```

`/etc/opsflow/opsflow.env`（`chmod 600`、`chown root:opsflow`）：

```bash
OPSFLOW_DATABASE_DSN=postgres://opsflow:<password>@db.internal:5432/opsflow?sslmode=require
OPSFLOW_PROMETHEUS_BEARER_TOKEN=<token>
OPSFLOW_JENKINS_USERNAME=opsflow-ro
OPSFLOW_JENKINS_API_TOKEN=<api-token>
OPSFLOW_JENKINS_WEBHOOK_SECRET=<random-secret>
# 结果通知（按实际启用的渠道填写；至少配置一个渠道）
OPSFLOW_NOTIFY_ENABLED=true
OPSFLOW_NOTIFY_ON_STATUS=SUCCESS,FAILED
OPSFLOW_NOTIFY_WEBHOOK_URL=https://hooks.internal/opsflow
OPSFLOW_NOTIFY_WEBHOOK_SECRET=<random-secret>
OPSFLOW_NOTIFY_WECOM_GROUP_WEBHOOK_URL=https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
OPSFLOW_NOTIFY_WECOM_CORP_ID=ww<corpid>
OPSFLOW_NOTIFY_WECOM_CORP_SECRET=<corp-secret>
OPSFLOW_NOTIFY_WECOM_AGENT_ID=1000002
OPSFLOW_NOTIFY_WECOM_TO_USER=@all
# QQ 邮箱 SMTP（不需要可整组删除）
OPSFLOW_NOTIFY_SMTP_HOST=smtp.qq.com
OPSFLOW_NOTIFY_SMTP_PORT=465
OPSFLOW_NOTIFY_SMTP_USERNAME=<your-qq>@qq.com
OPSFLOW_NOTIFY_SMTP_PASSWORD=<qq-smtp-auth-code>
OPSFLOW_NOTIFY_SMTP_FROM=<your-qq>@qq.com
OPSFLOW_NOTIFY_SMTP_TO=<recipient>@qq.com
OPSFLOW_NOTIFY_SMTP_SECURITY=ssl
```

### 6.2 配置加载与校验规则

配置文件优先级：`-config` 参数 > 环境变量 `OPSFLOW_CONFIG` > 默认 `configs/config.yaml`。YAML 未知字段会直接报错（`KnownFields`），环境变量覆盖发生在 YAML 之后、统一校验之前。

启动时会被拒绝的常见组合：

- `prometheus.enabled: true` 但 `prometheus.url` 为空；`prometheus.username` 与 `prometheus.bearer_token` 同时设置。
- `jenkins.enabled: true` 但 `jenkins.url` 为空；`jenkins.username` 与 `jenkins.api_token` 只设置了其中一个。
- `release.enabled: true` 但 `jenkins.webhook_secret` 为空，或 `release.workflow_id` 与 `release.job_workflows` 都为空。
- `notify.enabled: true` 但四个渠道（webhook / 企业微信 / SMTP / 企业微信应用）都未配置；`notify.webhook.url` / `notify.wecom.group_webhook_url` 非空但不是 http/https；`notify.on_status` 含非法状态（仅允许 `SUCCESS` / `FAILED` / `CANCELLED`）；`notify.timeout_seconds <= 0`；`agent_id < 0`。
- 企业微信应用凭据只填了一部分：`corp_id` / `corp_secret` / 正整数 `agent_id` / `to_user`、`to_party`、`to_tag` 至少一个；只要改动了应用渠道任一字段（包括把 `to_user` 从默认 `@all` 改成其他值），整套凭据与接收人必须完整。
- SMTP 渠道任一字段出现但不完整（缺 `host` / `username` / `password` 或 `to` 为空）；`smtp.port` 不在 1～65535；`smtp.security` 不是 `ssl` / `starttls` / `none`；`smtp.from` 或 `smtp.to` 中含非法邮箱地址。
- `database.max_idle_conns > database.max_open_conns`；超时/连接数等正整数项 `<= 0`；`log.level` 不在 `debug/info/warn/error`；`log.format` 不在 `json/text`。
- 环境变量中的整型/布尔值格式错误，或字符串项为空。

全部字段与对应环境变量见 [REFERENCE.md](REFERENCE.md)「配置」一节。

### 6.3 关于 Worker 并发

`cmd/server` 以 `worker.Config{Logger: logger}` 装配 Worker，未从配置文件暴露并发度：当前**固定并发 1、队列缓冲 16**。

- 同一时刻只执行 1 个 run，其余 run 按提交顺序排队；队列满（已有 16 个等待）时提交请求会阻塞直到有空位。
- 单条工作流可能包含较长的轮询步骤（如 `kubernetes.release_check` 默认等待 60 秒），高发布频率场景下需评估排队延迟；需要更高并发时需修改 `cmd/server/main.go` 中的 `worker.Config` 并重新构建。

## 7. 外部系统权限

### 7.1 Kubernetes 只读 RBAC

全部 K8s 工具只做以下读取：`Deployments.Get`、`ReplicaSets.List`、`Pods.Get/List`、`Events.List`。以 ServiceAccount 为例（集群内运行时绑定到挂载的 Token；集群外运行时把对应 kubeconfig 交给 opsflow）：

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: opsflow
  namespace: prod
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: opsflow-readonly
  namespace: prod
rules:
  - apiGroups: ["apps"]
    resources: ["deployments"]
    verbs: ["get"]
  - apiGroups: ["apps"]
    resources: ["replicasets"]
    verbs: ["list"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
  - apiGroups: [""]
    resources: ["events"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: opsflow-readonly
  namespace: prod
subjects:
  - kind: ServiceAccount
    name: opsflow
    namespace: prod
roleRef:
  kind: Role
  name: opsflow-readonly
  apiGroup: rbac.authorization.k8s.io
```

- 需要跨多个命名空间时，在每个目标命名空间重复创建 Role/RoleBinding（或使用 ClusterRole + RoleBinding），不要直接授予集群级写权限。
- 集群外运行时，kubeconfig 文件属主应为 `opsflow` 或 `root:opsflow`，权限 `0600`；`kubernetes.kubeconfig` 为空时按 `KUBECONFIG` → `~/.kube/config` → in-cluster 顺序发现。注意 systemd 下 `opsflow` 用户没有家目录时 `~/.kube/config` 不可用，建议显式配置路径。
- 工具只读，不执行 apply / delete / rollout restart / 删除 Pod 等写操作。

### 7.2 Prometheus

- `prometheus.url` 填 HTTP API 根地址（如 `http://prometheus.internal:9090`），不要带 `/api/v1` 后缀。
- 若启用了认证，选择 Basic（`username` + `password`）或 Bearer（`bearer_token`）其一；推荐用 Token 并通过环境变量注入。
- `metrics_check` 会在一次调用内做多轮查询，建议确认 Prometheus 侧没有针对该只读账号的低 QPS 限流。

### 7.3 Jenkins

- 创建一个只读账号（如 `opsflow-ro`）并生成 API Token，填 `jenkins.username` 与 `OPSFLOW_JENKINS_API_TOKEN`。权限至少能读取目标 Job、Build 与构建日志；Job 位于 folder 下时，需要同时具备各层 folder 的读取权限。
- 服务端只读 Jenkins，不会触发构建。第一版只做查询与接收事件。

### 7.4 Webhook 配置

1. 生成 Secret：`openssl rand -hex 32`，同时写入 `OPSFLOW_JENKINS_WEBHOOK_SECRET` 与 Jenkins 侧 Webhook 配置。
2. Jenkins Webhook URL 指向 `http(s)://<opsflow 域名或内网地址>/api/v1/webhooks/jenkins`，请求头携带 `X-Hub-Signature-256: sha256=<对原始请求体的 HMAC-SHA256 十六进制>`。
3. 载荷至少包含 Job 名（`name`、`job`、`job_name` 或 `full_name` 之一）与正整数 `build.number`；`build.status`（或 `build.result` / `build.phase`）用于匹配 `release.trigger_on_status`，`application` / `environment` 可来自顶层字段或构建参数 `APP_NAME`、`APPLICATION`、`ENV`、`ENVIRONMENT` 等。示例：

   ```json
   {
     "name": "deploy-app",
     "build": {
       "number": 101,
       "status": "SUCCESS",
       "url": "https://jenkins.internal/job/deploy-app/101/"
     }
   }
   ```

4. 触发前请先通过 API 创建好目标工作流并拿到 `wf-...` ID，填入 `release.workflow_id` 或 `job_workflows`。

### 7.5 结果通知配置

健康报告在 run 进入终态后由 `report.Service` 生成并写入 `health_reports`（无需额外配置，只需 `000006` Migration）；第三方推送由 `notify.*` 控制：

- **启用与过滤**：`notify.enabled: true` 后生效；`notify.on_status` 默认 `[SUCCESS, FAILED]`，需要取消也通知时追加 `CANCELLED`。未启用时报告仍照常落库，可通过 `GET /api/v1/runs/{id}/report` 查询。
- **通用 Webhook**：填写 `notify.webhook.url`。请求为 `POST` JSON，结构为 `{event:"workflow.report", sent_at, title, result, summary, report}`；`notify.webhook.secret` 非空时附带 `X-OpsFlow-Signature: sha256=<hex>`，接收端应按原始请求体重算 HMAC-SHA256 比对。响应需为 2xx。
- **企业微信群机器人**：在企业微信群中添加群机器人，复制 Webhook 地址填入 `notify.wecom.group_webhook_url`（或 `OPSFLOW_NOTIFY_WECOM_GROUP_WEBHOOK_URL`）。消息类型为 `markdown`，超过 4000 字节会按 UTF-8 边界截断并追加提示。响应 `errcode` 非 0 视为失败。
- **企业微信应用消息**：在企业微信管理后台创建自建应用，获取 `corp_id`（我的企业 → 企业 ID）、`corp_secret`（应用 Secret）与 `agent_id`，填入 `notify.wecom.app.*`；接收人默认 `to_user: "@all"`，可改为指定成员/部门/标签（`to_party` / `to_tag`）。服务会调用 `gettoken` 获取 `access_token` 并内存缓存（提前 5 分钟过期），消息类型同样为 `markdown`（上限 2000 字节），遇 `40014` / `42001`（token 无效/过期）会刷新 token 重试一次。请确保服务器能访问 `https://qyapi.weixin.qq.com`，并在企业微信后台把服务器出口 IP 加入应用的可信 IP 列表。
- **SMTP 邮件**：填写 `notify.smtp.*` 或 `OPSFLOW_NOTIFY_SMTP_*`。以 QQ 邮箱为例：在 QQ 邮箱「设置 → 账号」中开启 POP3/IMAP/SMTP 服务并生成**授权码**，配置 `host: smtp.qq.com`、`port: 465`、`security: ssl`、`username/from` 为你的 QQ 邮箱地址、`password` 为授权码、`to` 填收件邮箱（可填自己或其他邮箱）。服务以 UTF-8 纯文本 + base64 正文发送邮件（主题为报告标题，正文复用报告 Markdown，超过 64 KiB 截断），使用 `AUTH PLAIN` 认证；`from` 省略时取 `username`；端口 465 默认 `ssl`，其他端口默认 `starttls`；`none` 仅用于本地假 SMTP 测试。日志错误中不会输出授权码。
- **多渠道路由与隔离**：四个渠道可同时配置，各自独立超时顺序发送；某渠道失败只记录日志（含渠道名与错误），不影响其他渠道与主执行流程；通知不重试、不落发送记录表，属于尽力投递。
- **优雅停机**：停机时先停止 Worker，再在剩余停机预算内等待已触发的通知 goroutine 完成；预算不足时未发完的通知会被丢弃。

## 8. 启动与 systemd 托管

先在前台试运行确认配置加载与依赖连通：

```bash
# 将 opsflow.env 中的变量导入当前 shell（含特殊字符的密码不会被拆词）
set -a; . /etc/opsflow/opsflow.env; set +a
sudo -E -u opsflow /opt/opsflow/bin/opsflow -config /etc/opsflow/config.yaml
```

若 sudoers 禁止 `-E`，直接使用下方的 systemd 单元启动并查看日志即可。

启动日志（JSON）应依次出现 `database connected`、已启用工具的 `... tools registered`、`worker started for workflow API`、`starting opsflow server`，若启用自动触发还会有 `release trigger enabled`，启用通知时会出现 `notifications enabled`（带 `on_status` 字段）。

`/etc/systemd/system/opsflow.service`：

```ini
[Unit]
Description=OpsFlow workflow automation server
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
User=opsflow
Group=opsflow
WorkingDirectory=/opt/opsflow
EnvironmentFile=/etc/opsflow/opsflow.env
ExecStart=/opt/opsflow/bin/opsflow -config /etc/opsflow/config.yaml
Restart=on-failure
RestartSec=5s
# 应大于 server.shutdown_timeout_seconds，避免未完成优雅停机就被强杀
TimeoutStopSec=30s

NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/opsflow
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now opsflow
sudo systemctl status opsflow
sudo journalctl -u opsflow -f
```

停机与重启语义（升级前务必了解）：

- 收到 `SIGTERM` 后先 `http.Server.Shutdown`（预算 `server.shutdown_timeout_seconds`），再停止 Worker；Worker 停止会取消正在执行的 run，执行器将其标记为 `CANCELLED`，不会保留进度。
- 进程异常崩溃遗留的 `RUNNING` run，在下次启动恢复时统一标记为 `FAILED`，不会自动重跑；`PENDING` 的 run 会重新入队执行。
- 进入终态（`SUCCESS` / `FAILED` / `CANCELLED`）的 run 不会被执行器重复执行。

## 9. 反向代理（Nginx 示例）

服务全部路由（`/healthz`、`/readyz`、`/api/v1/*`，含 Jenkins Webhook）由同一个端口提供，可按路径在反代上拆分访问控制：

```nginx
upstream opsflow {
    server 127.0.0.1:8080;
    keepalive 16;
}

server {
    listen 443 ssl;
    server_name opsflow.internal;
    # ssl_certificate / ssl_certificate_key 按实际配置

    # Webhook 请求体上限 1 MiB，预留余量
    client_max_body_size 2m;

    # Jenkins Webhook：仅允许 Jenkins 出口 IP，不做额外认证（依赖 HMAC 验签）
    location = /api/v1/webhooks/jenkins {
        allow 10.0.2.15;
        deny all;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_pass http://opsflow;
    }

    # 管理 API：仅内网网段；如有统一 SSO/网关可在此叠加认证
    location /api/v1/ {
        allow 10.0.0.0/8;
        deny all;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_pass http://opsflow;
    }

    location = /healthz {
        proxy_pass http://opsflow;
    }

    location = /readyz {
        proxy_pass http://opsflow;
    }
}
```

- 代理不要改写 Webhook 请求体，且需保留 `X-Hub-Signature-256` 请求头（Nginx 默认透传所有请求头）。
- 不要为 Webhook 路径配置 Basic Auth，否则 Jenkins 侧不会自动携带。
- API 是异步模型：创建工作流与提交 run 都是短请求，长耗时发生在后台 Worker 中，无需放大 `proxy_read_timeout`；默认值即可。

## 10. 部署后验收

以下命令假设服务监听 `127.0.0.1:8080`，经反代时替换地址。

### 10.1 健康检查

```bash
curl -i http://127.0.0.1:8080/healthz   # 200 {"status":"ok"}
curl -i http://127.0.0.1:8080/readyz    # 200 {"status":"ready"}
```

注意 `/readyz` 当前不检查数据库与外部系统连通性，仅表示进程可服务；数据库是否可用需结合启动日志与 API 返回判断。

### 10.2 工具注册确认

查看启动日志中 `kubernetes tools registered`、`prometheus tools registered`、`jenkins tools registered` 的 `tools` 列表；未启用或初始化失败的工具不会出现在列表中，对应步骤执行时会以「工具未注册」失败（业务错误，不重试）。

### 10.3 工作流 API 冒烟

```bash
# 1) 创建工作流，记录返回的 id（形如 wf-...）
curl -s -X POST http://127.0.0.1:8080/api/v1/workflows \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "deploy-smoke",
    "max_execution_time": "30s",
    "steps": [
      {"id": "pods", "tool": "kubernetes.pod_status", "timeout": "10s",
       "config": {"deployment": "deploy-app"}}
    ]
  }'

# 2) 提交 run，记录返回的 run_id
curl -s -X POST http://127.0.0.1:8080/api/v1/workflows/<wf-id>/runs \
  -H 'Content-Type: application/json' -d '{"input": {}}'

# 3) 查询 run 与步骤（异步执行，稍后查询直至终态）
curl -s http://127.0.0.1:8080/api/v1/runs/<run-id>
curl -s http://127.0.0.1:8080/api/v1/runs/<run-id>/steps

# 4) 查询健康报告（run 进入终态后生成；未生成返回 404）
curl -s http://127.0.0.1:8080/api/v1/runs/<run-id>/report
```

预期 run 从 `PENDING` 进入 `RUNNING`，最终为 `SUCCESS` 或 `FAILED`；报告返回 `result`（`passed` / `failed`）、`healthy`、`reasons` 与各工具汇总，且 `result` 与 `healthy` 应与 run 终态及步骤输出一致。若返回 `503`，检查 `database.dsn` / `OPSFLOW_DATABASE_DSN` 是否为空；若 run 失败且报错指向权限或资源不存在，回到第 7 节核对凭据。

### 10.4 通知自测

启用 `notify.enabled: true` 后，触发一条会快速结束的 run（如上例），在 `GET /api/v1/runs/<run-id>/report` 返回 `200` 后观察：

- 通用 Webhook 接收端收到 `event: "workflow.report"` 的 POST；若配置了 `secret`，校验 `X-OpsFlow-Signature` 与原始请求体的 HMAC-SHA256 一致。没有外部接收端时，可先用内置模拟接收端验证：
  ```bash
  go run ./cmd/mock-webhook -addr 127.0.0.1:18080 -secret test-secret
  ```
  并把 `notify.webhook.url` 设为 `http://127.0.0.1:18080/hook`、`notify.webhook.secret` 设为 `test-secret`；接收端会校验签名并打印通知信封与摘要（`-quiet` 只打印摘要，不带 `-secret` 跳过验签）。
- 企业微信群收到 markdown 卡片；企业微信应用消息收到同格式消息；SMTP 收件箱收到主题为「OpsFlow 发布验证通过/失败 - <job>」的纯文本邮件（QQ 邮箱可发送给自己，注意查收垃圾箱）。发送成功时日志有 `health report notification sent`（带 `channel`、`run_id`、`result`，SMTP 渠道的 `channel` 为 `smtp`），失败时为 `send health report notification failed`（带 `channel` 与 `error`）。
- 若 run 状态不在 `notify.on_status` 中（例如仅配置了 `SUCCESS` 而 run 失败），不应收到通知。
- 通知为异步发送，报告可查询后稍有延迟属正常；单渠道失败不会影响报告与 run 状态。

### 10.5 Webhook 验签自测

```bash
BODY='{"name":"deploy-app","build":{"number":101,"status":"SUCCESS","url":"https://jenkins.internal/job/deploy-app/101/"}}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$OPSFLOW_JENKINS_WEBHOOK_SECRET" -hex | awk '{print $NF}')
curl -s -X POST http://127.0.0.1:8080/api/v1/webhooks/jenkins \
  -H "X-Hub-Signature-256: sha256=$SIG" \
  -H 'Content-Type: application/json' \
  -d "$BODY"
```

预期返回 `200`，包含 `received: true` 与标准化事件字段；启用 `release.enabled` 且状态匹配时还会有 `triggered: true` / `run_id`，重复投递同一 job+build 返回 `duplicate: true`。注意 `printf '%s'` 不要带尾部换行，否则与 Jenkins 计算的原始字节不一致导致 `401`。

## 11. 升级与回滚

### 升级步骤

1. 备份数据库：`pg_dump -Fc -d opsflow -f opsflow-$(date +%F).dump`。
2. 观察在途任务：`GET /api/v1/runs/<id>` 或查询 `workflow_runs` 中 `PENDING`/`RUNNING` 记录，等待其结束，或在可接受范围内了解它们会被取消/标记失败。
3. 构建并替换二进制（`opsflow`、`opsflow-migrate`）与 `migrations/` 目录。
4. 先执行迁移再重启服务（当前迁移均为向后兼容的增量变更：新增表、带默认值的新增列）：
   ```bash
   systemctl stop opsflow
   /opt/opsflow/bin/opsflow-migrate -config /etc/opsflow/config.yaml -dir /opt/opsflow/migrations
   systemctl start opsflow
   ```
5. 按第 10 节复验。

### 回滚

- 二进制回滚：停止服务，换回旧版本 `opsflow` 后启动；当前迁移只做增量扩展，旧版本二进制通常可直接在已迁移的库上运行（多余的表/列不影响旧代码）。
- 如需回退表结构：仓库没有迁移版本表，也没有自动回滚命令；需人工确认已应用的迁移后，按倒序用 `psql` 执行对应 `migrations/*.down.sql`。执行前务必先备份。
- 回滚后再次升级时，`IF NOT EXISTS` 的迁移文件可重放，但若曾执行 `down` 造成结构差异，请人工核对。

## 12. 故障排查

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| 启动报 `invalid config "...": ...` | YAML 字段名拼写错误（未知字段会被拒绝）或配置组合非法 | 对照第 6.2 节与 [REFERENCE.md](REFERENCE.md)「配置」表修正 |
| 启动报 `apply environment overrides: ...` | 环境变量整型/布尔值格式错误或字符串为空 | 检查 `opsflow.env` 中对应变量 |
| 启动报 `ping postgres: ...` | DSN 错误、密码未 URL 编码、网络/防火墙、数据库未启动 | 用 `psql` 以同一 DSN 验证；服务不做重试，依赖 systemd 重启 |
| 启动报 `initialize kubernetes client` | kubeconfig 路径不可读、内容无效、未登录集群 | 用 `kubectl --kubeconfig ... get pods -n <ns>` 以同一用户验证 |
| 启动报 `initialize prometheus client` / `initialize jenkins client` | URL 非法或为空 | 检查 `prometheus.url` / `jenkins.url`，地址需带 `http(s)://` |
| 工作流 API 全部 `503` | `database.dsn` 为空，服务以无数据库模式启动 | 配置 DSN 后重启；查看日志 `database disabled` |
| API 返回 `405` | 请求方法不匹配（标准库路由返回纯文本） | 核对路径与方法 |
| 工作流步骤失败，提示工具未注册 | 对应 `kubernetes/prometheus/jenkins.enabled` 为 `false`，或工具名拼写错误 | 启用对应配置并重启，核对启动日志中的工具列表 |
| 步骤报权限不足 / 资源不存在 | RBAC 缺少 `get/list` 权限，或 deployment/pod 名、namespace 不存在 | 按第 7.1 节补齐 Role 权限；确认步骤中的 `namespace` |
| `kubernetes.release_check` 或 `prometheus.metrics_check` 提前超时 | 步骤 `timeout` 小于工具内部等待时间（`release_check` 默认 `timeout_seconds: 60`；`metrics_check` 按采样次数与间隔推算） | 同时调大步骤 `timeout` 与工作流 `max_execution_time`，或调小工具参数 |
| Webhook 返回 `503` | `jenkins.webhook_secret` 未配置 | 设置 `OPSFLOW_JENKINS_WEBHOOK_SECRET` 并重启 |
| Webhook 返回 `401` | Secret 不一致、签名头缺失/格式错误、代理改写了请求体 | 核对两端 Secret 与原始字节；确认未做 JSON 重编码或添加换行 |
| Webhook 返回 `413` | 请求体超过 1 MiB | 检查 Jenkins Webhook 载荷，或在反代限制 `client_max_body_size` |
| Webhook 返回 `400` | 载荷缺少 Job 名或正整数 `build.number` | 对照第 7.4 节与 [REFERENCE.md](REFERENCE.md)「发布事件接入」检查载荷字段 |
| Webhook 返回 `500` | 触发工作流失败（如 `workflow_id` 指向的工作流不存在或已禁用、数据库写入失败） | 查看日志中 `trigger workflow from release event`；去重占位已回滚，修复后可重投 |
| Webhook 返回 `200` 但 `triggered:false` | 构建状态不匹配 `release.trigger_on_status`，或事件重复 | 查看响应中 `reason` 与 `duplicate` 字段 |
| 重启后原有 run 变成 `FAILED` | 上次进程异常退出遗留 `RUNNING`，启动恢复逻辑将其标记失败且不自动重跑 | 重新提交该 run |
| 重启后原有 run 变成 `CANCELLED` | 优雅停机主动取消了在途 run | 升级前等待在途 run 结束，或重新提交 |
| 提交 run 请求变慢或阻塞 | Worker 并发固定 1，队列缓冲 16 已满 | 等待排队 run 执行完成；持续出现需评估发布频率或调整 `cmd/server` 并发配置 |
| 启动报 `invalid config ... notify` / `initialize notifier` | `notify.enabled: true` 但未配置任何渠道、URL 非法、`on_status` 非法或企业微信应用凭据不完整 | 对照第 6.2、7.5 节补全配置；环境变量中 `OPSFLOW_NOTIFY_*` 需完整成套 |
| 报告接口返回 `404 report not found` | run 未进入终态或报告尚未生成（或 run 不存在且报告不存在） | 先确认 `GET /api/v1/runs/<id>` 为 `SUCCESS/FAILED/CANCELLED`；仍为 404 时查看日志中报告生成/保存错误 |
| 报告接口返回 `503` | 未配置数据库或报告存储不可用 | 配置 DSN 并确认 `000006` Migration 已应用 |
| 通知未送达（无日志也无消息） | `notify.enabled` 为 `false`、run 状态不在 `notify.on_status`、或渠道未配置 | 检查启动日志 `notifications enabled` 与 `on_status` 配置；搜索日志中 `health report notification`（成功 `sent` / 失败 `failed` + `channel` + `error`） |
| 通用 Webhook 通知失败 | 接收端非 2xx、超时、URL 不可达或签名校验不通过 | 用 `curl` 直接访问 URL；核对接收端校验的是原始请求体与 `X-OpsFlow-Signature`；关注 `notify.timeout_seconds` |
| 企业微信群机器人通知失败 | Webhook 地址错误、key 失效、消息被拒（`errcode` 非 0）或出站网络不通 | 核对 `group_webhook_url` 与日志中的 `errcode`/`errmsg`；确认服务器可访问 `qyapi.weixin.qq.com:443` |
| 企业微信应用消息通知失败 | `corp_id`/`corp_secret`/`agent_id` 不匹配、服务器 IP 不在可信 IP、接收人不在应用可见范围 | 核对日志中的企业微信 `errcode`/`errmsg`（如 `40014`/`42001` 为 token 问题，服务会自动刷新重试一次）；在管理后台检查应用可见范围与可信 IP |
| SMTP 邮件通知失败：`smtp auth: 535 ...` | QQ 邮箱使用了登录密码而非授权码、授权码失效或未开启 SMTP 服务 | 在 QQ 邮箱设置中重新生成授权码，确认使用的是 `smtp.qq.com` 与 `username` 为完整邮箱地址 |
| SMTP 邮件通知失败：`smtp dial` / `connection refused` / `i/o timeout` | 出站 465/587 被防火墙拦截、端口与 `security` 不匹配或 `host` 填错 | 确认服务器可访问 `smtp.qq.com:465`；QQ 邮箱 465 配 `security: ssl`（或 587 配 `starttls`）；核对 `notify.smtp.host` |
| SMTP 通知日志报 `starttls` 失败 | 对 465 端口使用了 `starttls` 或对 587 端口使用了 `ssl` | 465 使用 `security: ssl`，587 使用 `security: starttls` |
| 本地模拟 Webhook 无输出或 401 | 启动地址/端口与 `notify.webhook.url` 不一致，或两端 `secret` 不一致 | 确认 `cmd/mock-webhook` 仍在运行且 `-addr`/`-path` 与 URL 对应；核对 `-secret` 与 `notify.webhook.secret` 相同 |
| 中文/特殊字符日志乱码或换行异常 | 以 `text` 格式输出到控制台或 Windows 终端编码不一致 | 生产使用 `log.format: json` 并交由 journald 收集 |

## 13. 已知限制与后续

- 无内置 HTTP 鉴权与 TLS；管理 API 必须置于可信内网或反代之后。
- 无内置 `/metrics` 与请求级监控；可观测性依赖结构化日志与 `/healthz`、`/readyz`。
- Worker 并发与队列容量未配置化（`cmd/server` 固定为 1 / 16）。
- `/readyz` 不检查数据库或外部系统连通性。
- 迁移无版本跟踪表，依靠 `IF NOT EXISTS` 保证可重放，不支持自动回滚。
- 健康报告与结果通知尚未在真实 PostgreSQL / 真实企业微信 / 真实 SMTP 邮箱 / 真实 Webhook 接收端上验证（本机仅通过 `httptest.Server`、本地假 SMTP 服务器与内存实现验证），首次上线请按第 10.3、10.4 节确认。
- 通知为异步尽力投递，失败只记录日志、不重试、不落发送记录表；支持通用 Webhook、企业微信群机器人、企业微信应用消息与 SMTP 邮件四类渠道，不内置个人微信推送（可使用 PushPlus/Server酱等第三方中转或本地模拟）；`/report` 仅在 run 终态生成一次，不提供重算接口。
- 服务端、工具与数据库链路尚未在真实 K8s / Prometheus / Jenkins / PostgreSQL 上做端到端验证；首次上线请按第 10 节逐项确认，并参考 [INTEGRATION_TEST.md](INTEGRATION_TEST.md) 使用 `OPSFLOW_INTEGRATION_*` 在真实环境运行可选的集成测试套件。
