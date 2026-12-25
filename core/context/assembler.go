package context

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// ChunkScorer 为原文切片召回打分，分数越高越优先。
type ChunkScorer func(query string, ch memory.Chunk) float64

// DefaultChunkScorer 使用中英文词项与中文二元字符重叠打分，标题命中额外加权。
func DefaultChunkScorer(query string, ch memory.Chunk) float64 {
	terms := queryTerms(query)
	if len(terms) == 0 {
		return 0
	}
	haystack := strings.ToLower(ch.Heading + "\n" + ch.Content)
	heading := strings.ToLower(ch.Heading)
	score := 0.0
	for _, term := range terms {
		count := strings.Count(haystack, term)
		if count == 0 {
			continue
		}
		w := float64(utf8.RuneCountInString(term))
		score += w * float64(count)
		if strings.Contains(heading, term) {
			score += w * 2
		}
	}
	return score
}

func queryTerms(query string) []string {
	seen := map[string]bool{}
	var terms []string
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	var cjkRun, word []rune
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		if len(cjkRun) == 1 {
			add(string(cjkRun))
		} else {
			for i := 0; i+1 < len(cjkRun); i++ {
				add(string(cjkRun[i : i+2]))
			}
		}
		cjkRun = cjkRun[:0]
	}
	flushWord := func() {
		if len(word) > 0 {
			add(string(word))
			word = word[:0]
		}
	}
	for _, r := range strings.ToLower(query) {
		switch {
		case isCJK(r):
			flushWord()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushCJK()
			flushWord()
		}
	}
	flushCJK()
	flushWord()
	return terms
}

// Option 配置 Assembler。
type Option func(*Assembler)

// WithEstimator 注入自定义 Token 估算器。
func WithEstimator(e TokenEstimator) Option {
	return func(a *Assembler) {
		if e != nil {
			a.estimator = e
		}
	}
}

// WithChunkScorer 注入自定义切片打分函数。
func WithChunkScorer(s ChunkScorer) Option {
	return func(a *Assembler) {
		if s != nil {
			a.scorer = s
		}
	}
}

// Assembler 按 P1→P4 优先级在严格预算内编排上下文。
type Assembler struct {
	estimator TokenEstimator
	scorer    ChunkScorer
}

// NewAssembler 创建带默认估算器与默认召回打分的编排器。
func NewAssembler(opts ...Option) *Assembler {
	a := &Assembler{estimator: DefaultEstimator{}, scorer: DefaultChunkScorer}
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	return a
}

const unlimitedBytes = int(^uint(0) >> 1)

type tracker struct {
	maxTokens   int
	maxBytes    int
	byteLimited bool
	usedTokens  int
	usedBytes   int
}

func (t *tracker) remainingTokens() int { return t.maxTokens - t.usedTokens }

func (t *tracker) remainingBytes() int {
	if !t.byteLimited {
		return unlimitedBytes
	}
	return t.maxBytes - t.usedBytes
}

func (t *tracker) add(tok, byt int) {
	t.usedTokens += tok
	t.usedBytes += byt
}

// Assemble 生成最终消息序列与预算统计。
func (a *Assembler) Assemble(in AssembleInput) (AssembledContext, error) {
	est := a.estimator
	if est == nil {
		est = DefaultEstimator{}
	}
	scorer := a.scorer
	if scorer == nil {
		scorer = DefaultChunkScorer
	}
	budget := in.Budget.normalized()
	tr := &tracker{
		maxTokens:   budget.MaxTotalTokens,
		maxBytes:    budget.MaxTotalBytes,
		byteLimited: budget.MaxTotalBytes > 0,
	}
	var res AssembledContext
	var sysBlocks []string

	// ---- P1：AgentSpec / SystemDirectives / CurrentUserTurn 保底 ----
	userOriginal := turnText(in.CurrentUserTurn)
	p1Texts := [3]string{in.AgentSpec, in.SystemDirectives, userOriginal}
	p1Caps := [3]int{budget.AgentSpecMaxTokens, budget.DirectivesMaxTokens, budget.MaxTotalTokens}
	var finals [3]string
	if in.PreserveCurrentUser {
		// 当前学生原话完整占用预算，剩余预算才公平分配给 AgentSpec 与 SystemDirectives。
		finals[2] = userOriginal
		sepResTok, sepResBytes := 0, 0
		if in.AgentSpec != "" && in.SystemDirectives != "" {
			sepResTok = est.Estimate("\n\n")
			sepResBytes = 2
		}
		desired := make([]int, 2)
		for i := range desired {
			d := est.Estimate(p1Texts[i])
			if d > p1Caps[i] {
				d = p1Caps[i]
			}
			desired[i] = max(0, d)
		}
		remainingTok := max(0, budget.MaxTotalTokens-est.Estimate(userOriginal)-sepResTok)
		allowances := fairAllocate(desired, remainingTok)
		for i := range desired {
			if p1Texts[i] != "" {
				finals[i], _, _, _ = truncateToBudget(p1Texts[i], allowances[i], -1, est)
			}
		}
		if tr.byteLimited {
			desiredBytes := [2]int{len(finals[0]), len(finals[1])}
			remainingBytes := max(0, budget.MaxTotalBytes-len(userOriginal)-sepResBytes)
			byteAllow := fairAllocate(desiredBytes[:], remainingBytes)
			for i := range desired {
				if finals[i] != "" {
					finals[i], _, _, _ = truncateToBudget(finals[i], allowances[i], byteAllow[i], est)
				}
			}
		}
	} else {
		sepResTok, sepResBytes := 0, 0
		if in.AgentSpec != "" && in.SystemDirectives != "" {
			sepResTok = est.Estimate("\n\n")
			sepResBytes = 2
		}
		desired := make([]int, 3)
		for i, text := range p1Texts {
			d := est.Estimate(text)
			if d > p1Caps[i] {
				d = p1Caps[i]
			}
			desired[i] = max(0, d)
		}
		allowances := fairAllocate(desired, max(0, budget.MaxTotalTokens-sepResTok))
		for i, text := range p1Texts {
			if text != "" {
				finals[i], _, _, _ = truncateToBudget(text, allowances[i], -1, est)
			}
		}
		if tr.byteLimited {
			desiredBytes := make([]int, 3)
			for i := range finals {
				desiredBytes[i] = len(finals[i])
			}
			byteAllow := fairAllocate(desiredBytes, max(0, budget.MaxTotalBytes-sepResBytes))
			for i := range finals {
				if finals[i] != "" {
					finals[i], _, _, _ = truncateToBudget(finals[i], allowances[i], byteAllow[i], est)
				}
			}
		}
	}

	agentRep := p1Report(SectionAgentSpec, in.AgentSpec, finals[0], est)
	if finals[0] != "" {
		sysBlocks = append(sysBlocks, finals[0])
		tr.add(est.Estimate(finals[0]), len(finals[0]))
	}
	dirRep := p1Report(SectionSystemDirectives, in.SystemDirectives, finals[1], est)
	if finals[1] != "" {
		sepTok, sepBytes := 0, 0
		if len(sysBlocks) > 0 {
			sepTok = est.Estimate("\n\n")
			sepBytes = 2
		}
		sysBlocks = append(sysBlocks, finals[1])
		tr.add(est.Estimate(finals[1])+sepTok, len(finals[1])+sepBytes)
	}
	userRep := p1Report(SectionCurrentUser, userOriginal, finals[2], est)
	hasUser := finals[2] != "" || in.Image != nil || hasImageParts(in.CurrentUserTurn.Parts)
	if hasUser {
		userRep.Included = 1
	}
	tr.add(userRep.Tokens, userRep.Bytes)

	// ---- P2：原文切片精准召回 ----
	sourceRep, selectedChunks, sysBlocks := a.assembleSource(in, budget, tr, sysBlocks, scorer)

	// ---- P3：活跃盲区注入 ----
	weakRep, selectedWeak, sysBlocks := a.assembleWeakness(in, budget, tr, sysBlocks)

	// ---- P4：历史滑动窗口 + 确定性压缩 ----
	historyRep, historyMsgs, summary, sysBlocks := a.assembleHistory(in, budget, tr, sysBlocks)

	// ---- 组装最终消息 ----
	var msgs []llm.Message
	if len(sysBlocks) > 0 {
		msgs = append(msgs, llm.SystemMessage(strings.Join(sysBlocks, "\n\n")))
	}
	msgs = append(msgs, historyMsgs...)
	if hasUser {
		parts := []llm.ContentPart{llm.TextPart(finals[2])}
		for _, p := range in.CurrentUserTurn.Parts {
			if p.Type == llm.PartImage {
				parts = append(parts, p)
			}
		}
		if in.Image != nil {
			parts = append(parts, llm.ImageBytesPart(in.Image.Data, in.Image.MIME))
		}
		if len(parts) > 1 {
			msgs = append(msgs, llm.UserMultimodalMessage(parts...))
		} else {
			msgs = append(msgs, llm.UserMessage(finals[2]))
		}
	}
	res.Messages = msgs
	res.SelectedChunkIDs = selectedChunks
	res.SelectedWeaknessIDs = selectedWeak
	res.CompressedHistorySummary = summary
	res.Sections = []SectionReport{agentRep, dirRep, sourceRep, weakRep, historyRep, userRep}
	for _, m := range msgs {
		tok, byt := messageCost(m, est)
		res.TotalTokens += tok
		res.TotalBytes += byt
	}
	return res, nil
}

func (a *Assembler) assembleSource(in AssembleInput, budget Budget, tr *tracker, sysBlocks []string, scorer ChunkScorer) (SectionReport, []string, []string) {
	est := a.estimator
	rep := SectionReport{Name: SectionSource}
	if len(in.Chunks) == 0 {
		return rep, nil, sysBlocks
	}
	ranked := rankChunks(in.FocusChunkID, in.Query, in.Chunks, scorer)
	capTok := min(budget.SourceMaxTokens, tr.remainingTokens())
	if capTok <= 0 {
		rep.Dropped = len(in.Chunks)
		return rep, nil, sysBlocks
	}
	var blocks []string
	var selected []string
	sourceTokens, sourceBytes := 0, 0
	for _, ch := range ranked {
		sepIntTok, sepIntBytes := 0, 0
		if len(blocks) > 0 {
			sepIntTok = est.Estimate("\n\n")
			sepIntBytes = 2
		}
		sepSysTok, sepSysBytes := 0, 0
		if len(blocks) == 0 && len(sysBlocks) > 0 {
			sepSysTok = est.Estimate("\n\n")
			sepSysBytes = 2
		}
		availTok := min(capTok-sourceTokens-sepIntTok, tr.remainingTokens()-sepSysTok)
		availBytes := -1
		if tr.byteLimited {
			availBytes = tr.remainingBytes() - sepSysBytes - sepIntBytes
		}
		if availTok <= 0 || (tr.byteLimited && availBytes <= 0) {
			break
		}
		headerLine := chunkHeader(ch) + "\n"
		hTok, hBytes := est.Estimate(headerLine), len(headerLine)
		if hTok > availTok || (tr.byteLimited && hBytes > availBytes) {
			continue
		}
		contentLimitBytes := -1
		if tr.byteLimited {
			contentLimitBytes = availBytes - hBytes
		}
		content, _, _, truncated := truncateToBudget(ch.Content, availTok-hTok, contentLimitBytes, est)
		if ch.Content != "" && content == "" {
			continue
		}
		block := headerLine + content
		blockTok, blockBytes := est.Estimate(block), len(block)
		if blockTok > availTok || (tr.byteLimited && blockBytes > availBytes) {
			continue
		}
		deltaTok := sepIntTok + blockTok
		deltaBytes := sepIntBytes + blockBytes
		if len(blocks) == 0 {
			deltaTok += sepSysTok
			deltaBytes += sepSysBytes
		}
		blocks = append(blocks, block)
		selected = append(selected, ch.ID)
		sourceTokens += sepIntTok + blockTok
		sourceBytes += sepIntBytes + blockBytes
		tr.add(deltaTok, deltaBytes)
		if truncated {
			rep.Truncated = true
		}
		if sourceTokens >= capTok {
			break
		}
	}
	if len(blocks) > 0 {
		joined := strings.Join(blocks, "\n\n")
		rep.Tokens = est.Estimate(joined)
		rep.Bytes = len(joined)
		sysBlocks = append(sysBlocks, joined)
	}
	rep.Included = len(blocks)
	rep.Dropped = len(in.Chunks) - len(blocks)
	return rep, selected, sysBlocks
}

func (a *Assembler) assembleWeakness(in AssembleInput, budget Budget, tr *tracker, sysBlocks []string) (SectionReport, []string, []string) {
	est := a.estimator
	rep := SectionReport{Name: SectionWeakness}
	var active []memory.Weakness
	for _, w := range in.RelatedWeaknesses {
		if w.Status == "" || w.Status == memory.WeaknessActive {
			active = append(active, w)
		}
	}
	if len(active) == 0 {
		return rep, nil, sysBlocks
	}
	sepTok, sepBytes := 0, 0
	if len(sysBlocks) > 0 {
		sepTok = est.Estimate("\n\n")
		sepBytes = 2
	}
	availTok := min(budget.WeaknessMaxTokens, tr.remainingTokens()) - sepTok
	availBytes := -1
	if tr.byteLimited {
		availBytes = tr.remainingBytes() - sepBytes
	}
	header := "【已知盲区】"
	if availTok <= 0 || (tr.byteLimited && availBytes <= 0) ||
		est.Estimate(header) > availTok || (tr.byteLimited && len(header) > availBytes) {
		rep.Dropped = len(active)
		return rep, nil, sysBlocks
	}
	current := header
	var selected []string
	truncated := false
	for _, w := range active {
		line := formatWeakness(w)
		cand := current + "\n" + line
		if est.Estimate(cand) <= availTok && (!tr.byteLimited || len(cand) <= availBytes) {
			current = cand
			selected = append(selected, w.ID)
			continue
		}
		remTok := availTok - est.Estimate(current) - est.Estimate("\n")
		remBytes := -1
		if tr.byteLimited {
			remBytes = availBytes - len(current) - 1
		}
		if remTok > 0 && (remBytes < 0 || remBytes > 0) {
			part, _, _, trc := truncateToBudget(line, remTok, remBytes, est)
			if part != "" {
				current += "\n" + part
				selected = append(selected, w.ID)
				if trc {
					truncated = true
				}
			}
		}
		break
	}
	rep.Included = len(selected)
	rep.Dropped = len(active) - rep.Included
	rep.Truncated = truncated
	if rep.Included > 0 {
		rep.Tokens = est.Estimate(current)
		rep.Bytes = len(current)
		sysBlocks = append(sysBlocks, current)
		tr.add(rep.Tokens+sepTok, rep.Bytes+sepBytes)
	}
	return rep, selected, sysBlocks
}

func (a *Assembler) assembleHistory(in AssembleInput, budget Budget, tr *tracker, sysBlocks []string) (SectionReport, []llm.Message, string, []string) {
	est := a.estimator
	rep := SectionReport{Name: SectionHistory}
	historyCap := min(budget.HistoryMaxTokens, tr.remainingTokens())
	keptRev := make([]llm.Message, 0)
	keptTok, keptBytes := 0, 0
	start := len(in.History)
	for i := len(in.History) - 1; i >= 0; i-- {
		msg := turnToMessage(in.History[i])
		tok, byt := messageCost(msg, est)
		if keptTok+tok > historyCap || tr.usedTokens+tok > budget.MaxTotalTokens ||
			(tr.byteLimited && tr.usedBytes+byt > budget.MaxTotalBytes) {
			break
		}
		keptRev = append(keptRev, msg)
		keptTok += tok
		keptBytes += byt
		tr.add(tok, byt)
		start = i
	}
	kept := make([]llm.Message, len(keptRev))
	for i := range keptRev {
		kept[len(keptRev)-1-i] = keptRev[i]
	}
	dropped := in.History[:start]
	rep.Included = len(kept)
	rep.Dropped = len(dropped)
	summary := ""
	if len(dropped) > 0 {
		full := summarizeHistory(dropped)
		sepTok, sepBytes := 0, 0
		if len(sysBlocks) > 0 {
			sepTok = est.Estimate("\n\n")
			sepBytes = 2
		}
		availTok := min(budget.HistoryMaxTokens-keptTok, tr.remainingTokens()) - sepTok
		availBytes := -1
		if tr.byteLimited {
			availBytes = tr.remainingBytes() - sepBytes
		}
		if availTok > 0 && (availBytes < 0 || availBytes > 0) {
			s, sTok, sBytes, trunc := truncateToBudget(full, availTok, availBytes, est)
			if s != "" {
				summary = s
				sysBlocks = append(sysBlocks, s)
				tr.add(sTok+sepTok, sBytes+sepBytes)
				keptTok += sTok
				keptBytes += sBytes
				if trunc {
					rep.Truncated = true
				}
			}
		}
	}
	rep.Tokens = keptTok
	rep.Bytes = keptBytes
	return rep, kept, summary, sysBlocks
}

// truncateToBudget 在 token 与字节预算内按 UTF-8 rune 边界截断；byteLimit < 0 表示不限字节。
func truncateToBudget(s string, maxTokens, byteLimit int, est TokenEstimator) (string, int, int, bool) {
	if s == "" {
		return "", 0, 0, false
	}
	if maxTokens <= 0 {
		return "", 0, 0, true
	}
	fits := func(cand string) bool {
		return est.Estimate(cand) <= maxTokens && (byteLimit < 0 || len(cand) <= byteLimit)
	}
	if fits(s) {
		return s, est.Estimate(s), len(s), false
	}
	runes := []rune(s)
	lo, hi, best := 0, len(runes), 0
	for lo <= hi {
		mid := (lo + hi) / 2
		if fits(string(runes[:mid])) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	out := string(runes[:best])
	return out, est.Estimate(out), len(out), true
}

// fairAllocate 将 total 公平分配给各需求项，避免 P1 内部某一项挤占其他项。
func fairAllocate(desired []int, total int) []int {
	out := make([]int, len(desired))
	if total <= 0 {
		return out
	}
	var active []int
	for i, d := range desired {
		if d > 0 {
			active = append(active, i)
		}
	}
	remaining := total
	for remaining > 0 && len(active) > 0 {
		share := remaining / len(active)
		if share == 0 {
			for _, idx := range active {
				if remaining == 0 {
					break
				}
				if out[idx] < desired[idx] {
					out[idx]++
					remaining--
				}
			}
			break
		}
		next := active[:0]
		for _, idx := range active {
			need := desired[idx] - out[idx]
			give := min(need, share, remaining)
			if give > 0 {
				out[idx] += give
				remaining -= give
			}
			if out[idx] < desired[idx] {
				next = append(next, idx)
			}
		}
		active = next
	}
	return out
}

func rankChunks(focusID, query string, chunks []memory.Chunk, scorer ChunkScorer) []memory.Chunk {
	type scored struct {
		ch    memory.Chunk
		score float64
		order int
	}
	out := make([]memory.Chunk, 0, len(chunks))
	rest := make([]scored, 0, len(chunks))
	focusTaken := false
	for i, ch := range chunks {
		if focusID != "" && ch.ID == focusID && !focusTaken {
			out = append(out, ch)
			focusTaken = true
			continue
		}
		rest = append(rest, scored{ch: ch, score: scorer(query, ch), order: i})
	}
	sort.SliceStable(rest, func(i, j int) bool {
		if rest[i].score != rest[j].score {
			return rest[i].score > rest[j].score
		}
		if rest[i].ch.Seq != rest[j].ch.Seq {
			return rest[i].ch.Seq < rest[j].ch.Seq
		}
		return rest[i].order < rest[j].order
	})
	for _, r := range rest {
		out = append(out, r.ch)
	}
	return out
}

func chunkHeader(ch memory.Chunk) string {
	heading := strings.TrimSpace(ch.Heading)
	if heading == "" {
		heading = "未命名片段"
	}
	header := "[出处: " + heading
	var loc []string
	if ch.PageNo > 0 {
		loc = append(loc, fmt.Sprintf("第%d页", ch.PageNo))
	}
	if ch.StartLine > 0 || ch.EndLine > 0 {
		loc = append(loc, fmt.Sprintf("L%d-L%d", ch.StartLine, ch.EndLine))
	}
	if len(loc) > 0 {
		header += " | " + strings.Join(loc, " / ")
	}
	return header + "]"
}

func formatWeakness(w memory.Weakness) string {
	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = "未命名盲区"
	}
	line := "- " + title
	if subject := strings.TrimSpace(w.Subject); subject != "" {
		line += "（学科: " + subject + "）"
	}
	if reason := strings.TrimSpace(w.Reason); reason != "" {
		line += "：" + reason
	}
	return line
}

func summarizeHistory(turns []Turn) string {
	const maxTurns = 8
	if len(turns) > maxTurns {
		turns = turns[len(turns)-maxTurns:]
	}
	var b strings.Builder
	b.WriteString("【历史对话摘要】")
	for _, t := range turns {
		text := strings.Join(strings.Fields(turnText(t)), " ")
		if text == "" {
			continue
		}
		role := "用户"
		if t.Role == llm.RoleAssistant {
			role = "助手"
		}
		b.WriteString("\n- " + role + "：" + clipRunes(text, 40))
	}
	return b.String()
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func p1Report(name, original, final string, est TokenEstimator) SectionReport {
	rep := SectionReport{Name: name}
	if final != "" {
		rep.Included = 1
		rep.Tokens = est.Estimate(final)
		rep.Bytes = len(final)
	}
	if original != "" && final != original {
		rep.Truncated = true
	}
	return rep
}

func turnText(t Turn) string {
	if t.Content != "" {
		return t.Content
	}
	var texts []string
	for _, p := range t.Parts {
		if p.Type == llm.PartText && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func turnToMessage(t Turn) llm.Message {
	role := t.Role
	if role == "" {
		role = llm.RoleUser
	}
	return llm.Message{Role: role, Content: t.Content, Parts: t.Parts}
}

func hasImageParts(parts []llm.ContentPart) bool {
	for _, p := range parts {
		if p.Type == llm.PartImage {
			return true
		}
	}
	return false
}

func messageCost(m llm.Message, est TokenEstimator) (int, int) {
	tok, byt := 0, 0
	if m.Content != "" {
		tok += est.Estimate(m.Content)
		byt += len(m.Content)
	}
	for _, p := range m.Parts {
		if p.Type == llm.PartText && p.Text != "" {
			tok += est.Estimate(p.Text)
			byt += len(p.Text)
		}
	}
	return tok, byt
}
