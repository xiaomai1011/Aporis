# 架构与目录说明

Aporis（仓库名 `pedagogy-harness`）采用「纯 Go 核心 + MyGo Native UI 桌面壳 + 规则包/能力插件」的分层结构。所有学习资料、记忆记录与笔记默认留在本机，不依赖外部服务即可运行。

## 目录结构

```text
.
├── agent.md                      # 默认 Agent 行为规范（原文依据、核实、防泄题、客观评估）
├── core/                         # 纯 Go 核心业务包（零 CGO）
│   ├── engine/                   # 元信息、agent.md 加载与 Harness 顶层门面
│   ├── context/                  # 会话上下文装配与 token 预算
│   ├── ingest/                   # 资料导入、格式解析与切块
│   ├── knowledge/                # 考点/Rubric/速查卡抽取与落库
│   ├── pedagogy/                 # 出题、提示、评分、掌握状态机与自由追问
│   ├── guardrail/                # 双层防泄题护栏、Rubric 裁决与题目质量门禁
│   ├── grounding/                # 联网查证提供方与降级封装
│   ├── memory/                   # SQLite/FTS5 记忆库与本地 Markdown 同步
│   ├── llm/                      # 模型提供方接口、OpenAI 兼容客户端与 Mock
│   └── plugin/                   # 规则包与外部能力插件（stdio JSON-RPC 2.0）
├── desktop/                      # MyGo Native UI 桌面客户端
├── cmd/harness-cli/              # 命令行自检、离线演示与量化评测入口
├── plugins/                      # 官方内置能力插件（独立 Go 模块）
├── docs/                         # 设计与协议文档
└── bin/                          # 本地编译产物（不入库）
```

## core/ 十个子模块

| 子模块 | 关键文件 | 职责 |
| --- | --- | --- |
| `core/engine` | `meta.go`、`harness.go` | 导出 `BrandName` / `AppName` / `AppVersion`；`LoadAgentSpec` 读取校验 UTF-8 `agent.md` 并支持原子保存；`Harness` 统一装配导入、抽取、教学编排、速查检索与请求级透视（保留最近 50 条）。 |
| `core/context` | `types.go`、`assembler.go` | 按预算装配系统规范、风格指令、原文切片、相关盲区、历史轮次与当前输入；默认总预算 6000 tokens，按分区统计纳入/丢弃/截断并压缩历史摘要。 |
| `core/ingest` | `ingest.go`、`text.go`、`pdf.go`、`docx.go`、`image.go` | 按扩展名分派 Markdown、纯文本、源码、文字型 PDF、`.docx`；按图像魔数识别 PNG/JPEG/GIF/WebP 与剪贴板截图；保留标题面包屑、行号与页码，并输出导入警告。 |
| `core/knowledge` | `extractor.go`、`types.go` | 调用模型从资料切片抽取学科、考点、隐藏 Rubric（默认每考点 2–4 条）与速查卡；校验定位与条目数量，缺漏时回退生成保底 Rubric；支持为速查卡按需联网查证并追加网页引用，支持写入记忆库。 |
| `core/pedagogy` | `state.go`、`tutor.go`、`types.go` | 实现 `AskQuestion`（1 对 1 原子评分键与题目护栏重写）、`RequestHint`（L1–L3 分级提示 + 护栏重写/兜底）、`SubmitAnswer`（Rubric 客观评分、单次补答与已过项合并）、`GiveUp`、`FreeAsk`、盲区复测与人工改判。 |
| `core/guardrail` | `leak.go`、`rubric.go`、`question.go`、`types.go` | 第一层确定性防泄题（代码块、结论句式、重合度、长度）；第二层可选模型语义复查；`EvaluateRubric` 防放水裁决（必答项否决、`not_asked` fail-closed）；`ValidateQuestion` 8 条题目质量规则。 |
| `core/grounding` | `grounder.go`、`providers.go`、`types.go` | 查询清洗与截断；内置 Wikipedia、DuckDuckGo、Tavily、Bocha 检索实现及自动降级链；将网络错误与超时转为警告，生成可追溯引用与参考上下文。 |
| `core/memory` | `schema.go`、`store.go`、`markdown.go`、`types.go` | 基于 `modernc.org/sqlite` 的本地记忆库：sources/chunks/knowledge_points/rubric_items/sessions/weaknesses/quickref_cards/quickref_fts/events；同步按学科分类的盲区 Markdown（支持规则包自定义 `text/template` 模板）与 Obsidian 兼容速查卡 Markdown。 |
| `core/llm` | `types.go`、`openai.go`、`mock.go` | 统一文本/多模态消息契约、流式回调与 JSON 模式；OpenAI 兼容客户端支持 OpenAI 与本地 Ollama、模型列表拉取、SSE 与错误诊断；提供可注入 Mock Provider。 |
| `core/plugin` | `rules.go`、`manifest.go`、`registry.go`、`rpc_host.go`、`proc_*.go` | 教学风格规则包解析/序列化/护栏配置转换；外部能力插件清单发现与校验、信任启用门禁、受控 stdio JSON-RPC 2.0 调用宿主（ping / sync_memory / export / search）。 |

## desktop/ 桌面端结构

桌面端由 MyGo Native UI 驱动，单进程运行，五大板块为：学习工作台、盲区中心、知识点速查、插件与自定义、设置与 `agent.md`。

| 文件 | 职责 |
| --- | --- |
| `main.go` | 应用入口、单实例锁与窗口创建；可折叠左侧栏、资料与考点树、会话切换、板块导航与内容分发。 |
| `config.go` | `config.json` 加载/保存与默认值；`SecretStore` 抽象，生产实现通过 MyGo 系统凭据服务读写模型 Key 与联网搜索 Key，配置文件中不含密钥字段。 |
| `controller.go` | `AppState` 单线程 UI 状态与控制器：后台异步操作排队、Harness 重建、资料导入/删除、考点与盲区操作、会话持久化、规则包管理、插件授权/运行、设置保存与 `agent.md` 编辑。 |
| `workbench.go` | 学习工作台视图：对话舞台、资料与考点清单联动、作答/自由追问输入坞、分级提示、折叠右侧原课件 PDF/提取文本/Harness 透视面板。 |
| `weakness.go` | 盲区中心视图：按 Session 归组、学科筛选、活跃/已解决切换、一键单开专项复测。 |
| `quickref.go` | 知识点速查视图：关键词/学科检索、卡片精读与参考来源展示、Markdown 导出。 |
| `plugins.go` | 插件与自定义视图：官方与自定义规则包卡片、双层护栏档位与语义复查开关、自定义规则包表单、外部能力插件授权卡片与官方参考目录。 |
| `settings.go` | 设置与 `agent.md` 视图：模型提供方与 BaseURL/模型选择、联网查证配置、本地笔记目录与数据库路径、行为规范编辑器。 |
| `theme.go` | Aporis 深浅主题与状态颜色映射。 |
| `pdf_preview.go` | 内嵌 PDF 预览：仅监听 `127.0.0.1` 随机端口的回环 HTTP 服务，使用随机令牌保护并校验路径与扩展名，支持按页码定位。 |
| `mock_provider.go` | 桌面端离线可交互 Mock 模型：覆盖抽取、出题、提示重写、评分、自由追问与语义复查流程。 |
| `*_test.go` | 控制器单测与 headless UI 冒烟测试。 |

## plugins/ 官方插件

每个插件为独立子目录与独立 Go 模块，包含 `plugin.yaml` 与 `main.go`：

- `plugins/powercontext-bridge/`：`kind: memory_sync`，权限 `local_http`，实现 `aporis.ping` 与 `aporis.sync_memory`，将活跃盲区与速查卡同步到本机 PowerContext 服务，不可达时降级写入本地 JSON 快照。
- `plugins/anki-tsv-exporter/`：`kind: exporter`，权限 `write_notes`，实现 `aporis.ping` 与 `aporis.export`，输出供 Anki 导入的制表符分隔 TSV。

插件目录同时兼容用户本地插件发现：桌面端扫描配置目录下的 `plugins/`、可执行文件同级/上级 `plugins/` 与当前工作目录 `plugins/`。协议细节见 [plugin_protocol.md](plugin_protocol.md)。

## cmd/harness-cli/

命令行入口复用 `core/engine` 与各核心包，提供：

- `--version` / `version`：输出版本号。
- `doctor`：检查 Go 工具链、`modernc.org/sqlite` 内存库建表读写与 `agent.md` 加载，失败返回非零退出码。
- `demo [--mock] [--layer2] [--notes-dir <dir>]`：离线端到端演练（导入 → 出题 → 护栏重写 → 盲区 → 专项复测 → 速查检索），可选演练第二层语义护栏。
- `eval [--mock] [--dataset <path>] [--out <report.md>] [--json-out <report.json>]`：对裸模型基线、第一层护栏与双层护栏三种模式输出指标对比（含提示防泄题、评分防放水、题目质量门禁与考点覆盖率）与逐项用例报告；`--mock=false` 可接入真实 OpenAI 兼容或 Ollama 模型。详见 [guardrail_and_eval.md](guardrail_and_eval.md)。

## 数据存储

- **SQLite（`modernc.org/sqlite`，纯 Go 零 CGO）**：默认位于用户配置目录下 `aporis.db`；启用外键级联、`busy_timeout` 与 WAL，单写连接避免 Windows 下 `SQLITE_BUSY`。
- **表结构**：`sources`、`chunks`、`knowledge_points`、`rubric_items`、`sessions`、`weaknesses`、`quickref_cards`、`events`，删除资料会级联清理切片、知识点、盲区与相关速查卡/会话；`quickref_fts` 使用 FTS5（`unicode61`）支持中英文检索。
- **本地 Markdown**：配置目录下 `notes/`（可自定义）保存 `weaknesses/<学科>/<会话ID>.md` 会话盲区清单与 `quickref/<学科>/<卡片ID>.md` 速查卡；盲区清单可由规则包 `weakness_note_template` 自定义渲染，模板异常时回退默认格式；文件名经过非法字符与 Windows 保留设备名清洗，写入采用同目录临时文件原子替换。

## 安全边界

- **系统凭据存 Key**：模型 API Key 与联网搜索 API Key 通过 MyGo 系统凭据服务保存，不写入 `config.json`，仓库 `.env` 与密钥文件由 `.gitignore` 排除。
- **插件默认未信任门禁**：任何外部能力插件发现后初始状态均为 `Trusted=false`、`Enabled=false`，须用户在界面显式信任并启用后才允许拉起子进程；清单校验禁止 `..` 路径穿越，相对命令路径必须落在插件自身目录内。
- **子进程资源边界**：每次 RPC 调用独立子进程，超时归一化到 1–30 秒（默认 10 秒），stdout 上限 2MB、stderr 上限 4KB，仅读取首行 JSON-RPC 响应。
- **Windows 隐藏子进程黑框**：`core/plugin/proc_windows.go` 为插件子进程设置 `HideWindow: true`，GUI 宿主调用外部插件时不闪烁控制台窗口。
- **本机预览隔离**：PDF 内嵌预览仅绑定 `127.0.0.1` 回环地址并附带随机访问令牌，拒绝目录穿越与非法文件。
