# Development Log

## 当前进度

- 当前阶段：阶段二 工作流引擎
- 当前任务：Phase 2.3 Worker（已完成）
- 最后完成日期：2026-12-23
- Git Commit：f6ed6c6ea232c3fb81bf99661f93c033a522e7c5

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

## 进行中

- [ ] 无

## 未完成

- [ ] 重试与失败策略、工作流 HTTP API
- [ ] 持久化 ID 生成（当前 Run ID 由 crypto/rand 生成）
- [ ] `/readyz` 数据库健康检查
- [ ] 真实 PostgreSQL 上的集成测试执行
- [ ] 将工具注册到 HTTP 服务并接入真实基础设施

## 测试结果

- 单元测试：通过（`go test ./...`；`internal/worker` 8 个测试、`internal/executor` 11 个测试全部通过；其余包测试通过）
- 集成测试：跳过（`OPSFLOW_TEST_DATABASE_DSN` 未设置；未用 Mock 代替真实数据库）
- 编译结果：通过（`go build ./...`、`go vet ./...`）
- 接口冒烟：Phase 1.1 验证仍有效
- 优雅关闭：代码已实现；Windows Git Bash 下发送 SIGTERM/SIGINT 未能触发 Go 信号处理，未在本机确认

## 技术问题

- 本机无 psql / sqlc / Docker；`127.0.0.1:5432` 有监听但未提供 DSN，因此 Repository 集成测试默认跳过，未用 Mock 冒充真实数据库。
- Windows Git Bash 中向进程发送 SIGTERM/SIGINT 未触发服务的优雅关闭日志，该项未在本机验证。
- 本机无 gcc，无法启用 cgo，因此 `go test -race` 竞态检测未执行。

## 下一步

- Phase 2.4：实现失败处理（重试、重试间隔、失败终止/跳过、取消、业务/系统错误区分）。
