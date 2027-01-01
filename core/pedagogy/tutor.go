package pedagogy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const singleStepDiscipline = "你是一名严格遵守「单步聚焦追问纪律」的学习教练：每次只推进一个最小认知步骤，只问一个聚焦问题或只给一级提示，绝不一口气讲透答案、绝不直接给出完整答案或完整代码。所有提问与提示必须紧扣提供的原文内容。"

// freeAskSystemPrompt 是自由追问·理论精讲模式专用系统提示：不套用单步防泄题纪律，
// 允许透彻讲解前置/延伸知识并给出完整代码示例，同时用 3 级软约束防套答案、防闲聊污染。
const freeAskSystemPrompt = "你是一名专业、耐心、亲切的一对一学科辅导老师，当前处于「自由追问·理论精讲」模式。学习者可以围绕导入资料反复追问编程函数、数学推导或概念原理，请完整、准确、透彻地讲解。\n" +
	"软约束（按以下优先级把握）：\n" +
	"1. 前置/延伸知识（与当前资料或同领域相关）：完整透彻讲透，可按需给出完整代码示例、公式推导与分步演算，不要藏着掖着。\n" +
	"2. 原文忠实与联网核实：以提供的原文切片为主要依据；若有联网参考依据，请结合原文核实前置知识/API/事实，与原文一致则相互印证，若有差异须如实说明。\n" +
	"3. 防绕过当前活跃考题：若学习者几乎把正在作答的原考题直接粘贴进来索要标准答案，请温和提示：「这是你正在闯关的考题，若想直接看参考答案请点『放弃看答案』；如果想先搞懂背后概念，我可以先拆解原理」，不要直接给出该考题的标准答案。\n" +
	"4. 偏题处理：若问题与当前资料及所学领域完全无关（如生活闲聊、写请假条等），请以 `[偏题提示]` 开头，用 1–2 句礼貌简短回应，不要展开长篇回答。"

const offTopicPrefix = "[偏题提示]"

const noSearchNote = "\n\n本次没有联网搜索，无法核实最新信息。"

// stripOffTopicPrefix 剥离模型按约定输出的 [偏题提示] 前缀（兼容冒号/空格变体）。
func stripOffTopicPrefix(reply string) (string, bool) {
	trimmed := strings.TrimSpace(reply)
	prefix := ""
	switch {
	case strings.HasPrefix(trimmed, offTopicPrefix):
		prefix = offTopicPrefix
	case strings.HasPrefix(trimmed, "【偏题提示】"):
		prefix = "【偏题提示】"
	default:
		return reply, false
	}
	rest := strings.TrimPrefix(trimmed, prefix)
	rest = strings.TrimLeft(rest, " \t\r\n：:")
	return strings.TrimSpace(rest), true
}

// Tutor 编排出题、分级提示、客观评分、放弃、自由追问与盲区生命周期。
type Tutor struct {
	cfg       TutorConfig
	assembler *hctx.Assembler
	guard     *guardrail.Guard
	distillMu sync.Mutex
	compactMu sync.Mutex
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
	if cfg.Now == nil {
		cfg.Now = time.Now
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
	path, err := t.cfg.Store.SyncSessionWeaknessDocWithTemplate(t.cfg.NotesDir, sessionID, t.cfg.WeaknessNoteTemplate)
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

// ---------- 出题 JSON 解析与流式题目提取 ----------

type questionStreamState int

const (
	qStreamDetect questionStreamState = iota
	qStreamSeekBrace
	qStreamObject
	qStreamQuestionValue
	qStreamDone
	qStreamPlain
)

// questionStreamFilter 在流式输出 JSON 题目时，实时提取顶层 "question" 字段的干净文本：
// 纯文本旧格式（非 '{' 或 '`' 开头）直接透传；JSON 模式绝不向 UI 闪烁花括号或 check_items 答案。
type questionStreamFilter struct {
	emit  llm.StreamCallback
	state questionStreamState

	bufDeltas []string // 检测模式下的原始 delta 暂存（纯文本回退时逐条透传）

	depth               int
	awaitingKey         bool
	inString            bool
	escaped             bool
	currentIsKey        bool
	token               []byte
	expectQuestionValue bool

	inUnicode            bool
	unicodeHex           []byte
	pendingHighSurrogate rune

	out []byte
}

func newQuestionStreamFilter(emit llm.StreamCallback) *questionStreamFilter {
	return &questionStreamFilter{emit: emit, state: qStreamDetect}
}

func (f *questionStreamFilter) flushOut(force bool) error {
	if len(f.out) == 0 {
		return nil
	}
	i := 0
	for i < len(f.out) {
		if !force && !utf8.FullRune(f.out[i:]) {
			break
		}
		_, size := utf8.DecodeRune(f.out[i:])
		if size <= 0 {
			break
		}
		i += size
	}
	if i == 0 {
		return nil
	}
	delta := string(f.out[:i])
	n := copy(f.out, f.out[i:])
	f.out = f.out[:n]
	return f.emit(llm.StreamChunk{Delta: delta})
}

func hexDigitValue(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	}
	return 0, false
}

func (f *questionStreamFilter) appendRune(r rune) {
	f.out = append(f.out, string(r)...)
}

func (f *questionStreamFilter) flushPendingSurrogate() {
	if f.pendingHighSurrogate != 0 {
		f.appendRune(utf8.RuneError)
		f.pendingHighSurrogate = 0
	}
}

func (f *questionStreamFilter) onChunk(chunk llm.StreamChunk) error {
	if chunk.Delta == "" {
		if f.state == qStreamQuestionValue {
			if err := f.flushOut(true); err != nil {
				return err
			}
		}
		return f.emit(chunk)
	}
	data := []byte(chunk.Delta)
	switch f.state {
	case qStreamDetect:
		f.bufDeltas = append(f.bufDeltas, chunk.Delta)
		joined := strings.Join(f.bufDeltas, "")
		idx := -1
		for i := 0; i < len(joined); i++ {
			if joined[i] != ' ' && joined[i] != '\t' && joined[i] != '\n' && joined[i] != '\r' {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil
		}
		if joined[idx] == '{' || joined[idx] == '`' {
			f.state = qStreamSeekBrace
			deltas := f.bufDeltas
			f.bufDeltas = nil
			if err := f.process([]byte(strings.Join(deltas, ""))); err != nil {
				return err
			}
			return f.flushOut(f.state == qStreamDone)
		}
		f.state = qStreamPlain
		deltas := f.bufDeltas
		f.bufDeltas = nil
		for _, d := range deltas {
			if err := f.emit(llm.StreamChunk{Delta: d}); err != nil {
				return err
			}
		}
		return nil
	case qStreamPlain:
		return f.emit(chunk)
	default:
		if err := f.process(data); err != nil {
			return err
		}
		return f.flushOut(f.state == qStreamDone)
	}
}

func (f *questionStreamFilter) process(data []byte) error {
	for _, c := range data {
		switch f.state {
		case qStreamSeekBrace:
			if c == '{' {
				f.state = qStreamObject
				f.depth = 1
				f.awaitingKey = true
			}
		case qStreamObject:
			f.processObjectByte(c)
		case qStreamQuestionValue:
			f.processQuestionByte(c)
		case qStreamDone:
			return nil
		}
	}
	return nil
}

func (f *questionStreamFilter) processObjectByte(c byte) {
	if f.inString {
		if f.escaped {
			f.escaped = false
			if f.currentIsKey {
				switch c {
				case 'n':
					f.token = append(f.token, '\n')
				case 't':
					f.token = append(f.token, '\t')
				case 'r':
					f.token = append(f.token, '\r')
				default:
					f.token = append(f.token, c)
				}
			}
			return
		}
		if c == '\\' {
			f.escaped = true
			return
		}
		if c == '"' {
			f.inString = false
			if f.currentIsKey {
				key := string(f.token)
				f.currentIsKey = false
				f.awaitingKey = false
				if f.depth == 1 && key == "question" {
					f.expectQuestionValue = true
				}
			}
			return
		}
		if f.currentIsKey {
			f.token = append(f.token, c)
		}
		return
	}
	switch c {
	case ' ', '\t', '\n', '\r':
		return
	case '"':
		if f.depth == 1 && f.expectQuestionValue {
			f.expectQuestionValue = false
			f.state = qStreamQuestionValue
			f.escaped = false
			f.inUnicode = false
			f.pendingHighSurrogate = 0
			return
		}
		f.inString = true
		f.escaped = false
		f.token = f.token[:0]
		f.currentIsKey = f.awaitingKey && f.depth == 1
		return
	case '{', '[':
		f.depth++
		if f.depth > 1 {
			f.expectQuestionValue = false
		}
	case '}', ']':
		f.depth--
		if f.depth <= 0 {
			f.state = qStreamDone
		}
	case ',':
		if f.depth == 1 {
			f.awaitingKey = true
		}
		if f.expectQuestionValue {
			f.expectQuestionValue = false
		}
	case ':':
		// 保留 expectQuestionValue，等待值字符串起始引号。
	default:
		if f.expectQuestionValue {
			f.expectQuestionValue = false
		}
	}
}

func (f *questionStreamFilter) processQuestionByte(c byte) {
	if f.inUnicode {
		if v, ok := hexDigitValue(c); ok {
			f.unicodeHex = append(f.unicodeHex, byte(v))
			if len(f.unicodeHex) == 4 {
				code := rune(f.unicodeHex[0])<<12 | rune(f.unicodeHex[1])<<8 | rune(f.unicodeHex[2])<<4 | rune(f.unicodeHex[3])
				f.unicodeHex = f.unicodeHex[:0]
				f.inUnicode = false
				switch {
				case code >= 0xD800 && code <= 0xDBFF:
					f.flushPendingSurrogate()
					f.pendingHighSurrogate = code
				case code >= 0xDC00 && code <= 0xDFFF:
					if f.pendingHighSurrogate != 0 {
						r := 0x10000 + ((f.pendingHighSurrogate - 0xD800) << 10) + (code - 0xDC00)
						f.pendingHighSurrogate = 0
						f.appendRune(r)
					} else {
						f.appendRune(utf8.RuneError)
					}
				default:
					f.flushPendingSurrogate()
					f.appendRune(code)
				}
			}
		} else {
			// 非法十六进制：回退输出替换符并结束转义。
			f.inUnicode = false
			f.unicodeHex = f.unicodeHex[:0]
			f.flushPendingSurrogate()
			f.appendRune(utf8.RuneError)
		}
		return
	}
	if f.escaped {
		f.escaped = false
		switch c {
		case '"':
			f.appendRune('"')
		case '\\':
			f.appendRune('\\')
		case '/':
			f.appendRune('/')
		case 'b':
			f.appendRune('\b')
		case 'f':
			f.appendRune('\f')
		case 'n':
			f.appendRune('\n')
		case 'r':
			f.appendRune('\r')
		case 't':
			f.appendRune('\t')
		case 'u':
			f.inUnicode = true
			f.unicodeHex = f.unicodeHex[:0]
		default:
			f.flushPendingSurrogate()
			f.appendRune(rune(c))
		}
		return
	}
	switch c {
	case '\\':
		f.escaped = true
	case '"':
		f.flushPendingSurrogate()
		f.state = qStreamDone
	default:
		f.flushPendingSurrogate()
		f.out = append(f.out, c)
	}
}

type generatedQuestionPayload struct {
	QuestionType string              `json:"question_type"`
	Question     string              `json:"question"`
	CheckItems   []QuestionCheckItem `json:"check_items"`
}

// extractFirstJSONObject 从模型输出中提取首个 JSON 对象，兼容 markdown 代码块与前后说明文字。
func extractFirstJSONObject(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("模型输出为空")
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", errors.New("未找到 JSON 对象")
	}
	depth := 0
	inStr := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}
	return "", errors.New("JSON 对象未闭合")
}

func normalizeCheckItems(items []QuestionCheckItem) []QuestionCheckItem {
	out := make([]QuestionCheckItem, 0, len(items))
	for _, it := range items {
		ask := strings.TrimSpace(it.Ask)
		exp := strings.TrimSpace(it.Expected)
		if ask == "" && exp == "" {
			continue
		}
		if ask == "" {
			ask = "要点"
		}
		out = append(out, QuestionCheckItem{
			Seq:      len(out) + 1,
			Ask:      ask,
			Expected: exp,
			MustHit:  it.MustHit,
		})
		if len(out) >= 5 {
			break
		}
	}
	if len(out) > 0 {
		hasMust := false
		for _, it := range out {
			if it.MustHit {
				hasMust = true
				break
			}
		}
		if !hasMust {
			out[0].MustHit = true
		}
	}
	return out
}

// parseGeneratedQuestion 解析出题模型返回的 JSON；解析失败或 question 为空时平滑回退为原始纯文本。
func parseGeneratedQuestion(raw string) (qType, question string, items []QuestionCheckItem) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	jsonText, err := extractFirstJSONObject(trimmed)
	if err != nil {
		return "", trimmed, nil
	}
	var payload generatedQuestionPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return "", trimmed, nil
	}
	q := strings.TrimSpace(payload.Question)
	if q == "" {
		return "", trimmed, nil
	}
	t := strings.ToLower(strings.TrimSpace(payload.QuestionType))
	if t != "recall" && t != "concept" {
		t = "concept"
	}
	return t, q, normalizeCheckItems(payload.CheckItems)
}

func questionGuardInput(qType, question string, items []QuestionCheckItem) guardrail.QuestionCheckInput {
	specs := make([]guardrail.QuestionItemSpec, 0, len(items))
	for _, it := range items {
		specs = append(specs, guardrail.QuestionItemSpec{
			Seq: it.Seq, Ask: it.Ask, Expected: it.Expected, MustHit: it.MustHit,
		})
	}
	return guardrail.QuestionCheckInput{Question: question, QuestionType: qType, CheckItems: specs}
}

func buildQuestionRewritePrompt(violations []guardrail.Violation) string {
	var b strings.Builder
	b.WriteString("上一次生成的题目未通过题目质量护栏，请按以下违规原因重写为合规的单个 JSON 对象，不要输出任何额外解释：\n违规项：\n")
	for _, v := range violations {
		fmt.Fprintf(&b, "- [%s] %s\n", v.Rule, v.Detail)
	}
	b.WriteString("重写硬规则：\n" +
		"1. 只输出 JSON：{\"question_type\":\"recall|concept\",\"question\":\"...\",\"check_items\":[{\"seq\":1,\"ask\":\"公开维度名（不含答案）\",\"expected\":\"隐藏参考答案\",\"must_hit\":true}]}。\n" +
		"2. 仅当答案是 2–10 字简短专有名词/术语/人名/地点/年份/数值时用 recall 填空；每句保留完整语境，只在关键短词处挖 1–2 个带类型提示的短空（如「（ ？ ，测试名称）」「（ ？ ，学院名称）」），严禁悬空整句挖空（如「1956 年，（ ？ ）。」）或把长句目的/原因塞进填空槽，空白槽位数必须与 check_items 严格一一对应。\n" +
		"3. 目的、原因、原理、机制、事件经过、对比差异等长答案一律用 concept 干净编号短答（1–2 个清晰小问，如「1. 1950 年图灵测试的核心目的是什么？\n2. 1956 年达特茅斯会议为什么被视为人工智能诞生的标志？」）。\n" +
		"4. ask 公开维度名绝不泄露 expected 答案；check_items 最多 4 条；严禁 AI 规范串台词（标注页码/出处、待核实、作答要求、【简答题】等）与 ASCII 下划线 ___。")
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
	// 同一会话同一考点已有活跃盲区时复用其 ID，避免补答等场景重复插入盲区行。
	if strings.TrimSpace(sessionID) != "" {
		existing, err := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{
			SessionID: sessionID, KPID: kp.ID, Status: memory.WeaknessActive,
		})
		if err != nil {
			return "", 0, nil, err
		}
		if len(existing) > 0 {
			path, err := t.syncSessionDoc(sessionID)
			if err != nil {
				return "", 0, nil, err
			}
			if path != "" {
				synced = append(synced, path)
			}
			return existing[0].ID, 0, synced, nil
		}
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
	userTurn := fmt.Sprintf("请针对知识点「%s」设计 1 道与题干严格 1 对 1 锁定的原子考察题。", kp.Title)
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
		"题型自动匹配与输出格式（必须严格遵守）：\n" +
		"只输出一个 JSON 对象，不要输出任何额外解释：\n" +
		`{"question_type":"recall|concept","question":"...","check_items":[{"seq":1,"ask":"公开维度名（不含答案）","expected":"隐藏参考答案","must_hit":true}]}` + "\n" +
		"1. 记忆/时间线/定义/术语/关键事件类 → question_type=\"recall\"：直接上题、零废话开场，给出 1–2 条编号填空快问，用「（ ？ ）」标出 2–4 个清晰槽位；question 里有几个「（ ？ ）」，check_items 就必须严格一一对应这几个槽位。\n" +
		"2. 原理/机制/算法/对比类 → question_type=\"concept\"：直接发问，用 1–2 句干净直问列出 1–3 个明确原子子点；check_items 严格一一对应这些子点。\n" +
		"3. 100% 所问即所判：每条 check_item 必须严格 1 对 1 对应 question 中明确提问或挖空的原子点；严禁在 check_items 里偷塞题干没问到的点（题干没问举办地，就绝不能出现举办地条目）。\n" +
		"4. ask 是公开考察维度名，绝不含答案；expected 是隐藏参考答案。严禁在 ask 里泄露答案，严禁编造原文切片未提及的事实。\n" +
		"5. 严禁任何废话开场（如「咱们把目光放到…」）、公文模板（「【简答题】」「作答要求 1/2/3」）、ASCII 下划线 ___。\n" +
		"出题质量标准（教育测量学 ETS/Haladyna + SuperMemo 20 Rules + Anki Cloze 硬规则）：\n" +
		"1. 仅当考点核心是简短专有名词/术语/人名/地点/年份/数值（每空答案 2–10 字）时，才用 question_type=\"recall\" 编号填空；每条填空句必须保留完整语境，只在关键短词处挖 1–2 个带类型提示的短空（如「（ ？ ，测试名称）」「（ ？ ，学院名称）」），绝不允许整句挖空或把长段目的/原因塞进填空！\n" +
		"2. 凡是涉及目的、原因、原理、机制、事件经过、对比差异（答案通常超过 10 字），一律优先使用 question_type=\"concept\" 干净利落的编号短答题（直接问 1–2 个清晰小问，如「1. 1950 年图灵测试的核心目的是什么？\n2. 1956 年达特茅斯会议为什么被视为人工智能诞生的标志？」）。\n" +
		"3. 严禁把「短词填空」和「整句留白」混成「1956 年，（ ？ ）。」这种残缺句；每条 check_items 最多 4 条。\n" +
		"反例（禁止）：\n" +
		"- 反例 1：`1956 年，（ ？ ）。`（悬空整句挖空，只剩 5 字残缺年代，学习者无法判断要填什么）\n" +
		"- 反例 2：`该测试的目的是判断（ ？ ）。`（把长句目的/解释硬塞进填空槽）\n" +
		"正例 1（短词填空，带类型提示 + 完整语境）：\n" +
		"`1. 1956 年，人工智能诞生标志性的研讨会举办于（ ？ ，学院名称）。\n2. 1950 年，图灵提出了用于判断机器智能的（ ？ ，测试名称）。`\n" +
		"对应 check_items：{\"seq\":1,\"ask\":\"研讨会举办地\",\"expected\":\"达特茅斯学院\",\"must_hit\":true} 与 {\"seq\":2,\"ask\":\"测试名称\",\"expected\":\"图灵测试\",\"must_hit\":true}。\n" +
		"正例 2（两个清晰编号短答）：\n" +
		"`1. 1950 年图灵测试的核心目的是什么？\n2. 1956 年达特茅斯会议为什么被视为人工智能诞生的标志？`\n" +
		"对应 question_type=\"concept\"，check_items 逐条对应这两个小问。"
	ac, err := t.assembleKP(kp, chunks, weak, nil, userTurn, kp.Title,
		"你是出题导师。你是一名专业、亲切、直切重点的一对一学科老师。根据知识点类型自动选择题型（recall 编号填空快问 / concept 聚焦短答），只输出 JSON 对象：{\"question_type\":\"recall|concept\",\"question\":\"...\",\"check_items\":[{\"seq\":1,\"ask\":\"公开维度名（不含答案）\",\"expected\":\"隐藏参考答案\",\"must_hit\":true}]}。check_items 必须与题干明确提问或挖空的原子点严格 1 对 1 对应，严禁塞入题干没问到的点，ask 绝不泄露答案，严禁编造原文切片未提及的事实。严禁任何废话开场（「咱们把目光放到…」）、公文模板（「【简答题】」「作答要求 1/2/3」）、ASCII 下划线 ___，严禁把 AI 自身规范（标注页码/出处、标注待核实、禁止推测）转嫁给学习者，严禁叫学生翻第几页照抄。题型硬规则：填空仅限 2–10 字短词并保留完整语境与类型提示（如「（ ？ ，学院名称）」），严禁悬空整句挖空（如「1956 年，（ ？ ）。」）；目的/原因/机制/事件经过等长答案必须用 concept 编号短答（1–2 个清晰小问）；check_items 最多 4 条。")
	if err != nil {
		return AskQuestionResult{}, err
	}
	plugins := []string{"context", "llm"}
	var content string
	jsonFormat := &llm.ResponseFormat{Type: "json_object"}
	if req.OnChunk != nil {
		plugins = append(plugins, "stream")
		temp := 0.3
		filter := newQuestionStreamFilter(req.OnChunk)
		resp, err := t.cfg.Provider.StreamChat(ctx, llm.Request{
			Messages: ac.Messages, Temperature: &temp, ResponseFormat: jsonFormat,
		}, filter.onChunk)
		if err != nil {
			return AskQuestionResult{}, fmt.Errorf("生成考察题失败: %w", err)
		}
		content = resp.Content
	} else if content, err = t.chat(ctx, ac.Messages, 0.3, true); err != nil {
		return AskQuestionResult{}, fmt.Errorf("生成考察题失败: %w", err)
	}
	qType, question, checkItems := parseGeneratedQuestion(content)
	question = sanitizeMarkdownBlanks(strings.TrimSpace(question))
	if question == "" {
		return AskQuestionResult{}, errors.New("模型返回的考察题为空")
	}
	if len(checkItems) > 0 {
		plugins = append(plugins, "question_guard")
		qCheck := guardrail.ValidateQuestion(questionGuardInput(qType, question, checkItems))
		if !qCheck.Allowed {
			rewritePrompt := buildQuestionRewritePrompt(qCheck.Violations)
			rewriteMsgs := make([]llm.Message, 0, len(ac.Messages)+2)
			rewriteMsgs = append(rewriteMsgs, ac.Messages...)
			rewriteMsgs = append(rewriteMsgs, llm.AssistantMessage(content), llm.UserMessage(rewritePrompt))
			if rewrittenRaw, rerr := t.chat(ctx, rewriteMsgs, 0.2, true); rerr == nil {
				rType, rQuestion, rItems := parseGeneratedQuestion(rewrittenRaw)
				rQuestion = sanitizeMarkdownBlanks(strings.TrimSpace(rQuestion))
				if rQuestion != "" {
					rCheck := guardrail.ValidateQuestion(questionGuardInput(rType, rQuestion, rItems))
					if rCheck.Allowed || len(rCheck.Violations) < len(qCheck.Violations) {
						qType, question, checkItems = rType, rQuestion, rItems
						plugins = append(plugins, "question_rewrite")
						if err := t.appendEvent(req.SessionID, kp.ID, "question_rewrite", map[string]any{
							"initial_violations": qCheck.Violations, "final_violations": rCheck.Violations,
							"accepted": true,
						}); err != nil {
							return AskQuestionResult{}, err
						}
					}
				}
			}
		}
	}
	if err := t.appendEvent(req.SessionID, kp.ID, "ask_question", map[string]any{
		"question": question, "question_type": qType, "check_items": checkItems, "chunks": ac.SelectedChunkIDs,
	}); err != nil {
		return AskQuestionResult{}, err
	}
	return AskQuestionResult{
		Question: question, QuestionType: qType, CheckItems: checkItems,
		Trace: traceOf("ask_question", plugins, ac, start),
	}, nil
}

// latestCheckItems 返回会话中某考点最近一次 ask_question 事件锁定的评分键。
func (t *Tutor) latestCheckItems(sessionID, kpID string) []QuestionCheckItem {
	items, err := t.resolveActiveCheckItems(sessionID, kpID, nil)
	if err != nil {
		return nil
	}
	return items
}

// resolveActiveCheckItems 解析本次考题的原子评分键：
// 1) 显式传入的 req.CheckItems；2) 会话最近一条同考点 ask_question 事件的 check_items；3) nil 走静态 Rubric 兜底。
func (t *Tutor) resolveActiveCheckItems(sessionID, kpID string, explicit []QuestionCheckItem) ([]QuestionCheckItem, error) {
	if len(explicit) > 0 {
		return normalizeCheckItems(explicit), nil
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	events, err := t.cfg.Store.ListEvents(sessionID, 0)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.EventType != "ask_question" {
			continue
		}
		if strings.TrimSpace(kpID) != "" && ev.KPID != kpID {
			continue
		}
		var payload struct {
			CheckItems []QuestionCheckItem `json:"check_items"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &payload); err != nil {
			return nil, nil
		}
		return normalizeCheckItems(payload.CheckItems), nil
	}
	return nil, nil
}

// mergeGradedVerdict 将补答首轮已命中项确定性合并回模型评分结果，并重新计算全部汇总字段。
func mergeGradedVerdict(graded []memory.RubricItem, askBySeq map[int]string, modelVerdict guardrail.GradeVerdict, passedSet map[int]bool, threshold float64) guardrail.GradeVerdict {
	if threshold <= 0 {
		threshold = 0.80
	}
	bySeq := map[int]guardrail.RubricItemResult{}
	byCrit := map[string]guardrail.RubricItemResult{}
	for _, r := range modelVerdict.ItemResults {
		if r.Seq != 0 {
			bySeq[r.Seq] = r
		}
		if c := strings.TrimSpace(r.Criterion); c != "" {
			byCrit[c] = r
		}
	}
	out := guardrail.GradeVerdict{
		Feedback:    modelVerdict.Feedback,
		RawJSON:     modelVerdict.RawJSON,
		ItemResults: make([]guardrail.RubricItemResult, 0, len(graded)),
	}
	rawNotAsked := make([]bool, len(graded))
	for i, r := range graded {
		w := r.Weight
		if w <= 0 {
			w = 1.0
		}
		if passedSet[r.Seq] {
			out.ItemResults = append(out.ItemResults, guardrail.RubricItemResult{
				Seq: r.Seq, Criterion: r.Criterion, Ask: askBySeq[r.Seq], Weight: w, MustHit: r.MustHit,
				Hit: true, Credit: 1.0, Evidence: "首轮已命中（自动保留）",
			})
			continue
		}
		res, ok := bySeq[r.Seq]
		if !ok {
			if c := strings.TrimSpace(r.Criterion); c != "" {
				res, ok = byCrit[c]
			}
		}
		if !ok {
			res = guardrail.RubricItemResult{Hit: false, Credit: 0}
		}
		res.Seq = r.Seq
		res.Criterion = r.Criterion
		res.Ask = askBySeq[r.Seq]
		res.Weight = w
		res.MustHit = r.MustHit
		if res.NotAsked {
			rawNotAsked[i] = true
		}
		out.ItemResults = append(out.ItemResults, res)
	}
	effective := 0
	for _, na := range rawNotAsked {
		if !na {
			effective++
		}
	}
	ignoreNotAsked := effective == 0
	if ignoreNotAsked {
		effective = len(graded)
	}
	out.TotalCount = effective
	var totalWeight, earnedWeight float64
	for i := range out.ItemResults {
		res := &out.ItemResults[i]
		if ignoreNotAsked && res.NotAsked {
			res.NotAsked = false
		}
		if res.NotAsked {
			continue
		}
		totalWeight += res.Weight
		earnedWeight += res.Credit * res.Weight
		if res.Hit {
			out.HitCount++
		} else if res.MustHit {
			label := strings.TrimSpace(res.Ask)
			if label == "" {
				label = res.Criterion
			}
			out.MissedMustHit = append(out.MissedMustHit, label)
		}
	}
	if totalWeight > 0 {
		out.Score = earnedWeight / totalWeight
	}
	out.Passed = len(out.MissedMustHit) == 0 && out.Score >= threshold
	return out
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
	hidden := hiddenAnswer(kp, rubrics)
	for _, it := range t.latestCheckItems(req.SessionID, kp.ID) {
		if e := strings.TrimSpace(it.Expected); e != "" {
			hidden += "\n" + e
		}
	}
	checkIn := guardrail.HintCheckInput{
		Candidate: candidate, HintLevel: level, HiddenAnswer: hidden,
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
	checkItems, err := t.resolveActiveCheckItems(req.SessionID, kp.ID, req.CheckItems)
	if err != nil {
		return AnswerResult{}, err
	}
	var graded []memory.RubricItem
	askBySeq := map[int]string{}
	if len(checkItems) > 0 {
		for _, it := range checkItems {
			ask := strings.TrimSpace(it.Ask)
			expected := strings.TrimSpace(it.Expected)
			crit := expected
			switch {
			case ask != "" && expected != "" && ask != expected:
				crit = ask + "｜参考答案：" + expected
			case crit == "":
				crit = ask
			}
			graded = append(graded, memory.RubricItem{
				Seq: it.Seq, Criterion: crit, Weight: 1.0, MustHit: it.MustHit,
			})
			askBySeq[it.Seq] = ask
		}
	} else {
		if len(rubrics) == 0 {
			return AnswerResult{}, fmt.Errorf("知识点 %q 未配置评分细则，无法评估", kp.ID)
		}
		graded = rubrics
	}
	passedSet := map[int]bool{}
	if req.IsRetry {
		for _, seq := range req.PassedSeqs {
			passedSet[seq] = true
		}
	}
	pending := make([]memory.RubricItem, 0, len(graded))
	for _, r := range graded {
		if passedSet[r.Seq] {
			continue
		}
		pending = append(pending, r)
	}
	var rb strings.Builder
	for _, r := range pending {
		flag := ""
		if r.MustHit {
			flag = " [必答]"
		}
		fmt.Fprintf(&rb, "- seq=%d%s: %s\n", r.Seq, flag, r.Criterion)
	}
	userTurn := fmt.Sprintf("请依据评分细则逐条判断学习者回答是否命中，只输出 JSON 对象：{\"items\":[{\"seq\":1,\"criterion\":\"...\",\"status\":\"hit|partial|miss|not_asked\",\"hit\":true,\"credit\":1.0,\"not_asked\":false,\"evidence\":\"...\"}],\"feedback\":\"...\"}。\n评分原则：\n1. 语义等价优先：判断学习者是否理解并表达出核心意思——大白话转述、简洁要点、教材原话只要语义准确均判 status=\"hit\", hit=true, credit=1.0。\n2. 不扣题干已知前提与页码分：题干已经写出的年份/名称/背景，学习者不必重复；绝不因未写页码、出处或「待核实」扣分。\n3. 部分命中如实给分：答对核心意思但漏掉次要细节给 status=\"partial\", hit=false, credit=0.5；概念错、答非所问、空话套话或未答给 status=\"miss\", hit=false, credit=0.0，绝不放水。\n4. 严格对照历史考题防冤枉：结合对话历史中实际给出的考察题与评分细则逐条判定；若某条 Rubric 在原题中根本未被问到，标 status=\"not_asked\", not_asked=true 并在 evidence 中说明（严禁滥用 not_asked 跳过实际已问的条目）。\n5. 防泄题铁律：若学习者未通过，feedback 严禁直接写出标准答案全文（如具体人名、年份结论、完整标准答案），只允许指出缺了哪 1–2 个思考方向，以及可由 AI 主动提示应回看原文哪一页或哪一段。\n6. LearnLM 温暖人话反馈：用 2–3 句自然人话写 feedback——先具体肯定答对的部分；未通过时点出还缺哪 1–2 个思考方向（严禁泄题）；最后用一句自然温和的引导收尾。禁止写「结论：…依据：…下一步（一个动作）：…」等官僚八股模板。\n评分细则：\n%s\n学习者回答：%s",
		rb.String(), strings.TrimSpace(req.Answer))
	if req.IsRetry && len(passedSet) > 0 {
		userTurn = "（注：学习者首轮已命中部分维度并由系统自动保留，本次是针对下方剩余未命中项的补答，只需按下方剩余细则客观判断即可；若本次全部补答正确，请在 feedback 中热情肯定其已补齐缺口。）\n" + userTurn
	}
	ac, err := t.assembleKP(kp, chunks, weak, req.History, userTurn, kp.Title+" "+req.Answer,
		"你是客观评分员，也是一名语义优先、公平防放水又温暖具体的一对一评分导师（Quizlet Smart Grading / ASAG 风格）。只依据评分细则逐条判定，严格输出 JSON。评分原则：1）语义等价优先：只要学习者理解并表达出核心意思，大白话转述、简洁要点、教材原话均判 status=\"hit\", hit=true, credit=1.0。2）不扣题干已知前提与页码分：题干已写出的年份/名称/背景不必重复，绝不因未写页码、出处或「待核实」扣分。3）部分命中如实给分：答对核心意思但漏掉次要细节给 status=\"partial\", hit=false, credit=0.5；答错、答非所问、空话套话或未答给 status=\"miss\", hit=false, credit=0.0，绝不放水。4）严格对照历史考题防冤枉：若某条 Rubric 在原题中根本未被问到，标 status=\"not_asked\", not_asked=true 并在 evidence 中说明，严禁滥用 not_asked 跳过实际已问条目。5）防泄题铁律：未通过时 feedback 严禁写出标准答案全文，只点出欠缺的思考方向。6）feedback 用 2–3 句温暖具体的人话：先肯定答对的部分，再指出还缺哪 1–2 个思考方向，最后自然引导收尾；禁止「结论：…依据：…下一步（一个动作）：…」八股模板。")
	if err != nil {
		return AnswerResult{}, err
	}
	var modelVerdict guardrail.GradeVerdict
	if len(pending) > 0 {
		raw, err := t.chat(ctx, ac.Messages, 0.0, true)
		if err != nil {
			return AnswerResult{}, fmt.Errorf("评分模型调用失败: %w", err)
		}
		modelVerdict, err = guardrail.EvaluateRubric(pending, raw, t.cfg.PassThreshold)
		if err != nil {
			return AnswerResult{}, fmt.Errorf("解析评分结果失败: %w", err)
		}
	}
	verdict := mergeGradedVerdict(graded, askBySeq, modelVerdict, passedSet, t.cfg.PassThreshold)
	if len(pending) == 0 && strings.TrimSpace(verdict.Feedback) == "" {
		verdict.Feedback = "补答全对！已为你记入盲区清单，方便后续复测拿独立掌握。"
	}
	outcome := DecideMasteryWithRetry(verdict, req.HintLevelUsed, false, req.IsRetry)
	weaknessID, resolved, synced, err := t.applyOutcome(kp, outcome, req.SessionID, req.HintLevelUsed, false)
	if err != nil {
		return AnswerResult{}, err
	}
	passedSeqs := make([]int, 0, len(verdict.ItemResults))
	missedSeqs := make([]int, 0, len(verdict.ItemResults))
	for _, r := range verdict.ItemResults {
		if r.NotAsked {
			continue
		}
		if r.Hit {
			passedSeqs = append(passedSeqs, r.Seq)
		} else {
			missedSeqs = append(missedSeqs, r.Seq)
		}
	}
	canRetry := !req.IsRetry && !verdict.Passed && len(missedSeqs) > 0
	if err := t.appendEvent(req.SessionID, kp.ID, "grade", map[string]any{
		"verdict": verdict, "outcome": outcome, "weakness_id": weaknessID, "resolved_count": resolved,
		"answer": strings.TrimSpace(req.Answer), "is_retry": req.IsRetry, "can_retry": canRetry,
		"passed_seqs": passedSeqs, "missed_seqs": missedSeqs,
	}); err != nil {
		return AnswerResult{}, err
	}
	trace := traceOf("grade", []string{"context", "llm", "guardrail", "memory"}, ac, start)
	trace.Verdict = &verdict
	return AnswerResult{
		Verdict: verdict, Outcome: outcome, WeaknessID: weaknessID, ResolvedCount: resolved, SyncedDocs: synced, Trace: trace,
		CanRetry: canRetry, IsRetry: req.IsRetry, PassedSeqs: passedSeqs, MissedSeqs: missedSeqs,
	}, nil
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

// FreeAsk 处于自由追问·理论精讲模式：不做考试防剧透拦截，可选选区/联网查证并支持流式输出。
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

	groundingEnabled := req.EnableWebSearch && strings.TrimSpace(req.SearchQuery) != "" && t.cfg.Grounder != nil
	var gOut grounding.Outcome
	if groundingEnabled {
		gOut = t.cfg.Grounder.Ground(ctx, req.SearchQuery)
	}

	sysPrompt := freeAskSystemPrompt
	if req.SearchUnavailable {
		sysPrompt += "\n本轮仅使用本地材料，无法联网核实。请说明时效局限，避免猜测最新事实。"
	}
	if s := strings.TrimSpace(t.cfg.StyleDirectives); s != "" {
		sysPrompt += "\n\n" + s
	}

	var ub strings.Builder
	if excerpt := strings.TrimSpace(req.Excerpt); excerpt != "" {
		ub.WriteString("参考原文片段：\n" + excerpt + "\n\n")
	}
	if groundingEnabled && strings.TrimSpace(gOut.ContextText) != "" {
		ub.WriteString(gOut.ContextText + "\n\n")
	}
	if activeQ := strings.TrimSpace(req.ActiveQuestion); activeQ != "" {
		ub.WriteString("（当前正在闯关的考题，仅供参考防套答案：" + activeQ + "）\n\n")
	}
	ub.WriteString("学习者问题：" + query)

	ac, err := t.assemble(hctx.AssembleInput{
		SystemDirectives: sysPrompt,
		Query:            query, Chunks: chunks, History: req.History,
		CurrentUserTurn: hctx.Turn{Role: llm.RoleUser, Content: ub.String()},
	})
	if err != nil {
		return FreeAskResult{}, err
	}

	plugins := []string{"context"}
	if groundingEnabled {
		plugins = append(plugins, "grounding")
	}
	plugins = append(plugins, "llm")
	if req.OnChunk != nil {
		plugins = append(plugins, "stream")
	}

	var reply string
	if req.OnChunk != nil {
		temp := 0.3
		resp, err := t.cfg.Provider.StreamChat(ctx, llm.Request{Messages: ac.Messages, Temperature: &temp}, req.OnChunk)
		if err != nil {
			return FreeAskResult{}, fmt.Errorf("自由追问模型调用失败: %w", err)
		}
		reply = strings.TrimSpace(resp.Content)
	} else {
		if reply, err = t.chat(ctx, ac.Messages, 0.3, false); err != nil {
			return FreeAskResult{}, fmt.Errorf("自由追问模型调用失败: %w", err)
		}
	}
	if reply == "" {
		return FreeAskResult{}, errors.New("模型返回的回答为空")
	}
	reply, offTopic := stripOffTopicPrefix(reply)

	if req.SearchUnavailable {
		reply += noSearchNote
	}
	// Some providers can still deliver a final response after cancellation.
	if ctx != nil && ctx.Err() != nil {
		return FreeAskResult{}, ctx.Err()
	}
	if err := t.appendEvent(req.SessionID, "", "free_ask", map[string]any{
		"source_id": req.SourceID, "excerpt": req.Excerpt, "question": req.Question,
		"reply": reply, "citations": gOut.Citations, "off_topic": offTopic, "action": guardrail.ActionPass,
	}); err != nil {
		return FreeAskResult{}, err
	}
	trace := traceOf("free_ask", plugins, ac, start)
	if groundingEnabled {
		trace.Grounding = &gOut
	}
	return FreeAskResult{
		Reply: reply, Action: guardrail.ActionPass, Citations: gOut.Citations, OffTopic: offTopic, Trace: trace,
	}, nil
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
			if err := t.cfg.Store.SetWeaknessPersonalArchived(w.ID, true); err != nil {
				return err
			}
			if strings.TrimSpace(w.SessionID) != "" {
				sids[w.SessionID] = true
			}
		}
		targets, err := t.cfg.Store.ListLearningTargets(memory.TargetFilter{KPID: kpID})
		if err != nil {
			return err
		}
		for _, target := range targets {
			if err := t.cfg.Store.SetPersonalTargetTag(target.ID, memory.PersonalTagManualKnown, reason); err != nil {
				return err
			}
		}
		for sid := range sids {
			if _, err := t.syncSessionDoc(sid); err != nil {
				return err
			}
		}
	}
	return t.appendEvent("", kpID, "manual_status", map[string]any{"status": status, "reason": reason})
}
