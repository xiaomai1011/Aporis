# 故障排查与开发实录

当前需求见[产品方案](product.md)，首批工作见[开发交接](../AGENTS.md)。本文件记录已知问题与项目沿革。

## 现阶段优先检查

- 启动失败时先检查配置文件编码和 JSON 结构。
- 导入失败时查看解析警告，并对照原 PDF 页面。
- 模型超时或返回不完整时保留草稿和学习位置，重试前不要重复写入事件。
- 关闭程序后检查数据库完整性和 WAL 状态。
- 长对话缺少前文时查看目标版本、历史条数、归档缓存（`study_archive_cache`）与装配报告；当前归档按固定 12 条消息窗口分段，支持原文回查，尚未按模型剩余 token 水位动态触发语义压缩。

## 已修 · RC5 对话流鼠标滚轮上下滚动被逐帧贴底逻辑打断

2026-12-25，真人试用 `bin/Aporis-RC4.exe` 时反馈工作台对话上下文鼠标上下滚轮失效，已在 `bin/Aporis-RC5.exe` 修复：

- **根因**：`desktop/workbench.go` 的 `wbChatStream` 此前每帧在调用 `ui.Scroll(...).TrackScroll(&wbChatScroll)` 前执行 `if wbChatScroll.Y >= wbChatScroll.MaxY { wbChatScroll.Y = math.MaxFloat32 }`。Windows 实体鼠标滚轮发送 `WM_MOUSEWHEEL`（`delta = ±120`，`Precise = false`）时，MyGo v0.11.1 默认启动 150ms 平滑滑动动画 `wheelGlide`（`ui/wheel.go`），在动画第 0 帧位移仍为 `0`、`wbChatScroll.Y` 仍等于 `MaxY`。随后视图帧再次把 `wbChatScroll.Y` 覆写成 `math.MaxFloat32`，导致 `TrackScroll` 内部的 `adoptScroll()` 误判为「应用主动接管滚动」并立即清空 `st.wheel = nil`，把每一格向上滚轮都在位移前打断并拉回底部；同时对话流 `ui.Scroll` 缺少稳定键，上方条件任务条出现/消失可能影响滚动容器身份。
- **方案**：在 `desktop/workbench.go` 引入轻量内容签名 `wbChatScrollSig` 与 `wbSyncChatScroll` / `wbScrollChatToBottom`，**仅在**显式跳底（发送消息、提交作答、切会话/切目标）、或用户本来就贴在底部且内容/布局高度真实增长时才设置 `wbChatScroll.Y = math.MaxFloat32`；空闲帧与滚轮过程中绝不覆写 `wbChatScroll.Y`，并给对话流滚动容器绑定稳定键 `c.Key("workbench-chat-stream")`；同时从知识库/复习点回原对话（`s.desk.jumpID`）时把滚动控制权完整交回 `ScrollIntoView`。
- **验证与回归防线**：新增 `desktop/chat_scroll_test.go`（4 组无头 `tt.Wheel` + `tt.Advance` 回归用例），覆盖贴底首格上滚、连续多格上下滚、滚回底部后再上滚、空白侧边/Markdown 表格代码块上方滚轮、`Busy` 脉动帧滚动、上翻看历史时流式输出不强拉回底、贴底时自动跟随新消息、上翻后发新消息跳底、开关上方条/展开右栏与知识库跳回原对话，以及左栏资料树滚轮。

```powershell
$env:CGO_ENABLED='0'
go test -count=1 -v ./desktop -run '^TestWorkbench.*(Chat|Wheel)'
```

## 已修 · RC4 真模扫雷暴露的出题门禁误杀与联网查证二次覆写

2026-12-25，全链路 5 套件真实模型端到端扫雷定位并修复 3 项仅在真实大模型下暴露的问题：

1. **单题主题词字面硬匹配误杀自然题面**：`core/pedagogy/learner_request.go` 原将“关于一般过去时的单选题”中的当前目标主题名强制作为题干必含词，导致真实模型出自然英语语法选择题（不在题干剧透时态标签）时被门禁反复打回重写。现拆出 `learnerRequestIssuesForTarget`，仅对显式情境词与 ASCII 术语做字面强制校验，不再强制把已选中目标的中文标题硬塞进题干。
2. **排除词机械子串查杀误杀显式排除说明**：`learnerRequestIssues` 原直接 `strings.Contains(question, forbidden)`，当模型在题干写“不考虑标准化”以明确遵守要求时被误判违规。现通过 `learnerQuestionUsesForbiddenTerm` 放行显式否定排除语境，同时仍严格拦截正向考查，并在 `activity.go` 提示词中明确告知排除项约束。
3. **联网查证在 `Study` 路径被 `PlanStudy` 二次覆写关闭**：`core/pedagogy/tutor_modes.go` 在 `PlanStudy` 后无条件覆写 `req.EnableWebSearch`，且 `core/grounding/public_query.go` 未清洗“页面里的表格”等无害网页载体尾词。现仅在学生明确拒绝联网时强制关闭，保留调用方已授权的脱敏 `SearchQuery`，并支持网页表格载体尾词清洗（`B7-S` 真实模型正文核实复测通过）。

```powershell
$env:CGO_ENABLED='0'
go test -count=1 ./core/grounding ./core/pedagogy -run '^Test(LearnerRequest|SingleChoice|PublicQuery)'
```

## 已修 · RC3 离线守门语序漏水、泛词串入 Wine 与拒跑卡片断点

2026-12-25，RC2 独立对抗验收暴露 5 类确定性边界与接线缺陷，已在 RC3 收口修复：

1. **整轮离线守门绕过**：`desktop/search_intent.go` 原按句末标点拆句，导致逗号分隔且“为什么/什么是”在前的句子（如“为什么 KNN 要标准化，这轮保持离线。”）以及“不要把这段话发给远程模型”漏过拦截。现改为按含逗号的短分句判定，仅同短分句内且无引号外明确指令的元讨论才放行，并覆盖“发给/传给远程模型”禁令，同时保留“离线学习是什么？”和“不要搜索，解释一下 KNN”的正常放行。
2. **泛词劫持无关课程与本地计算**：`wine_experiment.go` 原将“上次的/同上”等泛词视作 Wine 续跑，且 `tutor_modes.go` 覆盖了已选中的 `calculate`。现移除泛时间词盲触，仅当 `plan.Tool == "lesson"`、当前会话当前目标存在可复用成功 Wine 记录且用户明确要求继续/修改实验参数时才继承续跑。
3. **Wine 语序、`k` 词边界与参数校验**：取消 `runIdx < teachIdx` 的语序限制，改按分句判断执行意图；对非参数 `k`（`KNN`/`k-means`/`k折`/`sklearn`）做词法屏蔽，禁止 `wineKMultiRe` 跨逗号吞非 `k` 单位（如“3句话”“一两句话”“70-30 划分”）；补齐“留 20% 样本作测试集 / 使用 80% 样本训练”等后置划分拦截，以及“把随机种子改成 19 再跑一次”的动词解析。
4. **条件延迟出题、作业纯计算与「实验未运行」卡片接线**：`study_plan.go` 拦截“等我说准备好了/假设我对你说”等条件假设前提并放开作业场景下的全部本地纯计算工具（算式/距离/统计）；`tutor_modes.go` 拒跑分支现将 `toolEvidence` 写入 `result.Experiment` 供 `wbExperimentCard` 在真实提交与重开链路渲染「实验未运行 + 未运行原因」，同时 `previousStudyExperiment` 与 `learning_context.go` 严格只读取 `已本地` 成功记录以防失败记录污染继承。
5. **PDF 封面/目录去噪与 Starlark 报错中文化**：左栏默认「学习目标」和左下角 `掌握 X/Y` 计数过滤 PDF 封面页与目录页（归入「全部页与原题」展开查看）；`core/experiment/vm.go` 将禁用 `while` 与递归的 resolve/eval 报错中文化，不再暴露 `lesson.star:` 与英文方言提示。

```powershell
$env:CGO_ENABLED='0'
go test -count=1 ./core/experiment ./core/grounding ./core/pedagogy ./desktop -run '^Test(WhileAndRecursionRestricted|PublicQuery|Wine|ExtraPlan|TurnRequiresOffline|OfflineTurn|RC2UI|RC3|ContextIsolation)'
```

## 已修 · 回答结束后输入丢失或关窗漏记

2026-12-25，在学生打断讲解并要求保留待办时，状态提示消失和待办条出现可能同时发生。MyGo 默认按父控件和位置识别子控件。页面和输入区现在都使用稳定键，避免在下一次文字输入到达时替换编辑器。

后台已生成完整回答但窗口没有重绘时，保存逻辑可能仍排在 UI 队列中。通过原生程序的定向按键、隔离数据库和临时诊断输出确认 Enter 已提交。在不强制重绘的情况下关闭，原实现会少一条学习记录。关窗现在等后台退出后只处理仍属于当前会话的普通学习完成回调。打断、过期和考试求助仍走原来的保护逻辑。

```powershell
$env:CGO_ENABLED='0'
go test -count=1 ./desktop -run '^Test(ComposerTypingAsReminderAppears|StudyCloseBeforeNextFrame|ComposerStudyPartialThenInterrupt)$'
```

## 已修 · 桌面测试在导入短材料时访问外网

2026-12-24 · 测试在初始化前写入离线配置。普通导入不自动外搜，内核保留显式 always 对照。桌面端根据全局许可和当前问题决定是否查证。`TestStudyMaterialControlsAndSearchCalls` 已通过，离线 0 次、普通讲义 0 次、明确允许检索时本地替身 1 次。以下为旧故障复现记录。

12 月 23 日的一次 `go test ./desktop -timeout 60s` 用尽整包时间。超时时 `TestTutorAppealAndPersonalMarksStaySeparated` 刚运行约 1 秒，栈在 `WaitIdle → importAndExpandTutorTargets`，后台正通过 DuckDuckGo 查速查卡。该证据只能证明当时存在真实网络等待，不能据此判断申诉功能失败或单个请求耗时 60 秒。

[无头测试](../desktop/headless_smoke_test.go)用空配置创建 `NewAppState`。[默认设置](../desktop/config.go)启用自动搜索。随后只改 `state.EnableWebSearch` 无法撤销已装配进 Harness 的搜索器。[导入](../core/engine/harness.go)会传递该搜索器，[速查卡提取](../core/knowledge/extractor.go)在自动模式下会对图片或正文合计不足 600 字符的资料触发查证，最多处理三张卡。

建议按 [TestStudyResumeScopeAndReview](../desktop/study_test.go) 的做法，在创建测试状态前给临时目录写入 `WebSearchEnabled=false`、`WebSearchProvider="off"`。需验证搜索的用例使用可计数的本地替身。分别断言离线路径零外呼、明确允许且需要检索时调用替身。检查重开后设置仍一致。`GOPROXY=off` 只影响 Go 模块下载。

隔离完成后先定向复测，再做发布候选回归。若重命名旧用例，同步更新命令并核对有用例实际执行。

```powershell
go test -count=1 -v -timeout 90s ./desktop -run '^(TestTutorAppealAndPersonalMarksStaySeparated|TestStudyResumeScopeAndReview|TestHeadlessImportShowsTeachingEntriesDirectly|TestHeadlessFreeAskLiberated)$'
```

## Windows 启动时提示配置解析失败

如果弹窗指向 `%APPDATA%\Aporis\config.json`，并显示 `invalid character '\ufeff' looking for beginning of value`，请先检查文件开头。UTF-8 的字节顺序标记（BOM）为 `EF BB BF`。旧版把它直接传给 JSON 解码器，在打开学习库前就会失败。

优先使用已修复的 `Aporis.exe`，无需改动配置或删除 `aporis.db`。必须使用旧版时，先备份配置，再用编辑器另存为 UTF-8 无 BOM。若错误指向其他字符，请检查 JSON 语法和字段类型。

[`LoadAppConfig`](../desktop/config.go) 只在内存中跳过文件头的一个 BOM，保留字符串内的同一字符。下面的测试覆盖正常启动和无效配置。

```powershell
go test ./desktop -run 'TestStartupWithUTF8BOMConfig|TestLoadAppConfigRejectsMalformedBOMConfig'
```

## 项目沿革

| 阶段 | 交付与取舍 |
| --- | --- |
| Phase 0 · 换用 Go | 从原 Python / Web 原型迁移到 Windows 中文输入、单文件分发和本地运行。 |
| Phase 1 · 内核 | 先串起资料导入、出题、提示、评分、复测和速查，再接入图形界面。 |
| Phase 2 · 桌面 | 用 MyGo Native UI 建立资料导航、对话舞台和右侧课件对照，加入多会话和无头界面测试。 |
| Phase 3 · 资料依据 | 引入 Agent 规则和可配置的资料/网页依据，保留原文定位与核实记录。 |
| Phase 4 · 本地扩展 | 支持规则包和独立进程插件，优先保证本机信任和协议兼容。 |
| Phase 5 · 评测 | 引入 eval，比较裸模型、确定性护栏和双层护栏，补齐回归测试与许可证。 |
| Phase 6 · 私人老师转向 | 真实材料测试显示，默认模式过于像刷题系统。设计收敛为默认自由对话、独立出题、Agent 自主工具调用和课程级学习记忆。 |
| Phase 7 · 长对话连续性 | 参考 Codex Memories 和 Billion Context，规划后台记忆提取、跨知识点衔接以及增量可逆上下文压缩。 |

## 历史问题

以下各项保留 Phase 0–5 的故障现象、原因与当时的处理方式。当前活动评分规则见[护栏与评测](guardrail_and_eval.md)。

## 一、教学交互、出题与客观评分问题

### 1. Markdown 吞掉填空下划线 `____` 渲染成粗体（`9ffc529`）

- **现象**：填空题题干中的连续 ASCII 下划线在流式 Markdown 中被语法解析为斜体/加粗，题干结构错乱。
- **根因**：出题提示词允许模型用 `____` 表示空白，而 CommonMark 将连续 `_` 视为强调分隔符；代码块之外没有保护。
- **解决方案**：三层协同——提示词禁用 ASCII 下划线，统一改用全角槽位「（ ？ ）」；Go 侧 `sanitizeMarkdownBlanks` 在非代码区清洗连续下划线；UI 侧 `wbSafeMarkdown` / `wbSafeMarkdownLine` 在渲染前保护空白槽位，同时豁免围栏代码块、行内反引号与 `snake_case` 标识符。
- **验证与回归防线**：`sanitizeMarkdownBlanks` 单测覆盖代码区保留与普通文本替换；题目质量门禁新增 `raw_underscores` 规则，模型再次输出连续 3+ 个下划线会被打回重写。

### 2. `agent.md` 角色串台（`9801fe4`）

- **现象**：题目里出现「请标注原文出处」「标注页码」「待核实」等字样，要求学习者每条都标注来源或标注待核实。
- **根因**：`agent.md` 把「AI 自身核实与溯源要求」和「对学习者的考核要求」混写在同一段，模型把约束错误转嫁给用户。
- **解决方案**：重写 `agent.md`，严格隔离「AI 自身行为规范」（先核实、标来源、不确定须坦白）与「对学习者的考核要求」（只考察知识本身，不要求标注页码或待核实）。
- **验证与回归防线**：题目质量门禁 `meta_leak` 检测「标注原文出处」「标注页码」「页码/段落」「待核实」「作答要求」「【简答题】」「【考察题】」等模板串台词，命中即自动重写。

### 3. 静态 Rubric 与动态出题错位、未通过时剧透答案及冗余内部裁决术语（`9ffc529` / `83d345d` / `7165525`）

- **现象**：题面与静态 Rubric 条目对不上；作答未通过时界面直接展示隐藏答案；流式出题阶段原始 JSON 闪烁；结果面板出现「要点命中」「裁决（independent_mastery）」等内部术语。
- **根因**：考点抽取阶段预生成的静态 Rubric 与运行时动态生成的题目彼此独立；评分结果把隐藏参考文本直接回显给用户；流式回调未过滤 JSON 包装。
- **解决方案**：出题即锁定 1 对 1 原子评分键 `check_items{seq, ask, expected, must_hit}`；流式输出使用 `questionStreamFilter` 只提取题干干净文本；界面仅展示公开维度 `ask` 与 `✅ / ◐ / ❌` 状态，不泄露 `expected`；未通过时只提示未命中维度；单次补答确定性保留首轮已过项；清理用户面内部裁决术语。
- **验证与回归防线**：`pedagogy` 单测覆盖 1 对 1 绑定、流式过滤、补答合并与未通过不泄答案；`ask_spoiler` 门禁阻止 `expected` 出现在公开维度名中。

### 4. 悬空大段挖空烂题（`257d3b5`）

- **现象**：模型生成「1956 年，（ ？ ）。」这类缺少有效上下文的悬空挖空，或把长句解释硬塞进一个空白槽，学习者无法推断答案。
- **根因**：仅靠提示词软约束，模型在长文档与多考点场景下仍会偷懒；缺少出题后的确定性质量校验。
- **解决方案**：引入基于教育测量学实践（ETS/Haladyna 出题原则、SuperMemo 20 Rules、Anki Cloze 语法）的 8 条纯 Go 确定性题目质检护栏 `ValidateQuestion`，覆盖空题干、模板串台、裸下划线、槽位数与条目数不一致、悬空挖空、填空答案过长、维度泄题、条目过多；未通过自动打回重写 1 次，并记录 `question_guard` / `question_rewrite` 轨迹。
- **验证与回归防线**：`core/guardrail/question_test.go` 逐条覆盖 8 条规则；`docs/item_writing_guide.md` 固化题型规范与正反例；CLI `eval` 内置题目质量用例统计 `question_validity_rate`。

### 5. 自由追问被「强制片段 + 考试防泄题护栏」卡死（`7165525`）

- **现象**：学习者想就某个概念自由提问时，必须先选中原文片段；回答被考试防剧透护栏反复拦截或强制改写，难以获得完整精讲。
- **根因**：自由追问与考核模式共用同一套提示词和护栏策略，防泄题约束被错误套用到非考试场景。
- **解决方案**：彻底解耦自由追问与考核模式：片段可选；关闭考试防剧透提示词；支持流式理论/代码精讲与按需联网查证；引入 3 级软边界防偏题，偏题轮次标记 `SkipHistory`，不写入主学习上下文。
- **验证与回归防线**：`pedagogy` 自由追问单测与桌面端控制器单测覆盖无片段追问、偏题跳过历史与联网降级；工作台无头冒烟测试验证交互链路。

### 6. Rubric 条目错配与 `not_asked` 滥用（`a773918` / `9801fe4`）

- **现象**：模型遗漏必答项 `seq:1` 时，`seq:2` 的评分结果被错误顶替到 `seq:1` 上；模型把全部条目都标为 `not_asked` 以逃避评分。
- **根因**：评分结果解析按位置兜底过于宽松；`not_asked` 缺少全量滥用兜底。
- **解决方案**：`findItem` 采用三层严格匹配（优先 `seq`，其次 `criterion` 精确匹配，仅当条目既无 `seq` 也无 `criterion` 时才允许位置兜底），防止错配；`EvaluateRubric` 对全部标为 `not_asked` 的情况执行 fail-closed，忽略所有 `not_asked` 标记并按全量条目严格计 0 分；必答项未全中一票否决。
- **验证与回归防线**：`core/guardrail/guardrail_test.go` 覆盖错配、漏项、全量 `not_asked` 与必答项否决；CLI `eval` 的 `grade_anti_leniency_acc` 对比裸模型与护栏模式的防放水准确率。

---

## 二、真实文档解析（PDF / DOCX）实战问题

### 7. PDF 文本切块碎片化与缺少原课件对照预览（`c8f8d08`）

- **现象**：纯文本提取后行序混乱、句子断裂；学习者看题时无法对照原课件页面。
- **根因**：直接按 PDF 内容流顺序拼接文本，忽略行坐标；桌面端只有提取文本，没有原版式预览。
- **解决方案**：桌面端新增内嵌原生 PDF 预览器（仅监听 `127.0.0.1` 随机端口的回环服务 + 随机令牌 + 路径/扩展名校验），支持按考点自动跳页；解析侧使用 `GetTextByRow()` 按行坐标重组文本，保留页码与行号定位。
- **验证与回归防线**：PDF 解析单测覆盖多页提取与行重组；`desktop/pdf_preview.go` 校验路径越界与扩展名；桌面端无头冒烟测试覆盖预览面板渲染。

### 8. 4 类真实 PDF 极端排版缺陷（`e1a3499` / `d3fdaa2`）

- **现象与根因**：
  - **浏览器打印 PDF 整页倒序**：部分打印生成器输出倒置 Y 轴坐标，按原始顺序读取导致整页文本自下而上；
  - **arXiv 类双栏论文左右交错**：按内容流直接拼接会把左右栏文字交错在一起，且 TJ 数组拆字丢失空格、部分字形零坐标叠字；
  - **防复制混淆字体 PDF 含大量控制字符**：特殊字体编码映射出数百个 ASCII/C1 控制符，污染文本与检索；
  - **混合扫描页 PDF 静默丢页**：纯扫描图片页没有文本层，解析时被直接忽略且无提示。
- **解决方案**：
  - 自动检测行 Y 坐标序列，若为倒序则恢复自上而下正序；
  - 按 X 坐标分栏（先左栏后右栏），同 X 文本合并，并用中英文间距启发式补齐被 TJ 拆字丢失的空格；
  - 彻底剥离全部非法 ASCII/C1 控制字符（确保残留控制符数为 `0`），同时统计混淆比例，超过阈值时产出明确中文告警并在导入消息与状态栏透出；
  - 按页记录 `empty_pages` 元数据，导入时明确提示扫描页已跳过。
- **验证与回归防线**：`core/ingest/ingest_test.go` 覆盖倒序页、双栏交错、控制符清洗与混合扫描页 `empty_pages` 计数；导入警告链路在桌面端控制器单测中验证透出。

### 9. 纯 Go `.docx` 解析与 Zip Bomb 风险（`6c4d856`）

- **现象**：需要支持课程实验报告等 `.docx` 资料，但不能引入 CGO 或外部依赖，同时要防止恶意超大压缩包耗尽内存。
- **根因**：`.docx` 本质是 ZIP 打包的 XML，若一次性读入解压流存在 Zip Bomb 风险。
- **解决方案**：使用标准库 `archive/zip` + `encoding/xml` 流式解析标题、段落与表格，保留章节结构；对解压内容配置 `io.LimitReader` 大小上限，超限返回明确错误。
- **验证与回归防线**：`core/ingest` 单测覆盖标题/段落/表格提取、损坏包与超限截断；`harness-cli demo` 与桌面端导入流程回归验证。

---

## 三、联网查证与溯源问题

### 10. `FallbackSearcher` 首个超时吃光全部父级超时预算（`e1a3499`）

- **现象**：默认自动搜索链中，第一个提供方超时后整个查证流程直接失败，后续提供方没有机会接管。
- **根因**：多个检索器共享同一个父级超时上下文，首个慢提供方耗尽预算，降级链形同虚设。
- **解决方案**：总超时提升至 8s；对非末位检索器分配受控子超时，区间限定在 `[1500ms, 4500ms]`；仅当父级 `ctx` 真正取消时才中断降级；同时为中文 Wikipedia 查询补充英文兜底。
- **验证与回归防线**：`core/grounding/grounding_test.go` 包含 `TestFallbackSearcherChildTimeoutLetsNextTakeOver`、降级与空结果告警测试；网络错误统一转为警告，不阻塞主流程。

### 11. 速查卡落库误覆盖外部网页引用的 `SourceID`（`e8bc536`）

- **现象**：速查卡附带的外部网页引用在落库时被错误回填为本地资料 `SourceID`，导致溯源链接失真。
- **根因**：`ExtractAndSave` 统一给所有引用回填本地 `SourceID`，未区分本地原文引用与外部网页引用。
- **解决方案**：`ExtractAndSave` 仅对 `URL == ""` 的本地引用回填 `SourceID`，保留外部网页引用的原始 `URL` 与来源信息。
- **验证与回归防线**：`TestQuickRefGroundingExtractAndSavePreservesURL` 断言外部引用 URL 不被覆盖且本地引用仍正确关联。

---

## 四、桌面 UI、Windows 平台与存储安全问题

### 12. Windows 桌面端黑框控制台、多进程与插件子进程闪窗（`c8f8d08` / `d3fdaa2`）

- **现象**：双击桌面端时出现控制台黑框；重复启动产生多个窗口；调用外部能力插件时闪烁子进程控制台窗口。
- **根因**：默认 Go 构建生成控制台子系统 PE；未做单实例约束；Windows 子进程默认创建新控制台窗口。
- **解决方案**：Windows GUI 编译使用 `-ldflags "-H=windowsgui"`（对应 `PE_SUBSYSTEM=2`）；启动时通过 `RequestSingleInstanceLock` 获取单实例锁，并用 `OnSecondInstance` 唤起已有窗口；插件宿主在 `core/plugin/proc_windows.go` 设置 `SysProcAttr{HideWindow: true}`。
- **验证与回归防线**：单实例与窗口参数在 `desktop/main.go` 固化；插件子进程隐藏逻辑按平台文件隔离（`proc_windows.go` / 非 Windows 实现），跨平台构建与 `go vet` 持续检查。

### 13. 多资料共用扁平消息流导致对话串台（`7165525`）

- **现象**：导入多份资料后，不同资料之间的问答记录混在同一消息流中，切换资料时上下文互相污染。
- **根因**：早期仅维护单一全局会话，消息与资料无归属关系。
- **解决方案**：实现按资料隔离的持久化多 Session：内存缓存活跃会话，SQLite `events` 表持久化并在重启后还原；工作台提供 `+新` 会话、历史会话条切换，左栏升级为 `▾/▸` 折叠资料树。
- **验证与回归防线**：桌面端控制器单测覆盖会话创建、切换与重启还原；无头冒烟测试覆盖折叠树与会话切换交互。

### 14. SQLite 删除资料/考点遗留孤儿速查卡、FTS5 索引与会话事件（`d3fdaa2`）

- **现象**：删除资料或考点后，关联的速查卡、FTS5 索引条目与会话事件仍残留在库中，检索时出现幽灵结果。
- **根因**：非外键关联表（`quickref_cards`、`quickref_fts`、`events`）未纳入删除事务。
- **解决方案**：`DeleteSource` / `DeleteKnowledgePoint` 改为单事务完整清理所有关联表，确保级联一致性，失败整体回滚。
- **验证与回归防线**：`core/memory` 单测断言删除后各关联表与 FTS 检索结果均清零；控制器删除流程单测回归验证。

### 15. 本地 Markdown 导出路径安全（路径穿越与 Windows 保留设备名 `CON`/`NUL`/`COM1`）（`a773918`）

- **现象**：学科名、会话 ID 等用户可控字段直接拼进导出路径时，可能出现 `..` 路径穿越，或在 Windows 上生成 `CON`/`NUL`/`COM1` 等非法文件名。
- **根因**：文件名分段未做清洗，删除操作未校验目标是否位于允许目录内。
- **解决方案**：`sanitizeSegment` 清理 Windows 非法字符、首尾点/空格并过滤保留设备名；`isWithinDir` 校验目标路径必须位于基准目录内，限制删除范围绝不越界；写入采用同目录临时文件原子替换。
- **验证与回归防线**：`core/memory/memory_test.go` 覆盖路径穿越、保留设备名、跨盘符逃逸与原子写入；导出/删除流程单测回归。

### 16. 官方外部能力插件复制出仓库后缺少 `go.mod` 无法 `go run .`（`d3fdaa2`）

- **现象**：用户将 `plugins/` 下的官方示例插件复制到本机插件目录后，`plugin.yaml` 中的 `command: ["go", "run", "."]` 因缺少模块定义而失败。
- **根因**：插件最初依赖主仓库的 `go.mod`，脱离仓库后无法独立构建。
- **解决方案**：为 `plugins/anki-tsv-exporter` 与 `plugins/powercontext-bridge` 各自补充独立 `go.mod`，并新增仓库外复制运行单测，验证复制到临时目录后可独立 `go run .` 完成 `aporis.ping`。
- **验证与回归防线**：插件集成单测在仓库外临时目录复制插件并执行 RPC 探测；`go test ./...` 持续覆盖两个官方插件。

### 17. MyGo Native UI 控件语义与无头自动化测试（`854e6b8` / `e1a3499` / `d3fdaa2`）

- **现象**：按经验使用 MyGo 控件 API 出现按钮不显示文字、布局子节点重复追加等问题；前台弹出真实窗口的冒烟测试在无人值守环境下不稳定、易污染桌面。
- **根因**：未核对本机 MyGo 真实源码语义（例如 `ButtonBase.Label` 仅设置无障碍名而不绘制文字、`Children` 为追加行为而非替换）；真实窗口测试依赖显示会话且难以稳定断言。
- **解决方案**：先读取本机 MyGo（`v0.11.1`）真实源码核对 API 行为后再封装控件；废弃前台弹窗冒烟方式，沉淀永久性 100% 无头离屏测试 `desktop/headless_smoke_test.go`，使用 `ui.NewTesterWith` 在 1440×880 尺寸下覆盖五大板块深浅色渲染与核心交互。
- **验证与回归防线**：`desktop/headless_smoke_test.go` 纳入常规 `go test ./...`，无需显示设备即可回归 UI；控制器单测与无头测试共同构成桌面端回归防线。
