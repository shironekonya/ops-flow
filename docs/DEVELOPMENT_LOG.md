# Development Log

## 当前进度

- 当前阶段：阶段一 工程初始化
- 当前任务：Phase 1.4 工具接口（已完成）
- 最后完成日期：2026-12-23
- Git Commit：391c8695a798bea1a1c62ce70756eb883df38a2c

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

## 进行中

- [ ] 无

## 未完成

- [ ] 工作流 API
- [ ] ID 生成逻辑
- [ ] `/readyz` 数据库健康检查
- [ ] 真实 PostgreSQL 上的集成测试执行
- [ ] 将工具注册到 HTTP 服务并接入真实基础设施

## 测试结果

- 单元测试：通过（`go test ./...`；`internal/tools` 9 个测试、`internal/tools/mock` 4 个测试全部通过）
- 集成测试：跳过（`OPSFLOW_TEST_DATABASE_DSN` 未设置；未用 Mock 代替真实数据库）
- 编译结果：通过（`go build ./...`、`go vet ./...`）
- 接口冒烟：Phase 1.1 验证仍有效
- 优雅关闭：代码已实现；Windows Git Bash 下发送 SIGTERM/SIGINT 未能触发 Go 信号处理，未在本机确认

## 技术问题

- 本机无 psql / sqlc / Docker；`127.0.0.1:5432` 有监听但未提供 DSN，因此 Repository 集成测试默认跳过，未用 Mock 冒充真实数据库。
- Windows Git Bash 中向进程发送 SIGTERM/SIGINT 未触发服务的优雅关闭日志，该项未在本机验证。

## 下一步

- 阶段二 Phase 2.1：定义工作流 YAML Schema，实现解析与校验。
