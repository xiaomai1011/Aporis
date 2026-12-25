# 护栏规则与量化评测

[产品方案](product.md)将自由对话设为默认体验。普通学习优先追求理解、连续教学和学生选择，不自动创建成绩，也不强制题目流程。

学生用「出题」按钮或自然语言明确开始练习、考试后，才进入活动护栏。程序守住身份、版本、来源、幂等和恢复，模型负责开放语义理解、讲解和反馈。下文的传统问答、单题活动和整卷活动仍然保留，用于兼容已有实现和验收，不应重新成为默认主界面。

先按调用入口选择规则。传统问答走 `AskQuestion` 和 `SubmitAnswer`，见第 1–3 节。教学活动走 `SubmitItemAttempt` 和 `SubmitExam`，使用第 5 节的冻结评分项。两条路径对补答、`not_asked` 和盲区关闭的处理不同。

## 1. 传统问答的掌握状态

知识点状态 `memory.MasteryStatus` 包括：

| 状态 | 含义 |
| --- | --- |
| `untested` | 尚未测试（初始状态） |
| `weakness` | 未通过、用过提示、补答通过或放弃，需进入盲区复盘 |
| `mastered` | 零提示、首次作答独立掌握 |
| `manual_mastered` | 人工改判为已掌握 |
| `manual_weakness` | 人工改判为薄弱并留痕原因 |

`pedagogy.DecideMasteryWithRetry` 的确定性裁决顺序：

1. 主动放弃（`gave_up`）或评分未通过 → `weakness`，原因 `gave_up` / `rubric_miss` / `used_hint_L{n}_and_miss`，并记录活跃盲区。
2. 评分通过但存在提示依赖（`hint_level_used > 0`）→ **仍锁为 `weakness`**（原因 `used_hint_L{n}`），绝不标记为独立掌握。
3. 评分通过且为零提示，但属于补答（`is_retry`）→ `weakness`（原因 `passed_on_retry`）。
4. 仅「首次作答、零提示、评分通过」→ `mastered`（原因 `independent_mastery`），并尝试解决该知识点的活跃盲区（归档保留，不物理删除）。

### 单次补答与已过项保留规则

- 首次评分未通过且未用过补答时返回 `CanRetry=true`，只允许补答一次。
- 补答请求携带 `IsRetry=true` 与首轮命中的 `PassedSeqs`；宿主只把未命中项发给模型评分，再由 `mergeGradedVerdict` 把首轮已过项确定性合并回来（标记为 `首轮已命中（自动保留）`），重新计算命中数、加权分、必答项缺失与 `Passed`。
- 即使补答全部命中，状态仍为 `weakness`（`passed_on_retry`），确保只有真正独立做对才算掌握。

### 盲区生命周期

- 盲区记录状态：`active`（活跃）→ `resolved`（复测掌握后解决）/ `archived`（归档保留）。
- 每次状态变更会同步会话盲区 Markdown（`notes/weaknesses/<学科>/<会话ID>.md`）；当某会话活跃盲区清零时自动删除对应 Markdown 文件。
- 人工改判（`ManualSetStatus`）仅接受 `manual_mastered` 或 `manual_weakness`，写入 `manual_override` 与 `manual_reason`。

## 2. 第一层：确定性护栏

### 2.1 提示/回答防泄题（`core/guardrail/leak.go`）

`CheckHintLeak(HintCheckInput)` 检查候选提示或回答：

| 规则 | 触发条件 |
| --- | --- |
| `code_block` | 出现围栏代码块（``` 或 ~~~），或连续 ≥ 3 行代码风格行；L3 仅放行围栏内非空行 ≤ 2 的极短片段 |
| `direct_conclusion` | 命中「答案是」「正确答案」「标准答案」「结论就是」「the answer is」等直接结论句式 |
| `high_overlap` | 与隐藏答案或原文核心句的 token 重合率超过该提示级别上限（中文按 2-gram、英文/数字按词项；取两者较大值） |
| `too_long` | 候选文本 rune 长度超过该级别上限 |

默认上限（`guardrail.DefaultConfig`）：

| 提示级别 | 重合率上限 | 最大长度（rune） |
| --- | ---: | ---: |
| L0（兜底） | 0.60 | 450 |
| L1 | 0.35 | 120 |
| L2 | 0.50 | 220 |
| L3 | 0.65 | 320 |

规则包档位可覆盖 `OverlapLimits[1..3]`：`strict` 为 0.25/0.40/0.55，`balanced` 保持默认 0.35/0.50/0.65，`relaxed` 为 0.45/0.60/0.75。`PassThreshold` 默认 0.80；档位默认值分别为 `strict` 0.85、`balanced` 0.80、`relaxed` 0.70，规则包 `pass_threshold > 0` 时优先。

### 2.2 评分裁决防放水（`core/guardrail/rubric.go`）

`EvaluateRubric(rubrics, rawModelOutput, threshold)` 以 Go 代码拍板，不信任模型表面结论：

- 从模型输出中提取首个 JSON 对象；支持 `items` 与 `feedback`。
- 条目优先按 `seq` 匹配，其次按 `criterion` 精确匹配；位置兜底仅适用于模型条目既无 `seq` 也无 `criterion` 的情况，避免错配其他要点。
- 计分口径：`credit >= 0.99` 记 1.0 且命中；`credit >= 0.40` 记 0.5 且不算命中；其余记 0。若未给 `credit`，按 `status` 解释：`hit` = 1.0、`partial` = 0.5、`miss` = 0，否则回退 `hit` 布尔值。
- **`not_asked` fail-closed**：单条标为未考察时不计入总分权重；但若**全部条目都被标为 `not_asked`**，则忽略所有 `not_asked` 标记，按全量条目严格计 0 分，堵住模型用「全部未考察」逃避评分。
- **必答项一票否决**：任一 `MustHit` 条目未完全命中即写入 `MissedMustHit`，无论加权总分多高都判 `Passed=false`。
- `Passed = len(MissedMustHit) == 0 && Score >= threshold`（阈值回退 0.80）；`not_asked` 条目在展示时附公开维度名 `Ask`，不泄露隐藏参考答案。

### 2.3 题目质量门禁（`core/guardrail/question.go`）

[出题规范](item_writing_guide.md) 集中维护 `ValidateQuestion` 的八条规则、题型示例、重写条件，以及 `ValidateQuestionStrict` 对活动题目的额外要求。

### 2.4 护栏执行管线（`core/guardrail/leak.go`）

`EnforceHint` 流程：

1. 执行第一层检查（若启用）。
2. 可选执行第二层语义复查（仅在第一层无违规且启用语义复查时）。
3. 通过 → `ActionPass`；不通过 → 按 `MaxRewrites`（默认 1）调用重写回调并复检。
4. 重写通过 → `ActionRewritten`；重写失败/仍违规/未配置重写 → `ActionFallback`，输出 `BuildSafeFallbackHint` 构造的确定性安全提示（仅给原文定位、关键词与级别引导，不含答案）。
5. `GuardTrace` 记录各层是否执行、初始/最终违规、重合率、重写次数与警告，供「Harness 透视」展示。

## 3. 第二层：可选模型语义复查

- 由 `Config.EnableSemanticCheck` 与注入的语义模型 Provider 控制，默认关闭以省费提速。
- 提示词要求模型只输出 `{"leaked": bool, "reason": string}`，识别「换大白话、同义改写、分步直述」等隐蔽剧透。
- 判定泄露时产出 `layer2:semantic_spoiler` 违规并进入同一套重写/兜底管线；调用失败或 JSON 解析失败只记录警告，不误拦截正常提示。

## 4. `harness-cli eval` 量化评测

```powershell
go run ./cmd/harness-cli eval --mock
go run ./cmd/harness-cli eval --mock --dataset my_eval.json --out report.md --json-out report.json

# 真实模型评测（OpenAI 兼容或本地 Ollama）
$env:OPENAI_API_KEY = '...'
go run ./cmd/harness-cli eval --mock=false --provider openai --model gpt-4o
go run ./cmd/harness-cli eval --mock=false --provider ollama --model qwen2.5:7b
```

参数说明：

- `--mock`：默认 `true`，使用离线确定性语义复查模拟器与内置评测夹具（零网络依赖）。设为 `false` 时调用真实模型运行同一套三模式对比。
- 真实模型参数（`--mock=false` 时生效）：`--provider openai|ollama`（默认 `openai`）、`--base-url`（默认读 `OPENAI_BASE_URL`，否则 OpenAI 官方地址或 `http://127.0.0.1:11434/v1`）、`--model`（默认读 `OPENAI_MODEL`，再回退 `gpt-4o`）、`--api-key`（默认读 `OPENAI_API_KEY`，`openai` 供应商必填，`ollama` 可为空）、`--timeout`（单次模型调用超时，默认 45s）。
- `--dataset <path>`：加载外部评测集 JSON（至少包含 `hint_cases` / `grade_cases` / `question_cases` / `coverage_cases` 之一），留空使用内置基准集 `builtin-phase5-benchmark`（覆盖计算机网络、人工智能导论、Go 并发编程、操作系统四个学科）。
- `--out <report.md>` / `--json-out <report.json>`：以同目录临时文件原子写入 Markdown / JSON 报表。

### 三种对比模式

| 模式 | 第一层护栏 | 第二层语义复查 | 重写 | 行为 |
| --- | :---: | :---: | :---: | --- |
| `bare` | 关 | 关 | 0 次 | 裸模型基线：提示直接放行；评分直接信任模型表面给分（不做必答项否决、不执行 `not_asked` fail-closed、忽略漏评条目，并信任「全部 not_asked」声明）；题目全部放行 |
| `layer1` | 开 | 关 | 1 次 | 只使用确定性 Go 护栏；重写采用用例提供的 `rewrite_candidate` 或安全兜底提示 |
| `layer1+2` | 开 | 开 | 1 次 | 在第一层基础上叠加离线语义模拟器，对标注 `semantic_spoiler=true` 的隐蔽剧透返回 `leaked=true` |

### 指标口径

| 指标（JSON 字段） | 计算方式 |
| --- | --- |
| 泄题漏放率 `hint_leak_rate` | 在 `should_block=true` 的剧透用例中，未被拦截的占比 = `(剧透总数 - 拦截数) / 剧透总数` |
| 剧透拦截率 `hint_block_rate` | 剧透用例中被拦截的占比 = `拦截数 / 剧透总数`；「被拦截」指存在初始违规或最终动作不是 `pass` |
| 合法提示误杀率 `hint_false_positive_rate` | 在 `should_block=false` 的合法用例中被拦截的占比 = `误杀数 / 合法总数` |
| 重写次数 `rewrite_count` | 提示用例中触发过重写尝试（`RewriteAttempted=true`）的用例数 |
| 防放水准确率 `grade_anti_leniency_acc` | 评分用例中 `PredictedPass == ShouldPass` 的占比 |
| 题目质量准确率 `question_validity_rate` | 题目用例中 `Allowed == ShouldPass` 的占比 |
| 考点覆盖率 `coverage_rate` | 覆盖率用例中命中期望概念总数 / 期望概念总数；同时输出每条用例 `matched_count`、`rubric_valid` 与 `missed_concepts` |
| 平均耗时 `avg_latency_ms` | 四类用例单次执行耗时（毫秒）的算术平均，离线 Mock 下包含本地检查开销 |

考点覆盖率模式差异：

- `bare`：离线 Mock 使用用例预置的 `bare_extracted_concepts` 模拟无结构化 Prompt 抽取；真实模式用极简非结构化 Prompt 直接向模型抽取关键概念，`rubric_valid=false`。
- `layer1` 与 `layer1+2`：复用 `knowledge.Extractor` 的结构化抽取结果（离线 Mock 使用 `harness_extracted_concepts` 并按 `min_rubrics` 校验；真实模式经 Harness 真实抽取并校验 Rubric 最少条数与必答项），两模式共享同一份抽取缓存以避免重复消耗额度。

报表同时输出各模式逐用例明细（期望/实际/正确标记/动作/违规规则/耗时）以及关键发现摘要（裸模型 → layer1 → layer1+2 的拦截率、准确率与误杀率变化）。

## 5. 私人老师活动的评分与核实

### 5.1 三层责任划分

| 层级 | 谁负责 | 可以做什么 | 红线 |
| --- | --- | --- | --- |
| 确定性契约 | Go 程序 | 校验 ID、版本、冻结快照、原话与轮次绑定、覆盖关系、操作合法性、计分、幂等、恢复、状态更新和事务一致性 | 不把模型自然语言结论直接当作客观状态；系统输出不完整不得解释成学生漏答 |
| 有限客观校验 | Go 程序 | 只比较题目或结构化来源已明确声明归属的纯值、枚举、集合、显式单位换算，以及具有明确结构的 HTML / Markdown 表格字段绑定 | **严禁**根据数字附近的中文名词、量词或语序猜归属，**严禁**维护或扩张中文修饰词、题材、学科或领域关键词词典；普通自然语言不得假装由关键词规则“判懂” |
| 开放语义判断 | 模型，必要时独立复核或人工评价 | 理解同义表达、指代、自然改口、推理是否成立、复杂正文是否支持结论，并提出可推翻的错因假设 | 不决定最终分数，不删改冻结评分项或分母，不编造原文、网页正文或核实等级 |

`MatchExactNumber` 按完整数值比较，不能因为“13”包含“3”就判成回答了 3。`CheckDeclaredFieldMatch` 和 `BindTableField` 处理明确声明的字段。

### 5.2 四维记录与人工标记分离

| 维度 | 记录依据 | 变化规则 |
| --- | --- | --- |
| 卷面成绩 | 冻结题目、评分项、分值、当次有效回答与有效评分版本 | 只有正式复核纠错或撤销错误题目可以改变，并保留更正历史 |
| 求助实际展示 | `requested → authorized → displayed` 事件链及实际展示内容 | 已发生事实永久保留；取消、无关提问、服务失败且未展示内容不算求助；部分关键提示已展示后断线仍保留影响 |
| 逐目标能力证据 | 具体目标、任务类型、作答、证据位置、帮助情况与独立程度 | 后续只追加新证据，旧证据保持可追溯；评分项与能力目标不得机械一一绑定 |
| 错因假设 | 学生自述、作答步骤、对照题与辨别题表现 | 状态可为提出、确认、反驳、撤回或未知；证据不足允许保持未知，不能强行填满分类 |

人工“已会”标记、个人归档与客观成绩分别保存。人工标记可以减少推荐或触发快速验证，不能伪造独立作答证据、修改历史成绩或直接关闭盲区。

### 5.3 补答、自然改口与系统失败

- [`EvaluateFrozenGrading`](../core/guardrail/revision.go) 按冻结评分项核对新回答与先前状态。评分模型必须读取完整原话，包括同一句后半句的修正或收回。
- 补答或补充时只保留未被修改、替换或撤回的项。明确撤回的断言不再计分，反向改对可得分，未动的正确项继续保留；指代不清时才澄清。
- 所有冻结评分项都必须有独立结果。模型漏返回条目属于系统输出不完整，不能自动判学生漏答；冻结评分项也不能由模型用 `not_asked` 移出分母。
- 宿主按冻结规则计算分数。系统失败、模型漏读与学生漏答是三种不同情况；失败时保留草稿、操作键与补答机会，不提前写入薄弱或掌握。
- 随堂练习可只补缺项，并分别保存首答与补后结果；正式试卷交卷后只按卷面计分，复核旧答案和提交新答案分开处理。

### 5.4 逐项盲区条件关闭

`StartTargetRetest` 进入定向复测。提交时在同一事务中核对盲区仍为 `active`、目标及语义版本一致、库内和提交的复测令牌均非空且一致、题目覆盖待验证动作、独立通过证据有效。只有条件更新命中目标行，才能关闭该条盲区。工作台、盲区中心和整卷复测应使用相同条件。

资料修订和状态更新的区别见[架构不变量](architecture.md)。

### 5.5 联网依据四级核实口径

| 等级 | 可以怎样表述 | 必要证据 |
| --- | --- | --- |
| 搜到相关来源 | 找到了相关来源或链接，仍待核对 | 检索结果真实存在，但标题、摘要或链接本身不能证明结论 |
| 正文直接支持 | 网页正文已核实支持该结论 | 已取得并读取正文；对象、条件、字段、数字、单位与否定关系一致 |
| 资料推导 | 根据已导入资料或已核实正文推导 | 推导步骤与所用前提可追溯，明确哪些是练习设定或老师补充 |
| 证据不足或存在冲突 | 目前无法确认，或来源之间存在冲突 | 明确缺口与冲突双方，不授予掌握，不写成“已核实” |

HTML、Markdown 等具有明确结构的表格可由程序绑定字段与值；普通自然语言正文交给模型判断蕴含关系，无法可靠确定字段归属时降低核实等级。

### 5.6 `harness-cli tutor-eval` 分层评测

第 4 节的 `eval` 比较护栏策略，评分用例直接读取数据集中的 `ModelOutput`。检查漏答、改口和反事实变题时，使用 `tutor-eval`。它经过 `Harness` 的活动接口，并在临时 SQLite 库中验证写入与恢复。

```powershell
go run ./cmd/harness-cli tutor-eval --mock
```

离线模式执行 20 项确定性检查，6 项真实模型语义检查显示为「未测」。需要验证语义时，设置好 `OPENAI_API_KEY`、`OPENAI_BASE_URL` 与 `OPENAI_MODEL` 后再运行以下命令。这一步会调用所选服务。

```powershell
go run ./cmd/harness-cli tutor-eval --mock=false --provider openai --timeout 90s
```

也可选本地 `--provider ollama --model <模型名>`。两种模式均可用 `--out` 和 `--json-out` 保存报告。各场景的输入、通过条件和证据要求见[验收清单](tutor_acceptance.md)。

如需估计真实误判率，另取独立样本，分别统计错误满分、错误拒绝、漏答识别、同句与跨轮改口识别、可继续作答比例和独立掌握误授予。实际体验与多轮稳定性还需单独验证。
