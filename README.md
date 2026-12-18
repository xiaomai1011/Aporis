# Aporis — Local Learning Harness

Aporis 是一个本地可自定义的学习 Harness，仓库名为 `pedagogy-harness`：把资料导入、原文溯源、出题与客观评分、分级提示、盲区复盘、知识点速查与自定义插件规则收敛在一个本机桌面程序里。

- **纯 Go + MyGo Native UI**：零 CGO、零浏览器、零外挂服务，编译为单个 `.exe` 开箱即用。
- **数据默认留在本机**：SQLite + FTS5 本地记忆库、本地 Markdown 笔记，模型 API Key 存放在系统凭据服务而非配置文件。
- **可离线演示**：内置离线 Mock 模型，无需联网即可跑通导入、出题、护栏重写、盲区复测与速查检索全链路。

## 五大板块

1. **学习工作台**：Lody 风格三栏布局（资料与考点清单 / 受控问答舞台 / 内嵌 PDF 预览与「Harness 透视」）；支持按资料持久化多个会话、原文选区自由追问与基础联网查证。
2. **盲区中心**：按 Session 归组盲区并同步本地 Markdown 盲区文档，支持按学科筛选、查看已解决归档、选中单个盲点一键单开专项复测。
3. **知识点速查**：自动提炼速查卡片（核心定义 / 常见坑点 / 易混对比 / 参考来源），支持中英文关键词、学科与来源即时检索，并可导出为 Obsidian 兼容 Markdown。
4. **插件与自定义**：官方教学风格规则包、普通人表单 / `.yaml` / `.json` 规则包导入导出、双层护栏实时调控，以及基于 `plugin.yaml` + stdio JSON-RPC 2.0 的外部能力插件（默认未信任门禁）。
5. **设置与 `agent.md`**：OpenAI 兼容 API / 本地 Ollama / 离线 Mock 配置、多模态优先提示、联网搜索提供方与密钥、本地笔记目录设置，以及内置 `agent.md` 行为规范编辑器。

## 支持资料格式

- Markdown（`.md` / `.markdown` / `.mdx`）
- 纯文本（`.txt` / `.rst` / `.org` / `.log`）
- 常见源码（Go、Python、Rust、TypeScript/JavaScript、Java、C/C++、Shell、SQL、YAML、JSON 等）
- 文字型 PDF（纯 Go 解析，保留页码与行号定位）
- Word 文档（`.docx`，纯 Go 解析段落、标题与表格）
- 图片（PNG / JPEG / GIF / WebP）与剪贴板截图（按真实图像魔数识别）

## 核心 Harness 机制

- **1 对 1 原子评分键**：出题阶段锁定 `check_items`，公开维度名 `ask` 与隐藏参考答案 `expected` 分离，所问即所判。
- **双层护栏**：第一层纯 Go 确定性防泄题与防放水护栏（提示重合度、代码块、结论句式、长度、Rubric 必答项一票否决、`not_asked` fail-closed），第二层可选模型语义防剧透复查。
- **8 条确定性题目质量门禁**：出题后即时校验悬空挖空、模板串台、答案过长、维度泄题、条目数等规则，不通过自动重写 1 次。
- **严格掌握状态机**：用过任意级别提示即使答对也强制记入盲区；仅零提示独立全对才标记为掌握；支持针对未命中项单次补答并自动保留首轮已过项。
- **自由追问与联网查证**：支持原文选区自由追问和可选联网查证（Wikipedia / DuckDuckGo / Tavily / Bocha），网络不可用时自动降级回原文模式。
- **自定义规则包**：内置「阶梯提示」「费曼反问」「源码边界拷问」等教学风格，可调节护栏档位、通过阈值、第二层语义复查，并支持自定义 Go 模板渲染盲区笔记。
- **外部能力插件**：`stdio JSON-RPC 2.0` 轻量宿主，官方提供 `powercontext-bridge`（记忆同步）与 `anki-tsv-exporter`（Anki TSV 导出）。

## 运行与编译

```powershell
$env:CGO_ENABLED='0'

# 命令行自检与离线评测
go run ./cmd/harness-cli --version
go run ./cmd/harness-cli doctor
go run ./cmd/harness-cli demo --mock
go run ./cmd/harness-cli eval --mock

# 启动桌面端（MyGo Native UI）
go run ./desktop

# 编译产物
go build -o bin/harness-cli.exe ./cmd/harness-cli
go build -o bin/pedagogy-harness.exe ./desktop

# Windows GUI 编译（隐藏控制台黑框）
go build -ldflags "-H=windowsgui" -o bin/pedagogy-harness.exe ./desktop
```

质量检查：

```powershell
go vet ./...
go test ./...
```

`eval` 默认以离线确定性 Mock 运行（`--mock=true`）；传入 `--mock=false` 可接入真实模型（配合 `--provider openai|ollama`、`--base-url`、`--model`、`--api-key`、`--timeout`）。`--dataset <path>` 可加载外部评测集 JSON；`--out <report.md>` 与 `--json-out <report.json>` 可输出完整报表。

## 文档索引

- [架构与目录说明](docs/architecture.md)
- [插件开发契约（规则包与能力插件）](docs/plugin_protocol.md)
- [护栏规则与量化评测](docs/guardrail_and_eval.md)
- [出题与题目质检规范](docs/item_writing_guide.md)
- [项目设计蓝图与实现演进](docs/design_plan.md)
- [开发实录：核心问题、根因分析与工程解决方案](docs/lessons_and_troubleshooting.md)

## 旧版归档

旧版 Python / Web 原型已完整封存在 `archive/python-v0.5` 分支与 `v0.5.4-python` 标签中；`main` 分支不再保留旧实现。本地旧数据库、日志与导出文件均不入库（见 `.gitignore`）。
