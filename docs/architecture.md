# 架构与目录说明

桌面端和命令行共用纯 Go 内核。截至 2027-01-02（**v2 雏形归档**），Aporis v2 实验性地重构为双一级空间（**书桌 / 知识库**）、单常驻 WebView Studio（内嵌离线 PDF.js + KaTeX）、SQLite Schema v5（托管原件 + 粗会话与滚动前情备忘 + 原子概念卡 FTS5 + 学习小档案 + Obsidian Markdown 镜像）与 6 能力结构化调度（零新增中文意图正则，已清除 Wine 硬编码与旧版 9 视图代码）。完整构思草稿见 [v2 蓝图](v2_blueprint.md)，过程测试见 [测试记录](tutor_acceptance.md)。

## v2 核心新增与演进模块

| 模块 | 主要文件或接口 | 职责 |
| --- | --- | --- |
| [`desktop/ui_system`](../desktop/ui_system/) | `tokens.json`、`tokens.go`、`icons.go`、`components.go`、`math_render.go` | 银霜浅色 / 曜石暗色极简黑曜设计 Token（原生 UI 与 WebView 共享）、Sunbeam Flat/Raised/Well 同心圆角组件、1.35px 单色矢量图标与缓存式原生 LaTeX 渲染。 |
| [`desktop/studio`](../desktop/studio/) | `server.go`、`bridge.go`、`assets/index.html`、`studio.css`、`studio.js`、`assets/vendor/` | 本地 `127.0.0.1` 随机端口令牌回环服务 + 离线内嵌 PDF.js/KaTeX + `mygo.Bind`/`Event.EmitPage` 双向桥（页码感知、划词、公式取景框选、书脊刻度、悬停光丝、毛玻璃检验帘幕、动态讲义与 3 套受控交互组件）。 |
| [`desktop`](../desktop/) | `main.go`、`v2_controller.go`、`v2_shell.go`、`v2_empty.go`、`v2_desk.go`、`v2_library.go`、`v2_settings.go` | 纯 MyGo 原生双空间壳层、单常驻 `studioWV` 生命周期管理、粗会话与细知识库控制、`Ctrl+\` 沉浸书房、`/` 指令浮层与无声落墨微交互。 |
| [`core/ingest`](../core/ingest/) | `managed.go` | 导入时按内容 SHA-256 原子拷贝托管原件至本地 `sources/`，原文件移动或删除不影响后续预览。 |
| [`core/memory`](../core/memory/) | `schema.go`（v5）、`v2_types.go`、`v2_store.go`、`obsidian_sync.go` | Schema v5 向后兼容迁移（`managed_files`、`study_sessions` 含滚动前情备忘与水位、`session_files`、`session_messages`、`concept_cards`、`concept_links`、`concept_fts`、`learner_profile`）、中文二元切词模糊召回与 Obsidian YAML frontmatter + `[[双链]]` 原子镜像。 |
| [`core/llm`](../core/llm/) | `types.go`、`openai.go`、`mock.go` | 向后兼容扩展 OpenAI 非流式与 SSE 流式 Function Calling 工具调用支持。 |
| [`core/pedagogy`](../core/pedagogy/) | `v2_tools.go`、`v2_agent.go`、`v2_memory.go`、`concept_distiller.go`、`v2_quiz.go` | 6 能力结构化调度（`read_material / search_knowledge / web_verify / update_handout / run_sandbox / start_quiz`，弱模型 JSON 回退、整库脱敏防线）、后台 0 体感滚动前情备忘压缩与缓存友好上下文拼接（含 `agent.md`、学习小档案、讲义进度与 1 跳双链召回）、并发安全后台概念提炼（跳过纯确认闲聊）与复用 `core/guardrail` 的按需「考考我」。 |
| [`core/engine`](../core/engine/) | `v2_facade.go` | v2 统一门面：托管导入、粗会话、结构化对话、静默提炼、按需检验与知识库同步。 |

---

## v1 保留底座与核心机制（持续复用）

## 从一次学习操作找到代码

| 模块 | 主要文件或接口 | 职责 |
| --- | --- | --- |
| [`core/engine`](../core/engine/) | `ImportBytes`、`LoadAgentSpec`、`tutor_facade.go` | 连接服务，载入 UTF-8 教学规范，管理版本信息与最近 50 条透视记录。 |
| [`core/ingest`](../core/ingest/) | `ingest.go`、`pdf.go`、`pdf_unicode.go`、`docx.go`、`image.go` | 解析资料与切块，保留标题路径、页码、行号、字符清洗和导入警告。 |
| [`core/knowledge`](../core/knowledge/) | `extractor.go`、`targets.go` | 提取考点、评分细则与速查卡，建立章节大纲，按需展开学习目标并处理资料修订。 |
| [`core/context`](../core/context/) | `assembler.go` | 按预算装配规则、原文、盲区和历史，记录裁剪与压缩情况。默认总预算为 6,000 tokens。 |
| [`core/pedagogy`](../core/pedagogy/) | `tutor_modes.go`、`study_stream.go`、`study_plan.go`、`study_dispatch.go`、`wine_experiment.go`、`study_experiment.go`、`learning_tools.go`、`activity.go`、`exam.go`、`m3_longterm.go` | 编排自由学习流式讲解与拆笔记、本地工具/实验路由（UCI Wine、4 样本演示、四则/距离/统计、Starlark「运行并解释」）、单题、整卷、推荐与申诉。`tutor.go` 保留遗留传统问答入口。 |
| [`core/experiment`](../core/experiment/) | `vm.go`、`runner.go`、`runner_windows.go` | 受限 Starlark 教学解释器与 OS 隔离子进程（`--aporis-evaluate-starlark`），限制代码长度、步数、输出、3 秒超时及 Windows Job Object（160 MiB、单进程）。 |
| [`core/guardrail`](../core/guardrail/) | `leak.go`、`question.go`、`rubric.go`、`objective.go`、`revision.go` | 执行防泄题、题面质检、有限客观校验和评分。详见[护栏与评测](guardrail_and_eval.md)。 |
| [`core/grounding`](../core/grounding/) | `grounder.go`、`providers.go`、`verifier.go`、`public_query.go` | 调度 Wikipedia、DuckDuckGo、Tavily、Bocha 或搜索插件，读取正文并核对依据；`public_query.go` 执行公开查询脱敏与拒绝判定。 |
| [`core/memory`](../core/memory/) | `schema.go`、`store.go`、`tutor_store.go`、`study.go`、`notebook.go`、`course_digest.go`、`archive_cache.go`、`markdown.go` | 数据迁移、事务、`study_turn` 与可编辑事件溯源笔记、同课词面索引、派生摘要缓存和 Markdown 同步。 |
| [`core/llm`](../core/llm/) | `openai.go`、`mock.go` | 统一文本、多模态、流式回调与 JSON 模式，适配 OpenAI 兼容服务、Ollama 和 Mock。 |
| [`core/plugin`](../core/plugin/) | `rules.go`、`manifest.go`、`registry.go`、`rpc_host.go` | 应用规则包，发现、校验和调用[外部插件](plugin_protocol.md)。 |

[`cmd/harness-cli`](../cmd/harness-cli/) 提供 `--version`、`doctor`、`demo --mock` 以及[两套评测命令](guardrail_and_eval.md)。`doctor` 检查 Go、内存 SQLite 和 `agent.md`，桌面配置兼容性需通过桌面启动测试验证。

## desktop/ 桌面端结构

桌面端由 MyGo Native UI 驱动，单进程主窗口（实验代码执行由自身子进程 `--aporis-evaluate-starlark` 隔离）。左栏主导航为「继续学习」「知识库」「复习」与「我的课程」树，底栏提供「扩展」「明暗主题」「设置」入口（盲区中心与知识点速查视图保留供兼容与组卷入口跳转）。

| 文件 | 职责 |
| --- | --- |
| `main.go` | 应用入口（优先拦截 `experiment.Worker()`）、单实例锁与窗口创建；可折叠左侧栏、课程/资料/目标树（默认过滤 PDF 封面与目录页）、会话切换、导航与掌握摘要。 |
| `config.go` | `config.json` 加载/保存与默认值；`SecretStore` 抽象，生产实现通过 MyGo 系统凭据服务读写模型 Key 与联网搜索 Key，配置文件中不含密钥字段。 |
| `controller.go` | `AppState` 单线程 UI 状态与控制器：后台异步操作排队、Harness 重建、资料导入/删除、考点与盲区操作、会话持久化、规则包管理、插件授权/运行、设置保存与 `agent.md` 编辑。 |
| `chat_request.go` | 普通对话可单独取消。`Ctrl+Enter` 插话切断旧回调，学习会话用 `study_interrupted` 单独保存被打断的学生原话，只有完整问答才写 `study_turn`。 |
| `controller_tutor.go` | 学习目标、模式、单题、追问、求助、复测、申诉、成功实验参数继承与进度恢复。 |
| `study.go`、`study_actions.go`、`study_guide.go`、`study_view.go` | 过滤当前学习记录、PDF 封面/目录识别、输入分发、导入导览、待办条、学习笔记抽屉与继续提问草稿。 |
| `search_intent.go` | 整轮离线硬守门（`turnRequiresOffline`）与搜索权限/公开查询计划（`searchPlan`）。 |
| `course.go`、`course_memory.go`、`learning_context.go` | 同课程多资料归组、跨课件切页与引用、后台同课记忆索引与严格上下文/实验隔离装配。 |
| `study_archive.go` | 长对话本地分段归档、关键词/精确数字检索与可逆原文恢复。 |
| `learning_desk.go`、`review_plan.go` | 「知识库」与「复习」页、记忆更正/停用/恢复/忘记、提醒优先级排序与「明天再看」延期。 |
| `demo_experiment_ui.go` | 本地演示身份标识与引导卡、输入框「+」实验草稿菜单、结构化「已本地运行 / 实验未运行」参数与原因摘要卡。 |
| `controller_exam.go` | 试卷计划、开考、提交、讲评与 Markdown 导出。 |
| `workbench.go` | 学习工作台视图：对话舞台、默认学习输入框与活动内作答区、分级提示、折叠右侧原课件 PDF/提取文本/笔记抽屉。 |
| `weakness.go`、`quickref.go`、`plugins.go`、`settings.go` | 盲区、速查/组卷、规则包与外部插件（含实验草稿入口）、模型与 `agent.md` 设置视图。 |
| `theme.go`、`brand.go` | Aporis 深浅主题、状态颜色映射与多尺寸品牌图标资源。 |
| `pdf_preview.go` | 内嵌 PDF 预览：仅监听 `127.0.0.1` 随机端口的回环 HTTP 服务，使用随机令牌保护并校验路径与扩展名，支持按页码定位。 |
| `mock_provider.go` | 桌面端离线可交互演示模型：覆盖抽取（跳过明显 PDF 封面/目录页）、出题、提示重写、评分、自由追问与语义复查流程。 |
| `*_test.go` | 控制器、上下文隔离、离线守门、归档缓存与无头离屏 UI 回归测试。 |

`launchOp → postUI → DrainPending` 将后台结果交回 UI 线程。教学操作用 `captureTutorContext` 和 `matchesTutorContext` 核对上下文，防止旧结果覆盖切换后的会话。`PendingRetry`、`ActiveCheckItems` 等传统问答字段留在桌面控制器，活动作答由内核管理。

启动时 `NewAppState` 先读配置，再装配凭据、模型和数据库。`RefreshAll` 会选中资料并恢复最近的学习会话。若该资料没有学习会话，`selectSourceInternal` 会建立第一条。

## 数据存储

- **SQLite（`modernc.org/sqlite`，纯 Go 零 CGO）**：默认位于用户配置目录下 `aporis.db`；启用外键级联、`busy_timeout` 与 WAL，单写连接避免 Windows 下 `SQLITE_BUSY`。
- **表结构**：`sources`、`chunks`、`knowledge_points`、`rubric_items`、`sessions`、`weaknesses`、`quickref_cards`、`events`，删除资料会级联清理切片、知识点、盲区与相关速查卡/会话；`quickref_fts` 使用 FTS5（`unicode61`）支持中英文检索。
- **本地 Markdown**：配置目录下 `notes/`（可自定义）保存 `weaknesses/<学科>/<会话ID>.md` 会话盲区清单与 `quickref/<学科>/<卡片ID>.md` 速查卡；盲区清单可由规则包 `weakness_note_template` 自定义渲染，模板异常时回退默认格式；文件名经过非法字符与 Windows 保留设备名清洗，写入采用同目录临时文件原子替换。

## 隔离边界

内嵌 PDF 服务只监听 `127.0.0.1` 的随机端口，校验令牌、路径与文件扩展名。外部进程的权限、路径、超时和输出限制见[插件协议](plugin_protocol.md)，运行样例见[插件目录](../plugins/README.md)。

## 教学活动与存储迁移

### 统一活动与证据模型

单题练习与整卷共用同一套执行模型，不另建第二套试卷、盲区、提示或记忆系统：

```text
Session → Activity → ActivityItem → Attempt → TargetEvidence
```

- `Session` 继续代表一段学习经历；一次会话可包含听讲、追问、多次练习、一张小测与讲评。
- `Activity` 统一表示一次练习、摸底、专项复习或正式模拟卷；`ActivityItem` 表示一个冻结题位；`Attempt` 保存首答、补答与订正；`TargetEvidence` 记录逐目标能力证据。

[迁移入口](../core/memory/schema.go) 按 `schema_migrations` 的版本顺序执行。v1 保留上文的基础表，v2 增加以下五张表。

| v2 表 | 核心职责 |
| --- | --- |
| `learning_targets` | 将知识点拆为可单独验证的动作级目标，保存条件、原文引用、语义版本与状态 |
| `activities` | 保存活动类型、范围、计划、揭晓与求助策略、生命周期、计时、revision 与提交键 |
| `activity_items` | 保存题位顺序、原题/变题/新题来源、冻结题面与评分快照、变题意图、草稿与复测绑定 |
| `attempts` | 保存首答、补答、订正的完整回答历史、操作键、评分状态与当前有效评分事件 |
| `target_evidence` | 将有效评分与具体目标、任务类型、帮助情况、独立程度和观察时间关联 |

v3 增加 `error_hypotheses`、`help_events`、`grade_appeals` 与 `grounding_records`，分别存储错因假设、求助、申诉和核实记录。旧记录中缺失的证据保留为未知。

### 六条核心不变量

1. **题目快照冻结：** 题目发布后，题面、公开要求、评分项、分值与来源快照不可被普通更新修改；草稿使用独立版本与更新入口。
2. **提交幂等与可恢复评分：** 同一操作键与相同内容返回原结果，同键不同内容拒绝；每轮次只有一个有效提交。整卷交卷先冻结答案，模型超时后可恢复评分，不重复创建作答。
3. **业务写入同事务：** 评分版本、目标证据、盲区更新、活动状态在同一 SQLite 事务完成；模型调用在事务外，Markdown 在提交成功后同步并可重试。
4. **逐项条件关闭盲区：** 只关闭同时匹配盲区 ID、目标与语义版本、有效复测绑定、题目覆盖和独立通过证据的具体项，不再按知识点批量关闭。
5. **语义版本与状态 revision 分离：** 只有目标、条件或适用评分依据实质变化才改变语义版本；普通作答或资料元信息更新不能让有效复测绑定无故过期。
6. **人工标记与客观成绩分离：** 人工掌握/归档不改写历史分数，不伪造独立证据，也不直接关闭客观盲区。

### 教学模式、活动生命周期与求助状态分离

显式区分四种教学模式：`explain / practice / assessment / review`。模式决定默认教学行为，但不替代以下独立状态：

- **活动生命周期：** `planning / active / submitted / graded / closed`。
- **揭晓策略：** 活动级 `immediate / after_submit`，以及逐题 `hidden / hinted / revealed`。
- **求助策略与暴露：** 活动规则单独定义；实际帮助按 `requested → authorized → displayed` 记录，只有相关内容实际展示才影响该题独立性。
- **追问**　活动内用 `FollowUpAsk` 处理求助范围和揭晓约束。独立的传统对话入口为 `FreeAsk`。

这样学生在摸底中切换到讲解不会绕过整卷防泄题，普通练习中明确要求完整讲解也不会被单步反问策略卡住。

### 长教材按章展开

- 导入时，`BuildSourceOutline` 根据解析结果建立章节大纲、原题候选索引和粗粒度目标，保留页码与切片定位，区分待展开和解析不可靠的内容。
- 学习或组卷时，`ExpandChapterTargets` 对选中的章节提取可单独检验的目标，补齐条件、易混点、短例、原题与评分依据，并缓存展开结果。用户选择具体内容时，应能进入相应章节学习。

覆盖统计必须区分已选目标、本次计划、实际作答、可判定与未测；未展开不等于未掌握，解析失败不能计入学生漏答。

## 学习记录与实验边界

[学习事件](../core/memory/study.go)用 `AppendStudyTurn` 把学生原话、引用、老师回复、可选笔记和实验输出（`Experiment`）存为同一条 `study_turn`。落库时验证会话所属资料与目标语义版本。[流式拆笔记](../core/pedagogy/study_stream.go)与[笔记提取](../core/pedagogy/study.go)在单次模型调用内分离正文与可选笔记，分别校验学生尝试、老师讲解和留到下次的原文片段。提醒开关另存 `study_review`，笔记更正/停用/恢复/忘记通过[事件溯源](../core/memory/notebook.go)独立落库，不改写原始发言。这些记录没有正式得分含义。

[桌面学习逻辑](../desktop/study.go)与[上下文装配](../desktop/learning_context.go)按当前目标及语义版本装配最近对话（滚动窗口 `maxContextHistoryTurns = 12`），跳过无关追问与已停用/忘记记录；超出滚动窗口的较早消息由[本地归档](../desktop/study_archive.go)分段摘录并缓存到 SQLite 派生表 `study_archive_cache`，支持按需关键词/精确数字检索与可逆原文恢复（当前仍由固定消息窗口触发，尚未升级为按模型实际剩余 token 水位动态触发的语义摘要）。整轮离线指令由 `desktop/search_intent.go` 在一切远程调用前硬阻断并保留草稿；本地实验的成功结果（`已本地...`）与未运行说明（`未运行...`）均写入 `StudyTurn.Experiment` 供 UI 卡片展示，但参数续跑继承（`previousStudyExperiment`）与历史实验参考严格只读取当前会话当前目标的成功记录，与拒跑记录隔离。

## 首批实现与改造前对照

导入时在原抽取请求中附带可选的简短导览。`desktop/study_guide.go` 依据已提取标题和原文定位起点，缺少导览时复用本地内容。`desktop/study_actions.go` 处理发送、练习和恢复。`desktop/search_intent.go` 负责全局搜索许可和本轮是否需要检索。PDF 预览在打开课件时创建。下表保留改造前的入口与旧行为，当前结果见[首批实测记录](tutor_acceptance.md#首批实测记录)。

以下是可行的接入点，允许采用经验证的等价实现。若代码已变，先跟踪实际调用。

| 验收 | 从哪里改起 | 要保护的行为 |
| --- | --- | --- |
| S1、S8 | [导入完成](../desktop/controller.go)的 `finishImportInWorker` 目前创建会话、选首个考点并发统计消息。沿用[大纲](../core/knowledge/targets.go)、可读切片和来源定位，构造简短导览。 | 按资料版本和会话去重，导览与学生发言分开。优先用已有提取结果。异步补全时复核会话、资料版本和当前意图，防止迟到的导览覆盖第一问。 |
| S2、S6、S7 | [工作台](../desktop/workbench.go)的 `wbStageHeader`、`wbChatEmpty`、`wbComposer`，以及[学习栏](../desktop/study_view.go)的 `wbStudyBar`。课件按需展开，无活动时默认对话。 | 发送按钮与键盘走同一判断。无活动时优先走学习追问，没有可用目标也能直接问。明确出题意图复用单题或试卷流程，意图含混时保留对话。活动期间核对草稿、揭晓策略及求助归属。 |
| S3–S5 | [目标与追问](../desktop/controller_tutor.go)的 `SelectTarget`、`newFollowUpRequest`、`FollowUpTutorAsync` 和现有学习事件。 | 将浏览位置与未完成问题分开。返回时按原会话、来源、目标版本和事件 ID 找回问题。允许同一课程按需取回相关记录，保持独立会话隔离。避免把整段历史或评分键直接拼入提示。 |
| S2、S8 | [导入检索](../core/knowledge/extractor.go)、[教学检索](../core/pedagogy/tutor_modes.go)和[传统追问](../core/pedagogy/tutor.go)各有调用路径。 | 将全局联网许可与本次是否需要检索分开。普通导入和课件足够的问题都应能零外部搜索。后期再接完整 Agent 调度。 |

下列旧测试需要随交互更新，保留对照用例。

- [TestHeadlessImportShowsTeachingEntriesDirectly](../desktop/headless_smoke_test.go) 要求“先学后练”和“直接摸底”常驻。改验导览可用、建议能跳过、第一问与「出题」都能触达。
- [TestHeadlessFreeAskLiberated](../desktop/headless_smoke_test.go) 手动切模式且断言有逐轮联网开关。改验默认输入、无选区提问、回答正常和外部搜索调用记录。
- [TestStudyResumeScopeAndReview](../desktop/study_test.go) 要求另一目标不直接继承当前历史。把按需返回旧问题和无关内容不串入分成两个断言，保留版本、跨会话、重启与正式练习隔离。

后续阶段的存储、压缩、工具调用要求统一见[产品方案](product.md)第 5–9 节。正式练习的评分、求助与核实要求见[护栏与评测](guardrail_and_eval.md)。
