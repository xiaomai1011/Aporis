# pedagogy-harness

纯 Go + MyGo Native UI 的本地可自定义学习 Harness：把资料导入、原文溯源、练习评估、分级提示、记忆复盘与自定义插件规则放在一个本机桌面程序里。

> 当前为 **Phase 0 骨架**（版本 `0.6.0-phase0`）：核心包布局、共享元信息、`agent.md` 规范加载、CLI 自检与 MyGo Native UI 最小冒烟窗口已就绪，业务逻辑将在后续阶段逐步落入 `core/`。

## 核心功能闭环

1. **资料导入**：导入本地文档/题目，保留原文与出处。
2. **知识库与溯源**：按原文建立知识索引，回答与评估必须能回到出处。
3. **学习与评估**：按隐藏要点客观评估作答，防泄完整答案、防客套放水。
4. **分级提示与复盘**：按需给提示，记录错误与学习记忆。
5. **自定义规则**：通过 `agent.md` 与 `plugins/` 扩展策略。

## 运行与编译

```powershell
$env:CGO_ENABLED='0'

# 命令行自检
go run ./cmd/harness-cli --version
go run ./cmd/harness-cli doctor

# 启动桌面冒烟窗口（MyGo Native UI）
go run ./desktop

# 编译产物
go build -o bin/harness-cli.exe ./cmd/harness-cli
go build -o bin/pedagogy-harness.exe ./desktop
```

自检与测试：

```powershell
go vet ./...
go test -v ./...
```

## 目录概览

- `core/`：纯 Go 核心模块（导入、知识库、教学、护栏、依据校验、记忆、LLM、插件、上下文、引擎元信息）。
- `desktop/`：MyGo Native UI 桌面客户端骨架。
- `cmd/harness-cli/`：命令行评测与 `doctor` 自检入口。
- `plugins/`：内置特色策略配置包与社区插件目录。
- `agent.md`：默认 Agent 行为规范。
- `docs/architecture.md`：架构与目录说明。

## 旧版归档

旧版 Python / Web 原型已完整封存在 `archive/python-v0.5` 分支与 `v0.5.4-python` 标签中；`main` 分支不再保留旧实现。本地旧数据库、日志与导出文件均不入库（见 `.gitignore`）。
