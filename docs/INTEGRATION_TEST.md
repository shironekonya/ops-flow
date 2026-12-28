# 集成测试指南（Phase 3.5 / Day 14）

本文件描述 OpsFlow 阶段三的集成测试：验证 Kubernetes、Prometheus、Jenkins 三个工具适配器能够被 `WorkflowExecutor` 统一调度，并且基础设施异常能够按既定分类透传到执行记录。

## 测试分层

| 层级 | 位置 | 依赖 | 目的 |
| --- | --- | --- | --- |
| 单元测试 | `internal/k8sclient`、`internal/promclient`、`internal/jenkinsclient`、`internal/tools/{kubernetes,prometheus,jenkins}` | fake clientset / `httptest.Server` | 验证单个客户端与工具的正确性（参数、输出、错误分类） |
| 集成测试（默认） | `internal/integration` | fake clientset / `httptest.Server` | 通过一份 YAML 工作流串联三个真实工具适配器，验证统一调用与异常透传，无需外部服务 |
| 真实基础设施套件（可选） | `internal/integration/live_test.go` | 真实 K8s / Prometheus / Jenkins | 在具备环境的机器上对真实基础设施复验；未配置环境变量时自动跳过 |

集成测试不改动任何已验收的工具接口签名（`tools.Tool`、`tools.InputValidator`），也不引入生产代码依赖。

## 默认集成测试夹具

`internal/integration/harness_test.go` 中的 `testbed` 搭建完整执行链：

- **Kubernetes**：`k8s.io/client-go/kubernetes/fake` 预置 Deployment / Pod / ReplicaSet / Event，可通过 reactor 注入超时与权限错误。
- **Prometheus / Jenkins**：`httptest.Server` 模拟 HTTP API，可按用例替换 handler 注入超时、`401` / `404` / `500`、畸形响应。
- **统一装配**：`k8sclient.NewWithInterface` + `promclient.New` + `jenkinsclient.New`，三个 `RegisterAll` 注册到**同一个** `tools.ToolRegistry`，再由 `executor.NewStepExecutor` + `executor.NewWorkflowExecutor` + 内存 store 驱动。
- **执行入口**：`workflow.Parse(YAML) → ValidateTools → ToModel → ExecuteRequest → WorkflowExecutor.Execute`，与生产路径一致。

## 场景与任务书映射

| 任务书 Phase 3.5 项 | 测试用例 |
| --- | --- |
| 所有工具由 `WorkflowExecutor` 统一调用 | `TestWorkflowChainsAllThreeTools`：一份 YAML 顺序执行 `kubernetes.diagnose` → `prometheus.query`（模板）→ `jenkins.build_status`，验证 3 个 StepRun 均 SUCCESS、`attempts=1`、run SUCCESS |
| K8s 连接测试 | `TestKubernetesConnectionAndFaults`、`TestKubernetesReactorTimeoutAndPermission` |
| Prometheus 查询测试 | `TestPrometheusFocusMetricsAndEmptyResult`（`up` / `container_cpu_usage` / `http_error_rate` / `query_range`、空结果 `count=0`） |
| Jenkins API 测试 | `TestJenkinsBuildAndLog`（Build Number 自动关联、日志截断） |
| 超时测试 | `TestTimeoutPropagation`（`step.Timeout` 触发系统错误并重试；`max_execution_time` 整条 deadline） |
| 认证失败测试 | `TestAuthenticationFailurePropagation`（Jenkins / Prometheus `401` → 业务错误、`attempts=1`、凭据不泄漏） |
| 资源不存在测试 | `TestResourceNotFoundPropagation`（K8s / Jenkins `404` → 业务错误不重试、异常透传到 `StepRun.Error`） |
| 异常响应测试 | `TestMalformedAndServerErrorResponses`（畸形 JSON 归系统错误；瞬时 `500` 重试后成功） |
| 失败策略与透传 | `TestSkipFailurePolicyAcrossTools`（`on_failure: skip` 在三工具工作流中继续后续步骤，整条 run 仍 FAILED） |

## 步骤间输入传递的约束

`WorkflowExecutor` 将每步输出作为下一步输入，并与该步 `Config` 合并（`Config` 覆盖同名字段）。这带来两个实践约束，集成测试已显式覆盖：

- 串联多个工具时，每个步骤的 `Config` 应提供自身所需参数（见 `examples/release-verify.yaml`）。
- 连续调用两个 `prometheus.query` 时，前一步输出含 `query` 字段，会与后一步的 `template` 触发互斥校验；如需连续查询，应在独立工作流中运行或用 `query` 显式覆盖。

## 集成中发现并修复的缺陷

Phase 3.5 在验证 YAML 工作流模板变量时发现 `internal/tools/prometheus/common.go` 的 `stringMap` 仅识别 `map[string]any` / `map[string]string`，而 YAML 解码的嵌套 `template_vars` 类型为 `model.JSONObject`（`map[string]any` 的命名类型），导致 `template_vars` 静默失效。已修复为同时接受 `model.JSONObject`，并新增 `TestTemplateVarsAcceptsJSONObject` 回归测试。工具接口签名未变。

## 运行

```bash
# 运行全部集成测试（无需外部服务）
go test -count=1 ./internal/integration/...

# 运行全量测试
go test -count=1 ./...
```

### 真实基础设施套件（可选）

以下测试默认跳过，仅在对应环境变量齐全时连接真实服务，凭据只从环境变量读取、不写入日志：

```bash
export OPSFLOW_INTEGRATION_KUBECONFIG=/path/to/kubeconfig   # 可省略，走默认发现
export OPSFLOW_INTEGRATION_NAMESPACE=default
export OPSFLOW_INTEGRATION_DEPLOYMENT=deploy-app
export OPSFLOW_INTEGRATION_PROMETHEUS_URL=http://127.0.0.1:9090
export OPSFLOW_INTEGRATION_JENKINS_URL=http://127.0.0.1:8080
export OPSFLOW_INTEGRATION_JENKINS_JOB=deploy-app
export OPSFLOW_INTEGRATION_JENKINS_USERNAME=opsflow          # 可选
export OPSFLOW_INTEGRATION_JENKINS_API_TOKEN=...             # 可选
go test -count=1 -v ./internal/integration/...
```

- `TestLiveKubernetesConnection` 需要 `OPSFLOW_INTEGRATION_DEPLOYMENT`。
- `TestLivePrometheusQuery` 需要 `OPSFLOW_INTEGRATION_PROMETHEUS_URL`。
- `TestLiveJenkinsAPI` 需要 `OPSFLOW_INTEGRATION_JENKINS_URL` 与 `OPSFLOW_INTEGRATION_JENKINS_JOB`。

本机无 kubeconfig / kubectl / k3s、无 Prometheus、无 Jenkins，因此真实套件在本机未执行；默认集成测试全部基于 fake clientset 与 `httptest.Server`。

## 示例工作流

`examples/release-verify.yaml` 提供串联三工具的完整 YAML 示例，可直接通过 `POST /api/v1/workflows` 提交（前提是在配置中启用对应工具并具备可用基础设施）。
