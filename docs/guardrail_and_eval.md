# 护栏规则与量化评测

Aporis 用「确定性 Go 规则 + 可选模型语义复查」两层护栏守住学习闭环：既不泄露完整答案或隐蔽剧透，也不因模型客气而放水。出题阶段的题面质量规则见 [item_writing_guide.md](item_writing_guide.md)。

## 1. 严格掌握状态机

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

## 2. 第一层：确定性护栏（0 额外 LLM 调用）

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

`ValidateQuestion(QuestionCheckInput)` 在出题解析出 `check_items` 后立即执行，共 8 条纯 Go 规则；不通过时自动打回模型重写 1 次（温度 0.2、JSON 模式），并记录 `question_guard` / `question_rewrite` 轨迹与事件：

1. `empty_question`：题干去除空白后为空。
2. `meta_leak`：题干包含「标注原文出处」「标注页码」「页码/段落」「待核实」「作答要求」「【简答题】」「【考察题】」等模板串台词。
3. `raw_underscores`：非代码区（忽略围栏与行内反引号）出现连续 3+ 个 ASCII 下划线。
4. `cloze_count_mismatch`：存在空白槽位且 `check_items` 非空，但槽位数与条目数不一致。
5. `ambiguous_cloze`：含槽位句子有效上下文（去除序号、空白、标点后）不足 6 字（悬空整句挖空）。
6. `cloze_answer_too_long`：槽位数与条目数相等时，任一 `expected` 去空白后超过 16 字。
7. `ask_spoiler`：`expected` 去空白长度 ≥ 3 且作为子串出现在公开维度名 `ask` 中。
8. `too_many_items`：`check_items` 超过 4 条。

完整题型规范与正反例见 [item_writing_guide.md](item_writing_guide.md)。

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
