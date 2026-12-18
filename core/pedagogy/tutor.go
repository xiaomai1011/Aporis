package pedagogy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	hctx "github.com/xiaomai1011/pedagogy-harness/core/context"
	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/knowledge"
	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

const singleStepDiscipline = "你是一名严格遵守「单步聚焦追问纪律」的学习教练：每次只推进一个最小认知步骤，只问一个聚焦问题或只给一级提示，绝不一口气讲透答案、绝不直接给出完整答案或完整代码。所有提问与提示必须紧扣提供的原文内容。"

// Tutor 编排出题、分级提示、客观评分、放弃、自由追问与盲区生命周期。
type Tutor struct {
	cfg       TutorConfig
	assembler *hctx.Assembler
	guard     *guardrail.Guard
}

// NewTutor 校验配置并构造教学编排器。
func NewTutor(cfg TutorConfig) (*Tutor, error) {
	if cfg.Provider == nil {
		return nil, errors.New("教学编排器缺少模型供应商 Provider")
	}
	if cfg.Store == nil {
		return nil, errors.New("教学编排器缺少记忆库 Store")
	}
	if cfg.Assembler == nil {
		cfg.Assembler = hctx.NewAssembler()
	}
	if cfg.Guard == nil {
		cfg.Guard = guardrail.New(guardrail.DefaultConfig(), nil)
	}
	if cfg.PassThreshold <= 0 {
		cfg.PassThreshold = 0.80
	}
	return &Tutor{cfg: cfg, assembler: cfg.Assembler, guard: cfg.Guard}, nil
}

func (t *Tutor) directives(extra string) string {
	parts := []string{singleStepDiscipline}
	if s := strings.TrimSpace(t.cfg.StyleDirectives); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(extra); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n\n")
}

func hintLevelInstruction(level int) string {
	switch level {
	case 1:
		return "L1（定位级）：只给关键词与原文位置线索，帮助学习者自己定位概念，不要解释结论或推理过程。"
	case 2:
		return "L2（思路级）：拆解思考思路与步骤框架，引导学习者自己完成推理，不要给出关键结论或答案。"
	default:
		return "L3（关键步级）：只点出最关键的一步或一个必要检查点，绝不给出完整答案、完整推导或代码。"
	}
}

func (t *Tutor) assemble(in hctx.AssembleInput) (hctx.AssembledContext, error) {
	in.AgentSpec = t.cfg.AgentSpec
	if in.SystemDirectives == "" {
		in.SystemDirectives = t.directives("")
	}
	if in.Budget == (hctx.Budget{}) {
		in.Budget = t.cfg.Budget
	}
	return t.assembler.Assemble(in)
}

func (t *Tutor) assembleKP(kp memory.KnowledgePoint, chunks []memory.Chunk, weak []memory.Weakness, history []hctx.Turn, userTurn, query, sys string) (hctx.AssembledContext, error) {
	return t.assemble(hctx.AssembleInput{
		SystemDirectives: t.directives(sys), Query: query, FocusChunkID: kp.ChunkID, Chunks: chunks,
		RelatedWeaknesses: weak, History: history,
		CurrentUserTurn: hctx.Turn{Role: llm.RoleUser, Content: userTurn},
	})
}

func (t *Tutor) loadContext(kpID string) (memory.KnowledgePoint, []memory.Chunk, []memory.Weakness, error) {
	kp, err := t.cfg.Store.GetKnowledgePoint(kpID)
	if err != nil {
		return kp, nil, nil, err
	}
	chunks, err := t.cfg.Store.ListChunks(kp.SourceID)
	if err != nil {
		return kp, nil, nil, err
	}
	filter := memory.WeaknessFilter{Status: memory.WeaknessActive}
	if strings.TrimSpace(kp.Subject) != "" {
		filter.Subject = kp.Subject
	} else {
		filter.KPID = kp.ID
	}
	weak, err := t.cfg.Store.ListWeaknesses(filter)
	return kp, chunks, weak, err
}

func (t *Tutor) appendEvent(sessionID, kpID, eventType string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = t.cfg.Store.AppendEvent(memory.Event{SessionID: sessionID, KPID: kpID, EventType: eventType, PayloadJSON: string(data)})
	return err
}

func (t *Tutor) syncSessionDoc(sessionID string) (string, error) {
	if t.cfg.NotesDir == "" || strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	path, err := t.cfg.Store.SyncSessionWeaknessDoc(t.cfg.NotesDir, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return path, err
}

func findChunk(chunks []memory.Chunk, id string) (memory.Chunk, bool) {
	for _, ch := range chunks {
		if ch.ID == id {
			return ch, true
		}
	}
	return memory.Chunk{}, false
}

func sourceExcerpt(chunks []memory.Chunk, focusID string) string {
	if ch, ok := findChunk(chunks, focusID); ok && strings.TrimSpace(ch.Content) != "" {
		return ch.Content
	}
	for _, ch := range chunks {
		if strings.TrimSpace(ch.Content) != "" {
			return ch.Content
		}
	}
	return ""
}

func locatorFor(kp memory.KnowledgePoint, chunks []memory.Chunk) string {
	if s := strings.TrimSpace(kp.SourceLocator); s != "" {
		return s
	}
	if ch, ok := findChunk(chunks, kp.ChunkID); ok {
		return knowledge.FormatChunkLocator(ch)
	}
	return ""
}

func hiddenAnswer(kp memory.KnowledgePoint, rubrics []memory.RubricItem) string {
	parts := make([]string, 0, 1+len(rubrics))
	if s := strings.TrimSpace(kp.Summary); s != "" {
		parts = append(parts, s)
	}
	for _, r := range rubrics {
		if c := strings.TrimSpace(r.Criterion); c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, "\n")
}

func keywordsFor(kp memory.KnowledgePoint) []string {
	if title := strings.TrimSpace(kp.Title); title != "" {
		return []string{title}
	}
	return nil
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// sanitizeMarkdownBlanks 将非代码区域中会被 Markdown 解析为强调/加粗的连续下划线
// 替换为等长的全角下划线，保留单下划线标识符（如 snake_case）与代码块原样。
func sanitizeMarkdownBlanks(s string) string {
	if s == "" || !strings.ContainsRune(s, '_') {
		return s
	}
	lines := strings.Split(s, "\n")
	inFence := false
	var fenceChar byte
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence {
			if len(trimmed) >= 3 && trimmed[0] == fenceChar && trimmed[1] == fenceChar && trimmed[2] == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = true
			fenceChar = trimmed[0]
			continue
		}
		lines[i] = sanitizeLineBlanks(line)
	}
	return strings.Join(lines, "\n")
}

func sanitizeLineBlanks(line string) string {
	if !strings.ContainsRune(line, '_') {
		return line
	}
	runes := []rune(line)
	var b strings.Builder
	b.Grow(len(line))
	codeTicks := 0
	i := 0
	for i < len(runes) {
		r := runes[i]
		if r == '`' {
			j := i
			for j < len(runes) && runes[j] == '`' {
				j++
			}
			runLen := j - i
			if codeTicks == 0 {
				codeTicks = runLen
			} else if runLen == codeTicks {
				codeTicks = 0
			}
			b.WriteString(string(runes[i:j]))
			i = j
			continue
		}
		if r == '_' && codeTicks == 0 {
			j := i
			for j < len(runes) && runes[j] == '_' {
				j++
			}
			runLen := j - i
			replace := false
			if runLen >= 3 {
				replace = true
			} else if runLen == 2 {
				prevAlnum := i > 0 && isASCIIAlnum(runes[i-1])
				nextAlnum := j < len(runes) && isASCIIAlnum(runes[j])
				replace = !prevAlnum || !nextAlnum
			}
			if replace {
				for k := 0; k < runLen; k++ {
					b.WriteRune('＿')
				}
			} else {
				b.WriteString(string(runes[i:j]))
			}
			i = j
			continue
		}
		b.WriteRune(r)
		i++
	}
	return b.String()
}

func (t *Tutor) chat(ctx context.Context, msgs []llm.Message, temp float64, jsonMode bool) (string, error) {
	req := llm.Request{Messages: msgs, Temperature: &temp}
	if jsonMode {
		req.ResponseFormat = &llm.ResponseFormat{Type: "json_object"}
	}
	resp, err := t.cfg.Provider.Chat(ctx, req)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Content), nil
}

func (t *Tutor) rewrite(ctx context.Context, base []llm.Message, candidate string, vs []guardrail.Violation, requirement string) (string, error) {
	var b strings.Builder
	b.WriteString("上一次输出未通过防泄题护栏，请按以下要求重写：\n" + requirement + "\n违规项：\n")
	for _, v := range vs {
		fmt.Fprintf(&b, "- [%s] %s\n", v.Rule, v.Detail)
	}
	msgs := make([]llm.Message, 0, len(base)+2)
	msgs = append(msgs, base...)
	msgs = append(msgs, llm.AssistantMessage(candidate), llm.UserMessage(b.String()))
	return t.chat(ctx, msgs, 0.2, false)
}

func (t *Tutor) enforce(ctx context.Context, in guardrail.HintCheckInput, msgs []llm.Message, requirement string) (guardrail.EnforceOutcome, error) {
	return t.guard.EnforceHint(ctx, in, func(ctx context.Context, vs []guardrail.Violation) (string, error) {
		return t.rewrite(ctx, msgs, in.Candidate, vs, requirement)
	})
}

func traceOf(action string, plugins []string, ac hctx.AssembledContext, start time.Time) StepTrace {
	return StepTrace{
		Action: action, Plugins: plugins, ContextSections: ac.Sections,
		SelectedChunkIDs: ac.SelectedChunkIDs, LatencyMs: time.Since(start).Milliseconds(),
	}
}

// applyOutcome 落实严格掌握裁决：独立掌握归档盲区并同步受影响文档；否则记入活跃盲区并同步当前文档。
func (t *Tutor) applyOutcome(kp memory.KnowledgePoint, outcome MasteryOutcome, sessionID string, hintLevel int, gaveUp bool) (string, int64, []string, error) {
	var synced []string
	if outcome.ResolveWeakness {
		active, err := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{KPID: kp.ID, Status: memory.WeaknessActive})
		if err != nil {
			return "", 0, nil, err
		}
		sids := map[string]bool{}
		if strings.TrimSpace(sessionID) != "" {
			sids[sessionID] = true
		}
		for _, w := range active {
			if strings.TrimSpace(w.SessionID) != "" {
				sids[w.SessionID] = true
			}
		}
		if err := t.cfg.Store.UpdateKnowledgePointStatus(kp.ID, memory.StatusMastered, false, outcome.Reason); err != nil {
			return "", 0, nil, err
		}
		resolved, err := t.cfg.Store.ResolveActiveWeaknessesByKP(kp.ID, sessionID)
		if err != nil {
			return "", 0, nil, err
		}
		for sid := range sids {
			path, err := t.syncSessionDoc(sid)
			if err != nil {
				return "", 0, nil, err
			}
			if path != "" {
				synced = append(synced, path)
			}
		}
		return "", resolved, synced, nil
	}
	if !outcome.RecordWeakness {
		return "", 0, nil, nil
	}
	if err := t.cfg.Store.UpdateKnowledgePointStatus(kp.ID, memory.StatusWeakness, false, outcome.Reason); err != nil {
		return "", 0, nil, err
	}
	w, err := t.cfg.Store.RecordWeakness(memory.Weakness{
		KPID: kp.ID, SessionID: sessionID, SourceID: kp.SourceID, Subject: kp.Subject,
		Title: kp.Title, Reason: outcome.Reason, HintLevelUsed: hintLevel, GaveUp: gaveUp,
	})
	if err != nil {
		return "", 0, nil, err
	}
	path, err := t.syncSessionDoc(sessionID)
	if err != nil {
		return "", 0, nil, err
	}
	if path != "" {
		synced = append(synced, path)
	}
	return w.ID, 0, synced, nil
}

// AskQuestion 读取 KP 与原文切片，生成一道紧扣原文的单步考察题。
func (t *Tutor) AskQuestion(ctx context.Context, req AskQuestionRequest) (AskQuestionResult, error) {
	start := time.Now()
	if strings.TrimSpace(req.KPID) == "" {
		return AskQuestionResult{}, errors.New("缺少知识点 ID")
	}
	kp, chunks, weak, err := t.loadContext(req.KPID)
	if err != nil {
		return AskQuestionResult{}, err
	}
	rubrics, err := t.cfg.Store.ListRubricItems(kp.ID)
	if err != nil {
		return AskQuestionResult{}, err
	}
	userTurn := fmt.Sprintf("请针对知识点「%s」出一道自然、聚焦的考察题（2–4 句话，像一对一好老师一样直切重点）。只输出题目本身，不要给出答案。", kp.Title)
	if s := strings.TrimSpace(kp.Summary); s != "" {
		userTurn += "\n知识点摘要：" + s
	}
	if len(rubrics) > 0 {
		var rb strings.Builder
		for _, r := range rubrics {
			flag := ""
			if r.MustHit {
				flag = " [必答]"
			}
			fmt.Fprintf(&rb, "- seq=%d%s: %s\n", r.Seq, flag, r.Criterion)
		}
		userTurn += "\n内部考察覆盖清单（仅用于对齐考察范围，确保问题自然覆盖 [必答] 维度；绝不要原样抄成评分条文，也绝不把具体标准答案/人名/年份/地点/结论写进题干）：\n" + rb.String()
	}
	userTurn += "\n出题四条明示禁令：\n" +
		"1. 严禁把 AI 自身的防幻觉规范转嫁给学习者——绝对禁止要求学习者标注原文页码/段落出处、标注「待核实」、按教材第 X 页原文回答或写「禁止推测」。\n" +
		"2. 严禁输出「【简答题】」「【考察题】」「作答要求：1. 2. 3.」等僵硬公文模板。\n" +
		"3. 严禁使用 ASCII 下划线 ___ 出填空题（如需填空请用「（ ？ ）」占位），也绝不泄露标准答案。\n" +
		"4. 严禁在问题里直接叫学生翻第几页照抄（页码留给提示或反馈时由 AI 主动给出，保护主动回忆）。\n" +
		"问法要求：根据知识类型自然采用对应的 Bloom 层次问法——概念/历史类问核心内容与意义，原理/算法类问因果机制或场景推演，对比类问核心差异与边界。"
	ac, err := t.assembleKP(kp, chunks, weak, nil, userTurn, kp.Title,
		"你是出题导师。你是一名专业、亲切、直切重点的一对一学科老师。用 2–4 句自然人话直接抛出 1 个聚焦清晰的问题，绝不追加多题、绝不提前给答案。严禁把 AI 自身规范（标注页码/出处、标注待核实、禁止推测）转嫁给学习者，严禁「【简答题】」「作答要求 1/2/3」等公文模板，严禁使用 ASCII 下划线 ___ 出填空题（如需填空请用「（ ？ ）」），严禁叫学生翻第几页照抄。")
	if err != nil {
		return AskQuestionResult{}, err
	}
	plugins := []string{"context", "llm"}
	var content string
	if req.OnChunk != nil {
		plugins = append(plugins, "stream")
		temp := 0.3
		resp, err := t.cfg.Provider.StreamChat(ctx, llm.Request{Messages: ac.Messages, Temperature: &temp}, req.OnChunk)
		if err != nil {
			return AskQuestionResult{}, fmt.Errorf("生成考察题失败: %w", err)
		}
		content = resp.Content
	} else if content, err = t.chat(ctx, ac.Messages, 0.3, false); err != nil {
		return AskQuestionResult{}, fmt.Errorf("生成考察题失败: %w", err)
	}
	question := sanitizeMarkdownBlanks(strings.TrimSpace(content))
	if question == "" {
		return AskQuestionResult{}, errors.New("模型返回的考察题为空")
	}
	if err := t.appendEvent(req.SessionID, kp.ID, "ask_question", map[string]any{
		"question": question, "chunks": ac.SelectedChunkIDs,
	}); err != nil {
		return AskQuestionResult{}, err
	}
	return AskQuestionResult{Question: question, Trace: traceOf("ask_question", plugins, ac, start)}, nil
}

// RequestHint 生成分级提示并强制经过防泄题护栏。
func (t *Tutor) RequestHint(ctx context.Context, req HintRequest) (HintResult, error) {
	start := time.Now()
	if strings.TrimSpace(req.KPID) == "" {
		return HintResult{}, errors.New("缺少知识点 ID")
	}
	level := ClampHintLevel(req.Level)
	kp, chunks, weak, err := t.loadContext(req.KPID)
	if err != nil {
		return HintResult{}, err
	}
	rubrics, err := t.cfg.Store.ListRubricItems(kp.ID)
	if err != nil {
		return HintResult{}, err
	}
	userTurn := fmt.Sprintf("请给出 L%d 提示。\n学习者尚未作答。", level)
	if attempt := strings.TrimSpace(req.LearnerAttempt); attempt != "" {
		userTurn = fmt.Sprintf("请给出 L%d 提示。\n学习者当前尝试：%s", level, attempt)
	}
	ac, err := t.assembleKP(kp, chunks, weak, req.History, userTurn, kp.Title+" "+req.LearnerAttempt,
		"你是提示导师。"+hintLevelInstruction(level))
	if err != nil {
		return HintResult{}, err
	}
	candidate, err := t.chat(ctx, ac.Messages, 0.3, false)
	if err != nil {
		return HintResult{}, fmt.Errorf("生成提示失败: %w", err)
	}
	if candidate == "" {
		return HintResult{}, errors.New("模型返回的提示为空")
	}
	checkIn := guardrail.HintCheckInput{
		Candidate: candidate, HintLevel: level, HiddenAnswer: hiddenAnswer(kp, rubrics),
		SourceExcerpt: sourceExcerpt(chunks, kp.ChunkID), SourceLocator: locatorFor(kp, chunks),
		Keywords: keywordsFor(kp),
	}
	outcome, err := t.enforce(ctx, checkIn, ac.Messages, hintLevelInstruction(level))
	if err != nil {
		return HintResult{}, err
	}
	plugins := []string{"context", "llm", "guardrail"}
	if outcome.Action != guardrail.ActionPass {
		plugins = append(plugins, "guardrail_rewrite")
		if err := t.appendEvent(req.SessionID, kp.ID, "guardrail_rewrite", map[string]any{
			"level": level, "action": outcome.Action,
			"initial_violations": outcome.Trace.InitialViolations, "final_violations": outcome.Trace.FinalViolations,
		}); err != nil {
			return HintResult{}, err
		}
	}
	if err := t.appendEvent(req.SessionID, kp.ID, "hint", map[string]any{
		"level": level, "action": outcome.Action, "content": outcome.Content,
	}); err != nil {
		return HintResult{}, err
	}
	trace := traceOf("hint", plugins, ac, start)
	trace.Guard = &outcome.Trace
	return HintResult{Level: level, Content: outcome.Content, Action: outcome.Action, Trace: trace}, nil
}

// SubmitAnswer 以隐藏 Rubric 评估作答，并执行严格掌握状态机与盲区生命周期。
func (t *Tutor) SubmitAnswer(ctx context.Context, req SubmitAnswerRequest) (AnswerResult, error) {
	start := time.Now()
	if strings.TrimSpace(req.KPID) == "" {
		return AnswerResult{}, errors.New("缺少知识点 ID")
	}
	kp, chunks, weak, err := t.loadContext(req.KPID)
	if err != nil {
		return AnswerResult{}, err
	}
	rubrics, err := t.cfg.Store.ListRubricItems(kp.ID)
	if err != nil {
		return AnswerResult{}, err
	}
	if len(rubrics) == 0 {
		return AnswerResult{}, fmt.Errorf("知识点 %q 未配置评分细则，无法评估", kp.ID)
	}
	var rb strings.Builder
	for _, r := range rubrics {
		flag := ""
		if r.MustHit {
			flag = " [必答]"
		}
		fmt.Fprintf(&rb, "- seq=%d%s: %s\n", r.Seq, flag, r.Criterion)
	}
	userTurn := fmt.Sprintf("请依据评分细则逐条判断学习者回答是否命中，只输出 JSON 对象：{\"items\":[{\"seq\":1,\"criterion\":\"...\",\"status\":\"hit|partial|miss|not_asked\",\"hit\":true,\"credit\":1.0,\"not_asked\":false,\"evidence\":\"...\"}],\"feedback\":\"...\"}。\n评分原则：\n1. 语义等价优先：判断学习者是否理解并表达出核心意思——大白话转述、简洁要点、教材原话只要语义准确均判 status=\"hit\", hit=true, credit=1.0。\n2. 不扣题干已知前提与页码分：题干已经写出的年份/名称/背景，学习者不必重复；绝不因未写页码、出处或「待核实」扣分。\n3. 部分命中如实给分：答对核心意思但漏掉次要细节给 status=\"partial\", hit=false, credit=0.5；概念错、答非所问、空话套话或未答给 status=\"miss\", hit=false, credit=0.0，绝不放水。\n4. 严格对照历史考题防冤枉：结合对话历史中实际给出的考察题与评分细则逐条判定；若某条 Rubric 在原题中根本未被问到，标 status=\"not_asked\", not_asked=true 并在 evidence 中说明（严禁滥用 not_asked 跳过实际已问的条目）。\n5. 防泄题铁律：若学习者未通过，feedback 严禁直接写出标准答案全文（如具体人名、年份结论、完整标准答案），只允许指出缺了哪 1–2 个思考方向，以及可由 AI 主动提示应回看原文哪一页或哪一段。\n6. LearnLM 温暖人话反馈：用 2–3 句自然人话写 feedback——先具体肯定答对的部分；未通过时点出还缺哪 1–2 个思考方向（严禁泄题）；最后用一句自然温和的引导收尾。禁止写「结论：…依据：…下一步（一个动作）：…」等官僚八股模板。\n评分细则：\n%s\n学习者回答：%s",
		rb.String(), strings.TrimSpace(req.Answer))
	ac, err := t.assembleKP(kp, chunks, weak, req.History, userTurn, kp.Title+" "+req.Answer,
		"你是客观评分员，也是一名语义优先、公平防放水又温暖具体的一对一评分导师（Quizlet Smart Grading / ASAG 风格）。只依据评分细则逐条判定，严格输出 JSON。评分原则：1）语义等价优先：只要学习者理解并表达出核心意思，大白话转述、简洁要点、教材原话均判 status=\"hit\", hit=true, credit=1.0。2）不扣题干已知前提与页码分：题干已写出的年份/名称/背景不必重复，绝不因未写页码、出处或「待核实」扣分。3）部分命中如实给分：答对核心意思但漏掉次要细节给 status=\"partial\", hit=false, credit=0.5；答错、答非所问、空话套话或未答给 status=\"miss\", hit=false, credit=0.0，绝不放水。4）严格对照历史考题防冤枉：若某条 Rubric 在原题中根本未被问到，标 status=\"not_asked\", not_asked=true 并在 evidence 中说明，严禁滥用 not_asked 跳过实际已问条目。5）防泄题铁律：未通过时 feedback 严禁写出标准答案全文，只点出欠缺的思考方向。6）feedback 用 2–3 句温暖具体的人话：先肯定答对的部分，再指出还缺哪 1–2 个思考方向，最后自然引导收尾；禁止「结论：…依据：…下一步（一个动作）：…」八股模板。")
	if err != nil {
		return AnswerResult{}, err
	}
	raw, err := t.chat(ctx, ac.Messages, 0.0, true)
	if err != nil {
		return AnswerResult{}, fmt.Errorf("评分模型调用失败: %w", err)
	}
	verdict, err := guardrail.EvaluateRubric(rubrics, raw, t.cfg.PassThreshold)
	if err != nil {
		return AnswerResult{}, fmt.Errorf("解析评分结果失败: %w", err)
	}
	outcome := DecideMastery(verdict, req.HintLevelUsed, false)
	weaknessID, resolved, synced, err := t.applyOutcome(kp, outcome, req.SessionID, req.HintLevelUsed, false)
	if err != nil {
		return AnswerResult{}, err
	}
	if err := t.appendEvent(req.SessionID, kp.ID, "grade", map[string]any{
		"verdict": verdict, "outcome": outcome, "weakness_id": weaknessID, "resolved_count": resolved,
	}); err != nil {
		return AnswerResult{}, err
	}
	trace := traceOf("grade", []string{"context", "llm", "guardrail", "memory"}, ac, start)
	trace.Verdict = &verdict
	return AnswerResult{Verdict: verdict, Outcome: outcome, WeaknessID: weaknessID, ResolvedCount: resolved, SyncedDocs: synced, Trace: trace}, nil
}

// GiveUp 按硬规矩锁定为 weakness 并记入活跃盲区，同时返回简明参考解析。
func (t *Tutor) GiveUp(ctx context.Context, sessionID, kpID string) (GiveUpResult, error) {
	start := time.Now()
	if strings.TrimSpace(kpID) == "" {
		return GiveUpResult{}, errors.New("缺少知识点 ID")
	}
	kp, chunks, weak, err := t.loadContext(kpID)
	if err != nil {
		return GiveUpResult{}, err
	}
	rubrics, err := t.cfg.Store.ListRubricItems(kp.ID)
	if err != nil {
		return GiveUpResult{}, err
	}
	outcome := DecideMastery(guardrail.GradeVerdict{}, 0, true)
	weaknessID, _, synced, err := t.applyOutcome(kp, outcome, sessionID, 0, true)
	if err != nil {
		return GiveUpResult{}, err
	}
	explanation := ""
	var ac hctx.AssembledContext
	if got, err := t.assembleKP(kp, chunks, weak, nil,
		fmt.Sprintf("学习者选择放弃知识点「%s」，请给出简明参考解析。", kp.Title), kp.Title,
		"你是答疑导师。给出简明、准确、紧扣原文的参考解析。"); err == nil {
		ac = got
		if content, err := t.chat(ctx, ac.Messages, 0.2, false); err == nil {
			explanation = content
		}
	}
	if explanation == "" {
		explanation = fallbackExplanation(kp, rubrics, locatorFor(kp, chunks))
	}
	if err := t.appendEvent(sessionID, kp.ID, "give_up", map[string]any{
		"explanation": explanation, "weakness_id": weaknessID,
	}); err != nil {
		return GiveUpResult{}, err
	}
	return GiveUpResult{
		Explanation: explanation, Outcome: outcome, WeaknessID: weaknessID, SyncedDocs: synced,
		Trace: traceOf("give_up", []string{"context", "llm", "guardrail", "memory"}, ac, start),
	}, nil
}

func fallbackExplanation(kp memory.KnowledgePoint, rubrics []memory.RubricItem, locator string) string {
	var b strings.Builder
	b.WriteString("参考解析：")
	if s := strings.TrimSpace(kp.Summary); s != "" {
		b.WriteString("\n" + s)
	} else {
		b.WriteString("\n" + kp.Title)
	}
	if len(rubrics) > 0 {
		b.WriteString("\n要点：")
		for _, r := range rubrics {
			if c := strings.TrimSpace(r.Criterion); c != "" {
				b.WriteString("\n- " + c)
			}
		}
	}
	if locator != "" {
		b.WriteString("\n原文定位：" + locator)
	}
	return b.String()
}

// FreeAsk 对原文选中片段做自由追问，并经过 Level 0 防泄护栏保护。
func (t *Tutor) FreeAsk(ctx context.Context, req FreeAskRequest) (FreeAskResult, error) {
	start := time.Now()
	query := strings.TrimSpace(req.Question)
	if query == "" {
		return FreeAskResult{}, errors.New("自由追问问题不能为空")
	}
	var chunks []memory.Chunk
	if strings.TrimSpace(req.SourceID) != "" {
		var err error
		if chunks, err = t.cfg.Store.ListChunks(req.SourceID); err != nil {
			return FreeAskResult{}, err
		}
	}
	ac, err := t.assemble(hctx.AssembleInput{
		SystemDirectives: t.directives("你是自由追问导师。针对学习者选中的原文片段做引导式讲解，先追问/拆解一步，不直接抛出完整答案或完整代码。"),
		Query:            query, Chunks: chunks, History: req.History,
		CurrentUserTurn: hctx.Turn{Role: llm.RoleUser, Content: "原文片段：\n" + strings.TrimSpace(req.Excerpt) + "\n\n学习者追问：" + query},
	})
	if err != nil {
		return FreeAskResult{}, err
	}
	candidate, err := t.chat(ctx, ac.Messages, 0.3, false)
	if err != nil {
		return FreeAskResult{}, fmt.Errorf("自由追问模型调用失败: %w", err)
	}
	if candidate == "" {
		return FreeAskResult{}, errors.New("模型返回的回答为空")
	}
	checkIn := guardrail.HintCheckInput{Candidate: candidate, HintLevel: 0, SourceExcerpt: req.Excerpt}
	outcome, err := t.enforce(ctx, checkIn, ac.Messages, "保持引导式、单步聚焦的回答，不直接给出完整答案或完整代码。")
	if err != nil {
		return FreeAskResult{}, err
	}
	plugins := []string{"context", "llm", "guardrail"}
	if outcome.Action != guardrail.ActionPass {
		plugins = append(plugins, "guardrail_rewrite")
	}
	if err := t.appendEvent(req.SessionID, "", "free_ask", map[string]any{
		"source_id": req.SourceID, "action": outcome.Action, "excerpt": req.Excerpt, "question": req.Question,
	}); err != nil {
		return FreeAskResult{}, err
	}
	trace := traceOf("free_ask", plugins, ac, start)
	trace.Guard = &outcome.Trace
	return FreeAskResult{Reply: outcome.Content, Action: outcome.Action, Trace: trace}, nil
}

// SaveFreeAskWeakness 将自由追问中发现的盲区一键收进记忆库并同步 Markdown。
func (t *Tutor) SaveFreeAskWeakness(ctx context.Context, req SaveFreeAskWeaknessRequest) (SaveFreeAskWeaknessResult, error) {
	subject := strings.TrimSpace(req.Subject)
	if subject == "" && strings.TrimSpace(req.SessionID) != "" {
		if sess, err := t.cfg.Store.GetSession(req.SessionID); err == nil {
			subject = strings.TrimSpace(sess.Subject)
		}
	}
	if subject == "" {
		subject = knowledge.DefaultSubject
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Excerpt)
		if r := []rune(title); len(r) > 24 {
			title = string(r[:24]) + "…"
		}
	}
	if title == "" {
		title = "自由追问盲区"
	}
	sourceID := strings.TrimSpace(req.SourceID)
	if sourceID == "" {
		src, err := t.cfg.Store.SaveSource(memory.Source{Title: "自由追问", SourceType: "free_ask", Subject: subject})
		if err != nil {
			return SaveFreeAskWeaknessResult{}, err
		}
		sourceID = src.ID
	} else if _, err := t.cfg.Store.GetSource(sourceID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return SaveFreeAskWeaknessResult{}, err
		}
		if _, err := t.cfg.Store.SaveSource(memory.Source{ID: sourceID, Title: title, SourceType: "free_ask", Subject: subject}); err != nil {
			return SaveFreeAskWeaknessResult{}, err
		}
	}
	summary := strings.TrimSpace(req.Note)
	if summary == "" {
		summary = strings.TrimSpace(req.Excerpt)
	}
	kp, err := t.cfg.Store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: sourceID, Subject: subject, Title: title, Summary: summary,
		SourceLocator: strings.TrimSpace(req.Excerpt), Status: memory.StatusWeakness, Enabled: true,
	})
	if err != nil {
		return SaveFreeAskWeaknessResult{}, err
	}
	if err := t.cfg.Store.ReplaceRubricItems(kp.ID, []memory.RubricItem{
		{Seq: 1, Criterion: fmt.Sprintf("准确解释「%s」的核心概念或原因", title), Weight: 1.0, MustHit: true},
		{Seq: 2, Criterion: "结合原文片段或备注说明关键细节或应用", Weight: 1.0, MustHit: false},
	}); err != nil {
		return SaveFreeAskWeaknessResult{}, err
	}
	w, err := t.cfg.Store.RecordWeakness(memory.Weakness{
		KPID: kp.ID, SessionID: req.SessionID, SourceID: sourceID, Subject: subject,
		Title: title, Reason: "free_ask", Notes: req.Note,
	})
	if err != nil {
		return SaveFreeAskWeaknessResult{}, err
	}
	doc, err := t.syncSessionDoc(req.SessionID)
	if err != nil {
		return SaveFreeAskWeaknessResult{}, err
	}
	if err := t.appendEvent(req.SessionID, kp.ID, "free_ask_weakness", map[string]any{
		"weakness_id": w.ID, "source_id": sourceID, "title": title,
	}); err != nil {
		return SaveFreeAskWeaknessResult{}, err
	}
	return SaveFreeAskWeaknessResult{KP: kp, Weakness: w, SyncedDoc: doc}, nil
}

// StartWeaknessRetest 按盲区记录一键单开专项复测会话。
func (t *Tutor) StartWeaknessRetest(ctx context.Context, weaknessID string) (memory.Session, error) {
	w, err := t.cfg.Store.GetWeakness(weaknessID)
	if err != nil {
		return memory.Session{}, err
	}
	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = "盲区"
	}
	sess, err := t.cfg.Store.CreateSession(memory.Session{
		Mode: memory.SessionWeaknessRetest, Subject: w.Subject, SourceID: w.SourceID,
		TargetKPID: w.KPID, Title: "专项复测：" + title, Status: memory.SessionActive,
	})
	if err != nil {
		return memory.Session{}, err
	}
	if err := t.appendEvent(sess.ID, w.KPID, "weakness_retest", map[string]any{"weakness_id": weaknessID}); err != nil {
		return memory.Session{}, err
	}
	return sess, nil
}

// ManualSetStatus 允许人工改判为 manual_mastered 或 manual_weakness，并留痕。
func (t *Tutor) ManualSetStatus(ctx context.Context, kpID string, status memory.MasteryStatus, reason string) error {
	if status != memory.StatusManualMastered && status != memory.StatusManualWeakness {
		return fmt.Errorf("人工改判仅支持 manual_mastered 或 manual_weakness，收到: %q", status)
	}
	if err := t.cfg.Store.UpdateKnowledgePointStatus(kpID, status, true, reason); err != nil {
		return err
	}
	if status == memory.StatusManualMastered {
		active, err := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{KPID: kpID, Status: memory.WeaknessActive})
		if err != nil {
			return err
		}
		sids := map[string]bool{}
		for _, w := range active {
			if strings.TrimSpace(w.SessionID) != "" {
				sids[w.SessionID] = true
			}
		}
		if _, err := t.cfg.Store.ResolveActiveWeaknessesByKP(kpID, ""); err != nil {
			return err
		}
		for sid := range sids {
			if _, err := t.syncSessionDoc(sid); err != nil {
				return err
			}
		}
	}
	return t.appendEvent("", kpID, "manual_status", map[string]any{"status": status, "reason": reason})
}
