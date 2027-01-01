package pedagogy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// DistillRequest 是后台静默提炼一轮对话的输入。
type DistillRequest struct {
	SessionID string
	Course    string
	FileID    string
	FileName  string
	Page      int
	UserText  string
	ReplyText string
	Citations []memory.SessionCitation
	NotesDir  string
}

// DistillResult 是后台静默提炼的结果。
type DistillResult struct {
	UpdatedCards   []memory.ConceptCard
	MergedCount    int
	CreatedCount   int
	ProfileUpdated bool
	UpdatedProfile string
}

type v2DistillPitfall struct {
	Description string
	Resolved    bool
}

type v2DistillRelation struct {
	Name         string
	TargetCardID string
	Relation     memory.ConceptRelationType
}

type v2DistillConcept struct {
	Action             string
	ExistingCardID     string
	CanonicalName      string
	Aliases            []string
	Course             string
	CoreSummary        string
	Boundaries         []string
	StudentParaphrased *bool
	UserInsights       []string
	Pitfalls           []v2DistillPitfall
	Related            []v2DistillRelation
}

// DistillV2Turn 在后台静默提炼/归并原子概念卡，并原子写入 Obsidian Markdown。
// 任何模型异常安全返回 error，绝不修改 session_messages。
func (t *Tutor) DistillV2Turn(ctx context.Context, req DistillRequest) (DistillResult, error) {
	result := DistillResult{UpdatedCards: []memory.ConceptCard{}}
	if t == nil || t.cfg.Provider == nil || t.cfg.Store == nil {
		return result, errors.New("教学编排器未就绪")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.Course = strings.TrimSpace(req.Course)
	req.UserText = strings.TrimSpace(req.UserText)
	req.ReplyText = strings.TrimSpace(req.ReplyText)
	if req.SessionID == "" {
		return result, errors.New("提炼缺少会话 ID")
	}
	if req.UserText == "" && req.ReplyText == "" {
		return result, nil
	}
	if v2ShouldSkipDistill(req.UserText, req.ReplyText) {
		return result, nil
	}

	candidates, err := t.v2DistillCandidates(req)
	if err != nil {
		return result, err
	}
	prompt := v2BuildDistillMessages(req, candidates)
	temperature := 0.1
	resp, err := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:       prompt,
		Temperature:    &temperature,
		MaxTokens:      1800,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if err != nil {
		return result, err
	}
	concepts, err := v2ParseDistillConcepts(resp.Content)
	if err != nil {
		return result, err
	}

	// Serialize dedup lookup + merge/save + link/markdown persistence so concurrent
	// background distillations across sessions never create duplicate concept cards.
	t.distillMu.Lock()
	defer t.distillMu.Unlock()

	if note := v2ParseDistillProfileNote(resp.Content); note != "" {
		if accepted := v2ValidatedLearnerProfileNote(note, req); accepted != "" {
			existing, getErr := t.cfg.Store.GetLearnerProfile()
			if getErr != nil {
				return result, getErr
			}
			merged := v2MergeLearnerProfileText(existing.Content, accepted)
			if merged != "" {
				saved, saveErr := t.cfg.Store.SaveLearnerProfile(merged)
				if saveErr != nil {
					return result, saveErr
				}
				result.UpdatedProfile = saved.Content
				result.ProfileUpdated = saved.Content != existing.Content
			}
		}
	}

	if len(concepts) == 0 {
		return result, nil
	}
	if len(concepts) > 3 {
		concepts = concepts[:3]
	}

	notesDir := strings.TrimSpace(req.NotesDir)
	if notesDir == "" {
		notesDir = strings.TrimSpace(t.cfg.NotesDir)
	}
	now := t.now().UTC()
	stamp := now.Format(time.RFC3339Nano)

	candidateByID := map[string]memory.ConceptCard{}
	candidateByName := map[string]string{}
	for _, card := range candidates {
		candidateByID[card.ID] = card
		v2RegisterCardName(candidateByName, card)
	}

	type pendingRelation struct {
		fromID   string
		relation v2DistillRelation
	}
	var pending []pendingRelation
	savedByID := map[string]memory.ConceptCard{}
	order := make([]string, 0, len(concepts))

	for _, concept := range concepts {
		action := strings.ToLower(strings.TrimSpace(concept.Action))
		if action == "skip" || action == "none" || action == "noop" {
			continue
		}
		canonical := strings.TrimSpace(v2SanitizeCopy(concept.CanonicalName))
		existingID := strings.TrimSpace(concept.ExistingCardID)
		if action != "merge" {
			existingID = ""
		}
		if canonical == "" && existingID != "" {
			if card, ok := candidateByID[existingID]; ok {
				canonical = strings.TrimSpace(card.CanonicalName)
			} else if card, getErr := t.cfg.Store.GetConceptCard(existingID); getErr == nil && !card.Deleted {
				canonical = strings.TrimSpace(card.CanonicalName)
			} else {
				existingID = ""
			}
		}
		if canonical == "" {
			continue
		}

		course := strings.TrimSpace(req.Course)
		if course == "" {
			course = strings.TrimSpace(v2SanitizeCopy(concept.Course))
		}
		if course == "" && existingID != "" {
			if card, ok := candidateByID[existingID]; ok {
				course = strings.TrimSpace(card.Course)
			}
		}

		insights := v2ValidatedStudentInsights(concept, req, stamp)
		evidence := memory.EvidenceTouched
		if len(insights) > 0 {
			evidence = memory.EvidenceParaphrased
		}

		incoming := memory.ConceptCard{
			CanonicalName:  canonical,
			Aliases:        v2CleanStringList(concept.Aliases),
			Course:         course,
			CoreSummary:    strings.TrimSpace(v2SanitizeCopy(concept.CoreSummary)),
			Boundaries:     v2CleanStringList(concept.Boundaries),
			UserInsights:   insights,
			Pitfalls:       v2BuildDistillPitfalls(concept.Pitfalls, req.SessionID, stamp),
			EvidenceLevel:  evidence,
			LastVerifiedAt: "",
			Sources:        v2BuildConceptSources(req),
		}

		merged := false
		savedID := ""
		if action == "merge" && existingID != "" {
			if existing, getErr := t.cfg.Store.GetConceptCard(existingID); getErr == nil && !existing.Deleted {
				if mergedCard, mergeErr := t.cfg.Store.MergeConceptCard(existing.ID, incoming); mergeErr != nil {
					return result, mergeErr
				} else {
					existingID = mergedCard.ID
					savedID = mergedCard.ID
					merged = true
					savedByID[mergedCard.ID] = mergedCard
					v2AppendUniqueCardID(&order, mergedCard.ID)
				}
			} else {
				existingID = ""
			}
		}
		if !merged && existingID == "" {
			lookupNames := make([]string, 0, 1+len(concept.Aliases))
			lookupNames = append(lookupNames, canonical)
			lookupNames = append(lookupNames, v2CleanStringList(concept.Aliases)...)
			for _, name := range lookupNames {
				found, ok, findErr := t.cfg.Store.FindConceptCardByNameOrAlias(name, strings.TrimSpace(req.Course))
				if findErr != nil {
					return result, findErr
				}
				if !ok {
					// 若调用方未限定课程，再按模型给出的课程做一次精确查重。
					if strings.TrimSpace(req.Course) == "" && course != "" {
						found, ok, findErr = t.cfg.Store.FindConceptCardByNameOrAlias(name, course)
						if findErr != nil {
							return result, findErr
						}
					}
				}
				if ok {
					existingID = found.ID
					break
				}
			}
		}
		if !merged {
			var saved memory.ConceptCard
			var saveErr error
			if existingID != "" {
				saved, saveErr = t.cfg.Store.MergeConceptCard(existingID, incoming)
				merged = true
			} else {
				saved, saveErr = t.cfg.Store.SaveConceptCard(incoming)
			}
			if saveErr != nil {
				return result, saveErr
			}
			savedID = saved.ID
			savedByID[saved.ID] = saved
			v2AppendUniqueCardID(&order, saved.ID)
		}

		if merged {
			result.MergedCount++
		} else {
			result.CreatedCount++
		}
		finalCard := savedByID[savedID]
		if finalCard.ID == "" {
			// Save 分支里 savedByID 已写入；这里兜底读取一次。
			if saved, getErr := t.cfg.Store.GetConceptCard(savedID); getErr == nil {
				finalCard = saved
				savedByID[saved.ID] = saved
			}
		}
		for _, rel := range concept.Related {
			if strings.TrimSpace(rel.Name) == "" && strings.TrimSpace(rel.TargetCardID) == "" {
				continue
			}
			pending = append(pending, pendingRelation{fromID: finalCard.ID, relation: rel})
		}

		// 每张更新/新建卡片立即原子同步 Markdown。
		if notesDir != "" {
			if _, syncErr := memory.SyncConceptCardAndPersistPath(t.cfg.Store, notesDir, finalCard.ID); syncErr != nil {
				return result, syncErr
			}
			if reloaded, getErr := t.cfg.Store.GetConceptCard(finalCard.ID); getErr == nil {
				savedByID[reloaded.ID] = reloaded
			}
		}
	}

	nameIndex := map[string]string{}
	for name, id := range candidateByName {
		nameIndex[name] = id
	}
	for _, card := range savedByID {
		v2RegisterCardName(nameIndex, card)
	}

	for _, item := range pending {
		targetID := strings.TrimSpace(item.relation.TargetCardID)
		if targetID != "" {
			target, getErr := t.cfg.Store.GetConceptCard(targetID)
			if getErr != nil || target.Deleted {
				targetID = ""
			}
		}
		if targetID == "" {
			nameKey := v2CardNameKey(item.relation.Name)
			if nameKey != "" {
				targetID = nameIndex[nameKey]
			}
		}
		if targetID == "" && strings.TrimSpace(item.relation.Name) != "" {
			if found, ok, findErr := t.cfg.Store.FindConceptCardByNameOrAlias(item.relation.Name, strings.TrimSpace(req.Course)); findErr == nil && ok {
				targetID = found.ID
			}
		}
		if targetID == "" || targetID == item.fromID {
			continue
		}
		if err := t.cfg.Store.UpsertConceptLink(memory.ConceptLink{
			FromCardID:   item.fromID,
			ToCardID:     targetID,
			RelationType: item.relation.Relation,
		}); err != nil {
			return result, err
		}
	}

	if notesDir != "" {
		for _, id := range order {
			if _, syncErr := memory.SyncConceptCardAndPersistPath(t.cfg.Store, notesDir, id); syncErr != nil {
				return result, syncErr
			}
			if reloaded, getErr := t.cfg.Store.GetConceptCard(id); getErr == nil {
				savedByID[id] = reloaded
			}
		}
	}

	for _, id := range order {
		if card, ok := savedByID[id]; ok {
			result.UpdatedCards = append(result.UpdatedCards, card)
		}
	}
	return result, nil
}

func v2AppendUniqueCardID(order *[]string, id string) {
	for _, existing := range *order {
		if existing == id {
			return
		}
	}
	*order = append(*order, id)
}

func (t *Tutor) v2DistillCandidates(req DistillRequest) ([]memory.ConceptCard, error) {
	seen := map[string]bool{}
	var out []memory.ConceptCard
	add := func(card memory.ConceptCard) {
		if card.Deleted || seen[card.ID] || len(out) >= 12 {
			return
		}
		seen[card.ID] = true
		out = append(out, card)
	}

	query := strings.TrimSpace(req.UserText)
	if query == "" {
		query = strings.TrimSpace(req.ReplyText)
	}
	if query != "" {
		if cards, err := t.cfg.Store.SearchConceptCards(v2TruncateRunes(query, 120), req.Course, 8); err == nil {
			for _, card := range cards {
				add(card)
			}
		}
		if len(out) < 6 {
			for _, token := range v2QueryTokens(query) {
				cards, err := t.cfg.Store.SearchConceptCards(token, req.Course, 4)
				if err != nil {
					continue
				}
				for _, card := range cards {
					add(card)
				}
				if len(out) >= 8 {
					break
				}
			}
		}
	}
	recent, err := t.cfg.Store.ListConceptCards(memory.ConceptCardFilter{
		Course: req.Course,
		Limit:  12,
	})
	if err != nil {
		return nil, err
	}
	for _, card := range recent {
		add(card)
	}
	return out, nil
}

func v2BuildDistillMessages(req DistillRequest, candidates []memory.ConceptCard) []llm.Message {
	system := "你是学习笔记整理助手，只在后台静默提炼原子概念卡。只输出一个 JSON 对象，不要输出解释或 Markdown 代码块。\n" +
		"规则：\n" +
		"1. 优先合并到已有候选卡；同一概念不要重复新建。候选卡包含 id、canonical_name、aliases。\n" +
		"2. 每个概念保留四层信息：核心与边界、学生自己的理解、踩过的具体坑与易混点、关联概念。\n" +
		"3. user_insight 只有在学生本轮确实用自己的话复述或打比方时才填写，并设置 student_paraphrased 为 true；如果学生只是提问，user_insight 必须为空且 student_paraphrased 为 false。绝不能把老师回答里的话当成学生原话。\n" +
		"4. 不要把证据状态写成独立过关；后台只区分已接触和自己复述过。\n" +
		"5. related_concepts 只写名称与关系类型 prerequisite / contrast / related，优先使用候选卡里已有的概念。\n" +
		"6. 最多提炼 3 个原子概念；没有值得沉淀的内容时返回 {\"concepts\":[]}。\n" +
		"7. learner_profile_note 仅在学生本轮明确提到自己的常用语言、学习背景、长期目标或听课偏好时写一句简短客观事实；否则必须留空。绝不能把老师回答里的内容写进学生档案。\n" +
		"JSON 结构：{\"concepts\":[{\"action\":\"merge|create\",\"existing_card_id\":\"\",\"canonical_name\":\"\",\"aliases\":[],\"course\":\"\",\"core_summary\":\"\",\"boundaries\":[],\"student_paraphrased\":false,\"user_insight\":\"\",\"pitfalls\":[{\"description\":\"\",\"resolved\":false}],\"related_concepts\":[{\"name\":\"\",\"relation_type\":\"related\"}]}],\"learner_profile_note\":\"\"}"

	var b strings.Builder
	fmt.Fprintf(&b, "会话：%s\n课程：%s\n文件：%s（ID: %s，第 %d 页）\n", req.SessionID, req.Course, req.FileName, req.FileID, req.Page)
	b.WriteString("学生本轮原话：\n<<<\n")
	b.WriteString(req.UserText)
	b.WriteString("\n>>>\n老师本轮回答（只作上下文，不能当学生原话）：\n<<<\n")
	b.WriteString(v2TruncateRunes(req.ReplyText, 3000))
	b.WriteString("\n>>>\n")
	if len(req.Citations) > 0 {
		raw, _ := json.Marshal(req.Citations)
		fmt.Fprintf(&b, "本轮引用：%s\n", v2TruncateRunes(string(raw), 1200))
	}
	if len(candidates) > 0 {
		type candidateView struct {
			ID            string   `json:"id"`
			CanonicalName string   `json:"canonical_name"`
			Aliases       []string `json:"aliases"`
			Course        string   `json:"course,omitempty"`
			CoreSummary   string   `json:"core_summary,omitempty"`
		}
		views := make([]candidateView, 0, len(candidates))
		for _, card := range candidates {
			views = append(views, candidateView{
				ID:            card.ID,
				CanonicalName: card.CanonicalName,
				Aliases:       card.Aliases,
				Course:        card.Course,
				CoreSummary:   v2TruncateRunes(card.CoreSummary, 180),
			})
		}
		raw, _ := json.Marshal(views)
		fmt.Fprintf(&b, "已有候选卡：%s\n", string(raw))
	} else {
		b.WriteString("已有候选卡：[]\n")
	}
	b.WriteString("请按系统要求输出 JSON。")
	return []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(strings.TrimSpace(b.String())),
	}
}

func v2ParseDistillConcepts(raw string) ([]v2DistillConcept, error) {
	jsonText, err := v2ExtractJSONValue(raw)
	if err != nil {
		return nil, fmt.Errorf("提炼结果解析失败: %w", err)
	}
	trimmed := strings.TrimSpace(jsonText)
	if strings.HasPrefix(trimmed, "[") {
		var list []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, fmt.Errorf("提炼结果解析失败: %w", err)
		}
		out := make([]v2DistillConcept, 0, len(list))
		for _, item := range list {
			concept, err := v2ParseDistillConceptRaw(item)
			if err != nil {
				return nil, err
			}
			out = append(out, concept)
		}
		return out, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &object); err != nil {
		return nil, fmt.Errorf("提炼结果解析失败: %w", err)
	}
	var out []v2DistillConcept
	for _, key := range []string{"concepts", "cards", "items", "updated_cards", "created_cards"} {
		rawList, ok := object[key]
		if !ok {
			continue
		}
		var list []json.RawMessage
		if err := json.Unmarshal(rawList, &list); err == nil {
			for _, item := range list {
				concept, parseErr := v2ParseDistillConceptRaw(item)
				if parseErr != nil {
					return nil, parseErr
				}
				out = append(out, concept)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	for _, key := range []string{"concept", "card"} {
		if rawCard, ok := object[key]; ok {
			if concept, parseErr := v2ParseDistillConceptRaw(rawCard); parseErr == nil {
				out = append(out, concept)
			}
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	concept, err := v2ParseDistillConceptRaw([]byte(trimmed))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(concept.CanonicalName) == "" && strings.TrimSpace(concept.ExistingCardID) == "" {
		return nil, nil
	}
	return []v2DistillConcept{concept}, nil
}

func v2ParseDistillProfileNote(raw string) string {
	jsonText, err := v2ExtractJSONValue(raw)
	if err != nil {
		return ""
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonText), &object); err != nil {
		return ""
	}
	return strings.TrimSpace(v2SanitizeCopy(v2RawString(object, "learner_profile_note", "profile_note")))
}

func v2ValidatedLearnerProfileNote(note string, req DistillRequest) string {
	note = strings.TrimSpace(v2SanitizeCopy(note))
	userText := strings.TrimSpace(req.UserText)
	if note == "" || userText == "" {
		return ""
	}
	if utf8.RuneCountInString(note) < 2 {
		return ""
	}
	if utf8.RuneCountInString(note) > 160 {
		note = v2TruncateRunes(note, 160)
	}
	userNorm := v2NormalizeForMatch(userText)
	noteNorm := v2NormalizeForMatch(note)
	replyNorm := v2NormalizeForMatch(req.ReplyText)
	if userNorm == "" || noteNorm == "" {
		return ""
	}
	if replyNorm != "" && strings.Contains(replyNorm, noteNorm) && !strings.Contains(userNorm, noteNorm) {
		return ""
	}
	if !v2HasSelfExpressionCue(userText) || !v2HasProfileFactCue(note) {
		return ""
	}
	if strings.Contains(userNorm, noteNorm) {
		return note
	}
	shared, total := v2TokenOverlapCounts(note, userText)
	if total == 0 || shared < 2 {
		return ""
	}
	if float64(shared)/float64(total) < 0.25 {
		return ""
	}
	return note
}

func v2HasSelfExpressionCue(text string) bool {
	for _, cue := range []string{"我", "本人", "自己", "平时", "日常", "习惯", "喜欢", "偏好", "爱听", "常用", "主要用", "在读"} {
		if strings.Contains(text, cue) {
			return true
		}
	}
	return false
}

func v2HasProfileFactCue(text string) bool {
	for _, cue := range []string{"平时", "日常", "习惯", "喜欢", "偏好", "爱听", "常用", "主要用", "准备", "目标", "基础", "专业", "工作", "背景", "语言", "打算", "方向", "面试", "在读", "初学", "入门", "零基础", "写", "程序员", "开发", "工程师", "使用"} {
		if strings.Contains(text, cue) {
			return true
		}
	}
	return false
}

func v2ParseDistillConceptRaw(raw []byte) (v2DistillConcept, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return v2DistillConcept{}, fmt.Errorf("提炼概念条目解析失败: %w", err)
	}
	concept := v2DistillConcept{
		Action:             strings.ToLower(v2RawString(fields, "action")),
		ExistingCardID:     v2RawString(fields, "existing_card_id", "card_id", "merge_into", "target_card_id"),
		CanonicalName:      v2RawString(fields, "canonical_name", "name", "title", "concept_name"),
		Aliases:            v2RawStrings(fields, "aliases", "alias"),
		Course:             v2RawString(fields, "course", "subject"),
		CoreSummary:        v2RawString(fields, "core_summary", "summary", "definition", "core"),
		Boundaries:         v2RawStrings(fields, "boundaries", "boundary", "conditions"),
		StudentParaphrased: v2RawBoolPtr(fields, "student_paraphrased", "user_paraphrased", "paraphrased", "has_user_understanding", "student_used_own_words"),
	}
	if concept.Action == "" {
		if concept.ExistingCardID != "" {
			concept.Action = "merge"
		} else {
			concept.Action = "create"
		}
	}
	if mergeFlag := v2RawBoolPtr(fields, "merge"); mergeFlag != nil && *mergeFlag {
		concept.Action = "merge"
	}
	concept.UserInsights = append(concept.UserInsights, v2RawStrings(fields, "user_insights", "user_understanding", "student_insights")...)
	concept.UserInsights = append(concept.UserInsights, v2RawStrings(fields, "user_insight", "student_insight", "paraphrase", "analogy", "user_paraphrase")...)

	if rawPitfalls, ok := fields["pitfalls"]; ok {
		concept.Pitfalls = v2ParseDistillPitfalls(rawPitfalls)
	} else if rawPitfall, ok := fields["pitfall"]; ok {
		concept.Pitfalls = v2ParseDistillPitfalls(rawPitfall)
	}
	if rawRelated, ok := fields["related_concepts"]; ok {
		concept.Related = v2ParseDistillRelations(rawRelated)
	} else if rawRelated, ok := fields["related"]; ok {
		concept.Related = v2ParseDistillRelations(rawRelated)
	} else if rawLinks, ok := fields["links"]; ok {
		concept.Related = v2ParseDistillRelations(rawLinks)
	}
	return concept, nil
}

func v2RawString(fields map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		var value flexString
		if err := json.Unmarshal(raw, &value); err == nil {
			if text := strings.TrimSpace(string(value)); text != "" {
				return text
			}
		}
	}
	return ""
}

func v2RawStrings(fields map[string]json.RawMessage, keys ...string) []string {
	var out []string
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			continue
		}
		if strings.HasPrefix(trimmed, `"`) {
			var text string
			if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			continue
		}
		for _, item := range list {
			itemText := strings.TrimSpace(string(item))
			if itemText == "" || itemText == "null" {
				continue
			}
			if strings.HasPrefix(itemText, `"`) {
				var text string
				if json.Unmarshal(item, &text) == nil && strings.TrimSpace(text) != "" {
					out = append(out, strings.TrimSpace(text))
				}
				continue
			}
			var obj map[string]json.RawMessage
			if json.Unmarshal(item, &obj) == nil {
				if text := v2RawString(obj, "text", "description", "title", "name", "content"); text != "" {
					out = append(out, text)
				}
			}
		}
	}
	return out
}

func v2RawBoolPtr(fields map[string]json.RawMessage, keys ...string) *bool {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			continue
		}
		var value bool
		if json.Unmarshal(raw, &value) == nil {
			copy := value
			return &copy
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			switch strings.ToLower(strings.TrimSpace(text)) {
			case "true", "1", "yes", "是":
				value = true
			case "false", "0", "no", "否":
				value = false
			default:
				continue
			}
			copy := value
			return &copy
		}
	}
	return nil
}

func v2ParseDistillPitfalls(raw json.RawMessage) []v2DistillPitfall {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
			return []v2DistillPitfall{{Description: strings.TrimSpace(text)}}
		}
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) == nil {
			list = []json.RawMessage{raw}
		} else {
			return nil
		}
	}
	out := make([]v2DistillPitfall, 0, len(list))
	for _, item := range list {
		itemText := strings.TrimSpace(string(item))
		if strings.HasPrefix(itemText, `"`) {
			var text string
			if json.Unmarshal(item, &text) == nil && strings.TrimSpace(text) != "" {
				out = append(out, v2DistillPitfall{Description: strings.TrimSpace(text)})
			}
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		desc := v2RawString(obj, "description", "text", "note", "pitfall", "title")
		if desc == "" {
			continue
		}
		resolved := false
		if flag := v2RawBoolPtr(obj, "resolved", "fixed", "mastered"); flag != nil {
			resolved = *flag
		}
		out = append(out, v2DistillPitfall{Description: desc, Resolved: resolved})
	}
	return out
}

func v2ParseDistillRelations(raw json.RawMessage) []v2DistillRelation {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
			return []v2DistillRelation{{Name: strings.TrimSpace(text), Relation: memory.RelationRelated}}
		}
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) == nil {
			list = []json.RawMessage{raw}
		} else {
			return nil
		}
	}
	out := make([]v2DistillRelation, 0, len(list))
	for _, item := range list {
		itemText := strings.TrimSpace(string(item))
		if strings.HasPrefix(itemText, `"`) {
			var text string
			if json.Unmarshal(item, &text) == nil && strings.TrimSpace(text) != "" {
				out = append(out, v2DistillRelation{Name: strings.TrimSpace(text), Relation: memory.RelationRelated})
			}
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		name := v2RawString(obj, "name", "title", "canonical_name", "concept", "target")
		targetID := v2RawString(obj, "target_card_id", "to_card_id", "card_id", "id")
		relationRaw := v2RawString(obj, "relation_type", "relation", "type")
		if name == "" && targetID == "" {
			continue
		}
		out = append(out, v2DistillRelation{
			Name:         name,
			TargetCardID: targetID,
			Relation:     v2NormalizeRelation(relationRaw),
		})
	}
	return out
}

func v2NormalizeRelation(raw string) memory.ConceptRelationType {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "prereq"), strings.Contains(s, "前置"), strings.Contains(s, "先修"), strings.Contains(s, "基础"):
		return memory.RelationPrerequisite
	case strings.Contains(s, "contrast"), strings.Contains(s, "易混"), strings.Contains(s, "对比"), strings.Contains(s, "区别"), strings.Contains(s, "混淆"):
		return memory.RelationContrast
	default:
		return memory.RelationRelated
	}
}

func v2ValidatedStudentInsights(concept v2DistillConcept, req DistillRequest, stamp string) []memory.ConceptInsight {
	var out []memory.ConceptInsight
	seen := map[string]bool{}
	for _, raw := range concept.UserInsights {
		text := v2GenuineStudentInsight(raw, req, concept.StudentParaphrased, concept)
		if text == "" {
			continue
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, memory.ConceptInsight{
			Text:       text,
			SessionID:  req.SessionID,
			RecordedAt: stamp,
		})
		if len(out) >= 2 {
			break
		}
	}
	return out
}

func v2GenuineStudentInsight(raw string, req DistillRequest, paraphrased *bool, concept v2DistillConcept) string {
	text := strings.TrimSpace(v2SanitizeCopy(raw))
	userText := strings.TrimSpace(req.UserText)
	if text == "" || userText == "" || utf8.RuneCountInString(text) < 4 {
		return ""
	}
	if paraphrased != nil && !*paraphrased {
		return ""
	}
	userNorm := v2NormalizeForMatch(userText)
	textNorm := v2NormalizeForMatch(text)
	replyNorm := v2NormalizeForMatch(req.ReplyText)
	if userNorm == "" || textNorm == "" {
		return ""
	}
	conceptNames := append([]string{concept.CanonicalName}, concept.Aliases...)
	for _, name := range conceptNames {
		if nameNorm := v2NormalizeForMatch(name); nameNorm != "" && textNorm == nameNorm {
			return ""
		}
	}
	if replyNorm != "" && strings.Contains(replyNorm, textNorm) && !strings.Contains(userNorm, textNorm) {
		return ""
	}
	if strings.Contains(userNorm, textNorm) {
		return text
	}
	shared, total := v2TokenOverlapCounts(text, userText)
	if total == 0 || shared == 0 {
		return ""
	}
	ratio := float64(shared) / float64(total)
	if paraphrased != nil && *paraphrased {
		if shared >= 2 && ratio >= 0.35 {
			return text
		}
		return ""
	}
	if shared >= 2 && ratio >= 0.50 {
		return text
	}
	return ""
}

func v2NormalizeForMatch(s string) string {
	var b strings.Builder
	for _, ru := range strings.ToLower(s) {
		if unicode.IsLetter(ru) || unicode.IsDigit(ru) {
			b.WriteRune(ru)
		}
	}
	return b.String()
}

func v2TokenOverlapCounts(candidate, reference string) (int, int) {
	candTokens := v2InsightShingles(candidate)
	if len(candTokens) == 0 {
		return 0, 0
	}
	refSet := map[string]bool{}
	for _, token := range v2InsightShingles(reference) {
		refSet[token] = true
	}
	shared := 0
	for _, token := range candTokens {
		if refSet[token] {
			shared++
		}
	}
	return shared, len(candTokens)
}

// v2InsightShingles extracts deduplicated ASCII/number words plus 2-rune CJK
// shingles so Chinese learner analogies are accurately matched even when a
// live model trims or slightly re-frames punctuation, without accepting
// unrelated teacher prose.
func v2InsightShingles(s string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(tok string) {
		if tok == "" || seen[tok] {
			return
		}
		seen[tok] = true
		out = append(out, tok)
	}

	var asciiBuf strings.Builder
	var hanRun []rune
	flushASCII := func() {
		if asciiBuf.Len() > 0 {
			add(asciiBuf.String())
			asciiBuf.Reset()
		}
	}
	flushHan := func() {
		if len(hanRun) == 1 {
			add(string(hanRun))
		} else if len(hanRun) >= 2 {
			for i := 0; i+1 < len(hanRun); i++ {
				add(string(hanRun[i : i+2]))
			}
		}
		hanRun = hanRun[:0]
	}

	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			hanRun = append(hanRun, r)
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			flushHan()
			asciiBuf.WriteRune(r)
		default:
			flushASCII()
			flushHan()
		}
	}
	flushASCII()
	flushHan()
	return out
}

func v2CleanStringList(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		trimmed := strings.TrimSpace(v2SanitizeCopy(value))
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func v2BuildDistillPitfalls(values []v2DistillPitfall, sessionID, stamp string) []memory.ConceptPitfall {
	seen := map[string]bool{}
	var out []memory.ConceptPitfall
	for _, value := range values {
		desc := strings.TrimSpace(v2SanitizeCopy(value.Description))
		if desc == "" {
			continue
		}
		key := strings.ToLower(desc)
		if seen[key] {
			continue
		}
		seen[key] = true
		pitfall := memory.ConceptPitfall{
			Description: desc,
			Resolved:    value.Resolved,
			SessionID:   sessionID,
			CreatedAt:   stamp,
		}
		if value.Resolved {
			pitfall.ResolvedAt = stamp
		}
		out = append(out, pitfall)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func v2BuildConceptSources(req DistillRequest) []memory.ConceptSourceRef {
	var out []memory.ConceptSourceRef
	seen := map[string]bool{}
	add := func(ref memory.ConceptSourceRef) {
		ref.SessionID = strings.TrimSpace(ref.SessionID)
		ref.FileID = strings.TrimSpace(ref.FileID)
		ref.FileName = strings.TrimSpace(ref.FileName)
		ref.PageRange = strings.TrimSpace(ref.PageRange)
		ref.URL = strings.TrimSpace(ref.URL)
		ref.Note = strings.TrimSpace(v2SanitizeCopy(ref.Note))
		if ref.SessionID == "" && ref.FileID == "" && ref.FileName == "" && ref.PageRange == "" && ref.URL == "" && ref.Note == "" {
			return
		}
		key := strings.Join([]string{ref.SessionID, ref.FileID, ref.FileName, ref.PageRange, ref.URL, ref.Note}, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ref)
	}

	base := memory.ConceptSourceRef{
		SessionID: req.SessionID,
		FileID:    req.FileID,
		FileName:  req.FileName,
		Note:      "本轮对话",
	}
	if req.Page > 0 {
		base.PageRange = strconv.Itoa(req.Page)
	}
	add(base)
	for _, citation := range req.Citations {
		page := citation.Page
		if page <= 0 {
			page = req.Page
		}
		ref := memory.ConceptSourceRef{
			SessionID: req.SessionID,
			FileID:    req.FileID,
			FileName:  req.FileName,
			URL:       citation.URL,
			Note:      citation.Label,
		}
		if page > 0 {
			ref.PageRange = strconv.Itoa(page)
		}
		add(ref)
	}
	return out
}

func v2RegisterCardName(index map[string]string, card memory.ConceptCard) {
	for _, name := range append([]string{card.CanonicalName}, card.Aliases...) {
		key := v2CardNameKey(name)
		if key == "" {
			continue
		}
		if _, exists := index[key]; !exists {
			index[key] = card.ID
		}
	}
}

func v2CardNameKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(name)), " "))
}
