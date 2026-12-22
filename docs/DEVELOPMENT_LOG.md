# Development Log

## 当前进度

- 当前阶段：阶段一 工程初始化
- 当前任务：Phase 1.2 数据模型
- 最后完成日期：2026-12-22
- Git Commit：5cfba19637720a0fb8c45648016d3b4d34336060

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
- [x] 定义 JSON 序列化规则（snake_case、严格状态、duration 字符串、JSONObject、可空字段）
- [x] 定义数据库模型（字段、类型、表结构规划，尚未落库）
- [x] 定义模型关联（Workflow → Steps，WorkflowRun → Workflow，StepRun → WorkflowRun / Step）
- [x] 编写模型测试

## 进行中

- [ ] 无

## 未完成

- [ ] 数据库接入与 Migration
- [ ] Repository 实现
- [ ] 工作流引擎
- [ ] Tool 接口与注册器
- [ ] 优雅停机

## 测试结果

- 单元测试：通过（`go test ./...`；`internal/model` 6 个测试全部通过）
- 集成测试：无新增；Phase 1.1 健康检查验证仍有效
- 编译结果：通过（`go build ./...`、`go vet ./...`）

## 技术问题

- 无

## 下一步

- Phase 1.3：接入 PostgreSQL，编写 Migration，实现 Workflow / WorkflowRun / StepRun Repository
