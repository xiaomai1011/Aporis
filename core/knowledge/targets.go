package knowledge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// DefaultLazyChunkThreshold 是短讲义与长教材的默认切片分界。
const DefaultLazyChunkThreshold = 6

// ChapterOutline 是一级懒展开产生的章节目录项。
type ChapterOutline struct {
	Chapter               string                      `json:"chapter"`
	ChunkIDs              []string                    `json:"chunk_ids"`
	PageRange             string                      `json:"page_range"`
	ExpansionState        memory.TargetExpansionState `json:"expansion_state"`
	GapNote               string                      `json:"gap_note"`
	TargetCount           int                         `json:"target_count"`
	OriginalQuestionCount int                         `json:"original_question_count"`
}

// OutlineResult 是资料一级大纲与目标持久化后的结果。
type OutlineResult struct {
	Source             memory.Source           `json:"source"`
	Chapters           []ChapterOutline        `json:"chapters"`
	Targets            []memory.LearningTarget `json:"targets"`
	UnreliableChunkIDs []string                `json:"unreliable_chunk_ids"`
	Warnings           []string                `json:"warnings"`
	AutoExpanded       bool                    `json:"auto_expanded"`
}

// TargetExpandOptions 控制章节动作级目标的展开与缓存行为。
type TargetExpandOptions struct {
	MaxTargetsPerChapter int
	AgentSpec            string
	ForceReexpand        bool
	AutoExpandShort      bool
	LazyThreshold        int
}

func (o TargetExpandOptions) normalized() TargetExpandOptions {
	if o.MaxTargetsPerChapter <= 0 {
		o.MaxTargetsPerChapter = DefaultMaxPoints
	}
	if o.LazyThreshold <= 0 {
		o.LazyThreshold = DefaultLazyChunkThreshold
	}
	return o
}

type questionCandidate struct {
	Chapter       string
	ChunkID       string
	ChunkSeq      int
	PageNo        int
	QuestionNo    string
	Question      string
	RawText       string
	SourceLocator string
}

type chapterGroup struct {
	chapter        string
	chunks         []memory.Chunk
	reliableChunks []memory.Chunk
	badChunks      []memory.Chunk
	gapNotes       []string
	outline        ChapterOutline
}

type sourceReliabilityMeta struct {
	emptyPageCount int
	emptyPages     map[int]bool
	warnings       []string
	globalNote     string
}

type targetDraft struct {
	Target   memory.LearningTarget
	ChunkSeq int
}

type rawExpansionEnvelope struct {
	Subject         string               `json:"subject"`
	ExpansionState  string               `json:"expansion_state"`
	GapNote         string               `json:"gap_note"`
	Targets         []rawExpansionTarget `json:"targets"`
	LearningTargets []rawExpansionTarget `json:"learning_targets"`
	Items           []rawExpansionTarget `json:"items"`
}

type rawExpansionTarget struct {
	Title            string               `json:"title"`
	ActionGoal       string               `json:"action_goal"`
	Conditions       []string             `json:"conditions"`
	Pitfalls         string               `json:"pitfalls"`
	ShortExample     string               `json:"short_example"`
	SourceLocator    string               `json:"source_locator"`
	OriginTag        string               `json:"origin_tag"`
	ExpansionState   string               `json:"expansion_state"`
	GapNote          string               `json:"gap_note"`
	ChunkSeq         int                  `json:"chunk_seq"`
	OriginalQuestion *rawOriginalQuestion `json:"original_question"`
}

type rawOriginalQuestion struct {
	QuestionNo    string `json:"question_no"`
	Question      string `json:"question"`
	Stem          string `json:"stem"`
	Answer        string `json:"answer"`
	SourceLocator string `json:"source_locator"`
	Locator       string `json:"locator"`
	PageNo        int    `json:"page_no"`
	RawText       string `json:"raw_text"`
}

type flexString string

type flexStringSlice []string

type flexInt int

type flexBool bool

func flexJSONValueText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := strings.TrimSpace(flexJSONValueText(item)); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "；")
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			if text := strings.TrimSpace(flexJSONValueText(typed[key])); text != "" {
				parts = append(parts, key+"："+text)
			}
		}
		return strings.Join(parts, "；")
	default:
		encoded, err := json.Marshal(typed)
		if err == nil {
			return string(encoded)
		}
		return fmt.Sprint(typed)
	}
}

func (value *flexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*value = ""
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*value = flexString(text)
		return nil
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*value = flexString(flexJSONValueText(decoded))
	return nil
}

func (value *flexStringSlice) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*value = nil
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			*value = nil
		} else {
			*value = []string{text}
		}
		return nil
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if items, ok := decoded.([]any); ok {
		result := make([]string, 0, len(items))
		for _, item := range items {
			if text := strings.TrimSpace(flexJSONValueText(item)); text != "" {
				result = append(result, text)
			}
		}
		if len(result) == 0 {
			*value = nil
		} else {
			*value = result
		}
		return nil
	}
	text := strings.TrimSpace(flexJSONValueText(decoded))
	if text == "" {
		*value = nil
	} else {
		*value = []string{text}
	}
	return nil
}

func (value *flexInt) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*value = 0
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			*value = 0
			return nil
		}
		number, err := strconv.Atoi(text)
		if err != nil {
			return err
		}
		*value = flexInt(number)
		return nil
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if items, ok := decoded.([]any); ok && len(items) == 1 {
		decoded = items[0]
	}
	switch typed := decoded.(type) {
	case nil:
		*value = 0
		return nil
	case float64:
		number := int(typed)
		if typed != float64(number) {
			return fmt.Errorf("数字 %v 不是整数", typed)
		}
		*value = flexInt(number)
		return nil
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return err
		}
		*value = flexInt(number)
		return nil
	default:
		return fmt.Errorf("无法把 %T 解析为整数", decoded)
	}
}

func (value *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*value = false
		return nil
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if items, ok := decoded.([]any); ok && len(items) == 1 {
		decoded = items[0]
	}
	switch typed := decoded.(type) {
	case nil:
		*value = false
		return nil
	case bool:
		*value = flexBool(typed)
		return nil
	case float64:
		switch typed {
		case 0:
			*value = false
			return nil
		case 1:
			*value = true
			return nil
		default:
			return fmt.Errorf("无法把数字 %v 解析为布尔值", typed)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "", "false", "0":
			*value = false
			return nil
		case "true", "1":
			*value = true
			return nil
		default:
			return fmt.Errorf("无法把 %q 解析为布尔值", typed)
		}
	default:
		return fmt.Errorf("无法把 %T 解析为布尔值", decoded)
	}
}

func (raw *rawExpansionEnvelope) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Subject         flexString           `json:"subject"`
		ExpansionState  flexString           `json:"expansion_state"`
		GapNote         flexString           `json:"gap_note"`
		Targets         []rawExpansionTarget `json:"targets"`
		LearningTargets []rawExpansionTarget `json:"learning_targets"`
		Items           []rawExpansionTarget `json:"items"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	raw.Subject = string(decoded.Subject)
	raw.ExpansionState = string(decoded.ExpansionState)
	raw.GapNote = string(decoded.GapNote)
	raw.Targets = decoded.Targets
	raw.LearningTargets = decoded.LearningTargets
	raw.Items = decoded.Items
	return nil
}

func (raw *rawExpansionTarget) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Title            flexString           `json:"title"`
		ActionGoal       flexString           `json:"action_goal"`
		Conditions       flexStringSlice      `json:"conditions"`
		Pitfalls         flexString           `json:"pitfalls"`
		ShortExample     flexString           `json:"short_example"`
		SourceLocator    flexString           `json:"source_locator"`
		OriginTag        flexString           `json:"origin_tag"`
		ExpansionState   flexString           `json:"expansion_state"`
		GapNote          flexString           `json:"gap_note"`
		ChunkSeq         flexInt              `json:"chunk_seq"`
		OriginalQuestion *rawOriginalQuestion `json:"original_question"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	raw.Title = string(decoded.Title)
	raw.ActionGoal = string(decoded.ActionGoal)
	raw.Conditions = []string(decoded.Conditions)
	raw.Pitfalls = string(decoded.Pitfalls)
	raw.ShortExample = string(decoded.ShortExample)
	raw.SourceLocator = string(decoded.SourceLocator)
	raw.OriginTag = string(decoded.OriginTag)
	raw.ExpansionState = string(decoded.ExpansionState)
	raw.GapNote = string(decoded.GapNote)
	raw.ChunkSeq = int(decoded.ChunkSeq)
	raw.OriginalQuestion = decoded.OriginalQuestion
	return nil
}

func (raw *rawOriginalQuestion) UnmarshalJSON(data []byte) error {
	var decoded struct {
		QuestionNo    flexString `json:"question_no"`
		Question      flexString `json:"question"`
		Stem          flexString `json:"stem"`
		Answer        flexString `json:"answer"`
		SourceLocator flexString `json:"source_locator"`
		Locator       flexString `json:"locator"`
		PageNo        flexInt    `json:"page_no"`
		RawText       flexString `json:"raw_text"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	raw.QuestionNo = string(decoded.QuestionNo)
	raw.Question = string(decoded.Question)
	raw.Stem = string(decoded.Stem)
	raw.Answer = string(decoded.Answer)
	raw.SourceLocator = string(decoded.SourceLocator)
	raw.Locator = string(decoded.Locator)
	raw.PageNo = int(decoded.PageNo)
	raw.RawText = string(decoded.RawText)
	return nil
}

var (
	reExplicitQuestion      = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?(?:【\s*)?(原题|题目|例题|习题|练习|例|问题|question|q)(?:\s*】)?\s*(?:第\s*)?([0-9]+(?:\.[0-9]+)*|[一二三四五六七八九十]+)?\s*(?:题)?\s*[.．、:：)）\-]?\s*(.*?)\s*$`)
	reNumberedQuestion      = regexp.MustCompile(`^\s*(?:[-*]\s+)?(?:第\s*)?([0-9]+(?:\.[0-9]+)*|[一二三四五六七八九十]+)\s*(?:题)?\s*[.．、:：)）]\s*(.+?)\s*$`)
	reParenthesizedQuestion = regexp.MustCompile(`^\s*[（(]([0-9]+(?:\.[0-9]+)*|[一二三四五六七八九十]+)[）)]\s*(.+?)\s*$`)
	reTaskLead              = regexp.MustCompile(`^(?:求|计算|判断|说明|比较|预测|分析|选择|简述|解释|写出|证明|列出|给出|回答|试述|论证|推导|确定)`)
	rePageMention           = regexp.MustCompile(`(?i)(?:第\s*([0-9]+)\s*页|page\s*([0-9]+))`)
	rePageOnlyLine          = regexp.MustCompile(`^(?:第\s*[0-9]+\s*[章节页]|[0-9]+(?:\s*[.、)）])?)$`)
	reMarkdownHeading       = regexp.MustCompile(`^\s{0,3}#{1,6}(?:\s|$)`)
	reLocatorOnlyHeading    = regexp.MustCompile(`(?i)^L[0-9]+(?:-L?[0-9]+)?$`)
	reEnglishCitationNeed   = regexp.MustCompile(`(?i)(?:cite\s+(?:the\s+|a\s+)?page(?:\s+number)?|page\s+citation|cite\s+(?:the\s+|a\s+)?source|to\s+be\s+verified)`)
)

// BuildSourceOutline 构建一级章节目录、保存粗粒度目标并扫描资料原题候选。
// 对短讲义可在一次调用中自动完成可靠的二级动作级展开。
func (e *Extractor) BuildSourceOutline(ctx context.Context, store *memory.Store, src memory.Source, chunks []memory.Chunk, opts TargetExpandOptions) (*OutlineResult, error) {
	if store == nil {
		return nil, errors.New("记忆库 store 不能为空")
	}
	if len(chunks) == 0 {
		return nil, errors.New("资料切片不能为空，无法构建章节目录")
	}
	opts = opts.normalized()

	savedSrc, err := resolveOrSaveOutlineSource(store, src)
	if err != nil {
		return nil, err
	}
	preparedChunks := prepareChunksForSource(chunks, savedSrc.ID)
	existingChunks, listErr := store.ListChunks(savedSrc.ID)
	if listErr != nil || !sameSavedChunks(existingChunks, preparedChunks) {
		if err := store.SaveChunks(savedSrc.ID, preparedChunks); err != nil {
			return nil, fmt.Errorf("保存资料切片失败: %w", err)
		}
	}
	savedChunks, err := store.ListChunks(savedSrc.ID)
	if err != nil {
		return nil, fmt.Errorf("读取已保存切片失败: %w", err)
	}

	groups, warnings := buildChapterGroups(savedChunks, savedSrc.MetadataJSON)
	result := &OutlineResult{
		Source:   savedSrc,
		Warnings: uniqueStrings(warnings),
	}
	existing, err := store.ListLearningTargets(memory.TargetFilter{SourceID: savedSrc.ID})
	if err != nil {
		return nil, fmt.Errorf("读取已有学习目标失败: %w", err)
	}

	// PDF 的章节标题通常只有页码。复用导入时生成的知识点，无需逐页再次调用模型。
	if savedSrc.SourceType == ingest.TypePDF {
		if err := seedPDFTargets(store, savedSrc, groups, &existing); err != nil {
			return nil, err
		}
	}
	for _, group := range groups {
		if err := reconcileOutlineChapter(store, savedSrc, group, &existing); err != nil {
			return nil, err
		}
	}

	autoRequested := opts.AutoExpandShort && len(savedChunks) <= opts.LazyThreshold
	expandedAny := false
	if autoRequested {
		for _, group := range groups {
			if len(group.reliableChunks) == 0 {
				continue
			}
			expanded, expandWarnings, err := e.expandChapterOnStore(ctx, store, savedSrc, group.chapter, opts)
			if err != nil {
				return nil, err
			}
			result.Warnings = append(result.Warnings, expandWarnings...)
			for _, target := range expanded {
				if target.ExpansionState == memory.ExpansionExpanded {
					expandedAny = true
					break
				}
			}
		}
	}
	result.AutoExpanded = autoRequested && expandedAny

	allTargets, err := store.ListLearningTargets(memory.TargetFilter{SourceID: savedSrc.ID})
	if err != nil {
		return nil, fmt.Errorf("读取章节学习目标失败: %w", err)
	}
	allTargets = currentTargets(allTargets)
	result.Targets = targetsInChapterOrder(allTargets, groups)
	result.Chapters, result.UnreliableChunkIDs = finalizeChapterOutlines(groups, allTargets)
	result.Warnings = uniqueStrings(result.Warnings)
	return result, nil
}

// ExpandChapterTargets 将指定章节展开为动作级学习目标并缓存结果。
func (e *Extractor) ExpandChapterTargets(ctx context.Context, store *memory.Store, sourceID, chapter string, opts TargetExpandOptions) ([]memory.LearningTarget, error) {
	if store == nil {
		return nil, errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(sourceID) == "" {
		return nil, errors.New("展开章节目标缺少 source_id")
	}
	if strings.TrimSpace(chapter) == "" {
		return nil, errors.New("展开章节目标缺少章节名")
	}
	src, err := store.GetSource(sourceID)
	if err != nil {
		return nil, fmt.Errorf("读取资料失败: %w", err)
	}
	targets, _, err := e.expandChapterOnStore(ctx, store, src, chapter, opts)
	return targets, err
}

func (e *Extractor) expandChapterOnStore(ctx context.Context, store *memory.Store, src memory.Source, chapter string, opts TargetExpandOptions) ([]memory.LearningTarget, []string, error) {
	opts = opts.normalized()
	chunks, err := store.ListChunks(src.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("读取章节切片失败: %w", err)
	}
	groups, _ := buildChapterGroups(chunks, src.MetadataJSON)
	group := findChapterGroup(groups, chapter)
	if group == nil {
		return nil, nil, fmt.Errorf("资料 %q 中未找到章节 %q", src.ID, chapter)
	}
	chapter = group.chapter

	allTargets, err := store.ListLearningTargets(memory.TargetFilter{SourceID: src.ID})
	if err != nil {
		return nil, nil, fmt.Errorf("读取章节已有目标失败: %w", err)
	}
	cached := currentChapterTargets(allTargets, chapter, memory.ExpansionExpanded)
	if len(cached) > 0 && !opts.ForceReexpand {
		return sortChapterTargets(filterChapterTargets(currentTargets(allTargets), chapter)), nil, nil
	}

	if len(group.reliableChunks) == 0 {
		existing := currentTargets(allTargets)
		for _, target := range existing {
			if !sameChapter(target.Chapter, chapter) || target.OriginalQuestion != nil {
				continue
			}
			if target.ExpansionState != memory.ExpansionCoarse && target.ExpansionState != memory.ExpansionExpanded {
				continue
			}
			target.Status = memory.TargetArchived
			if _, err := store.UpdateLearningTargetMeta(target); err != nil {
				return nil, nil, fmt.Errorf("归档不可靠章节旧目标失败: %w", err)
			}
		}
		if err := ensureUnreliableChapterTargets(store, src, group, &existing); err != nil {
			return nil, nil, err
		}
		reloaded, err := store.ListLearningTargets(memory.TargetFilter{SourceID: src.ID})
		if err != nil {
			return nil, nil, err
		}
		return sortChapterTargets(filterChapterTargets(currentTargets(reloaded), chapter)), nil, nil
	}
	if e == nil || e.provider == nil {
		return nil, nil, errors.New("学习目标展开器未配置模型供应商 provider")
	}

	drafts, warnings, err := e.generateChapterTargets(ctx, src, group, opts)
	if err != nil {
		return nil, nil, err
	}
	if err := reconcileExpandedChapter(store, src, group, drafts, opts); err != nil {
		return nil, nil, err
	}
	reloaded, err := store.ListLearningTargets(memory.TargetFilter{SourceID: src.ID})
	if err != nil {
		return nil, nil, fmt.Errorf("读取展开后的学习目标失败: %w", err)
	}
	return sortChapterTargets(filterChapterTargets(currentTargets(reloaded), chapter)), warnings, nil
}

// MigrateSourceRevision 重新抽取修订资料并迁移目标语义版本。
// 对标题或位置可匹配的目标沿用原 ID，以便内存层准确识别语义指纹变化。
func (e *Extractor) MigrateSourceRevision(ctx context.Context, store *memory.Store, updatedSrc memory.Source, newChunks []memory.Chunk, opts TargetExpandOptions) (memory.SourceRevisionMigrationResult, error) {
	var result memory.SourceRevisionMigrationResult
	if store == nil {
		return result, errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(updatedSrc.ID) == "" {
		return result, errors.New("资料修订迁移缺少 source_id")
	}
	if len(newChunks) == 0 {
		return result, errors.New("修订资料切片不能为空")
	}
	opts = opts.normalized()

	existingSrc, err := store.GetSource(updatedSrc.ID)
	if err != nil {
		return result, fmt.Errorf("读取待修订资料失败: %w", err)
	}
	effectiveSrc := mergeSourceForExtraction(existingSrc, updatedSrc)
	preparedChunks := prepareChunksForSource(newChunks, existingSrc.ID)
	preparedChunks = assignChunkIDs(preparedChunks)
	groups, _ := buildChapterGroups(preparedChunks, effectiveSrc.MetadataJSON)

	drafts := make([]targetDraft, 0)
	for _, group := range groups {
		if len(group.reliableChunks) == 0 {
			drafts = append(drafts, unreliableDraftsForGroup(effectiveSrc, group)...)
			continue
		}
		if e == nil || e.provider == nil {
			return result, errors.New("资料修订迁移未配置模型供应商 provider")
		}
		generated, _, err := e.generateChapterTargets(ctx, effectiveSrc, group, opts)
		if err != nil {
			return result, err
		}
		drafts = append(drafts, generated...)
	}
	if len(drafts) == 0 {
		return result, errors.New("修订资料没有生成任何可迁移的学习目标")
	}

	if err := store.SaveChunks(existingSrc.ID, preparedChunks); err != nil {
		return result, fmt.Errorf("保存修订后的切片失败: %w", err)
	}
	savedChunks, err := store.ListChunks(existingSrc.ID)
	if err != nil {
		return result, fmt.Errorf("读取修订后的切片失败: %w", err)
	}
	drafts = materializeDraftChunkIDs(drafts, savedChunks, groups)

	updates := make([]memory.LearningTarget, len(drafts))
	for i := range drafts {
		updates[i] = drafts[i].Target
		updates[i].SourceID = existingSrc.ID
	}
	oldTargets, err := store.ListLearningTargets(memory.TargetFilter{SourceID: existingSrc.ID})
	if err != nil {
		return result, fmt.Errorf("读取旧版学习目标失败: %w", err)
	}
	updates = assignMigrationTargetIDs(oldTargets, updates)

	for i := range updates {
		if updates[i].ExpansionState != memory.ExpansionExpanded {
			continue
		}
		if updates[i].KPID != "" {
			if kp, err := store.GetKnowledgePoint(updates[i].KPID); err == nil && kp.SourceID == existingSrc.ID {
				continue
			}
			updates[i].KPID = ""
		}
		kpID, err := ensureExpandedTargetKP(store, effectiveSrc, updates[i])
		if err != nil {
			return result, err
		}
		updates[i].KPID = kpID
	}

	result, err = store.MigrateSourceRevisionTx(memory.SourceRevisionMigrationInput{
		SourceID: existingSrc.ID,
		Source:   updatedSrc,
		Targets:  updates,
	})
	if err != nil {
		return result, fmt.Errorf("迁移资料修订目标失败: %w", err)
	}
	if err := archiveSupersededOutlinePlaceholders(store, existingSrc.ID, updates); err != nil {
		return result, err
	}
	return result, nil
}

// AddManualTarget 新增一个学生手动创建的学习目标。
func AddManualTarget(store *memory.Store, target memory.LearningTarget) (memory.LearningTarget, error) {
	if store == nil {
		return target, errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(target.Title) == "" && strings.TrimSpace(target.ActionGoal) == "" {
		return target, errors.New("手动学习目标至少需要标题或动作目标")
	}
	if target.ExpansionState == "" {
		target.ExpansionState = memory.ExpansionExpanded
	}
	if target.OriginTag == "" {
		target.OriginTag = memory.OriginTagExtracted
	}
	saved, err := store.SaveLearningTarget(target)
	if err != nil {
		return target, fmt.Errorf("保存手动学习目标失败: %w", err)
	}
	return saved, nil
}

// RenameOrUpdateTarget 更新目标展示信息与动作内容。
// bumpSemantic=false 时仅更新元数据并保留语义版本；实质改动动作或条件时传 true。
func RenameOrUpdateTarget(store *memory.Store, targetID, title, actionGoal string, conditions []string, pitfalls, shortExample string, bumpSemantic bool) (memory.LearningTarget, error) {
	if store == nil {
		return memory.LearningTarget{}, errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(targetID) == "" {
		return memory.LearningTarget{}, errors.New("更新学习目标缺少 target_id")
	}
	target, err := store.GetLearningTarget(targetID)
	if err != nil {
		return target, fmt.Errorf("读取学习目标失败: %w", err)
	}
	target.Title = strings.TrimSpace(title)
	target.ActionGoal = strings.TrimSpace(actionGoal)
	if conditions != nil {
		target.Conditions = append([]string{}, conditions...)
	}
	target.Pitfalls = strings.TrimSpace(pitfalls)
	target.ShortExample = strings.TrimSpace(shortExample)
	if bumpSemantic {
		target, err = store.UpdateLearningTargetContent(target)
	} else {
		target, err = store.UpdateLearningTargetMeta(target)
	}
	if err != nil {
		return target, fmt.Errorf("更新学习目标失败: %w", err)
	}
	return target, nil
}

// MergeTargets 将 mergeID 合并到 keepID，并拼接两处出处定位。
func MergeTargets(store *memory.Store, keepID, mergeID string) error {
	if store == nil {
		return errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(keepID) == "" || strings.TrimSpace(mergeID) == "" {
		return errors.New("合并学习目标需要 keepID 与 mergeID")
	}
	if keepID == mergeID {
		return errors.New("不能将学习目标并入自身")
	}
	keep, err := store.GetLearningTarget(keepID)
	if err != nil {
		return fmt.Errorf("读取保留目标失败: %w", err)
	}
	merged, err := store.GetLearningTarget(mergeID)
	if err != nil {
		return fmt.Errorf("读取待合并目标失败: %w", err)
	}
	keep.SourceLocator = mergeLocatorText(keep.SourceLocator, merged.SourceLocator)
	if _, err := store.UpdateLearningTargetMeta(keep); err != nil {
		return fmt.Errorf("拼接合并目标出处失败: %w", err)
	}
	if err := store.MergeLearningTargets(keepID, mergeID); err != nil {
		return fmt.Errorf("合并学习目标失败: %w", err)
	}
	return nil
}

// SkipTarget 将目标标为跳过，并把原因保存在个人备注中，不改变语义版本。
func SkipTarget(store *memory.Store, targetID, reason string) error {
	if store == nil {
		return errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(targetID) == "" {
		return errors.New("跳过学习目标缺少 target_id")
	}
	target, err := store.GetLearningTarget(targetID)
	if err != nil {
		return fmt.Errorf("读取待跳过目标失败: %w", err)
	}
	target.Status = memory.TargetSkipped
	if note := strings.TrimSpace(reason); note != "" {
		entry := "跳过原因：" + note
		if strings.TrimSpace(target.PersonalNote) == "" {
			target.PersonalNote = entry
		} else if !strings.Contains(target.PersonalNote, entry) {
			target.PersonalNote = strings.TrimSpace(target.PersonalNote) + "\n" + entry
		}
	}
	if _, err := store.UpdateLearningTargetMeta(target); err != nil {
		return fmt.Errorf("跳过学习目标失败: %w", err)
	}
	return nil
}

// SetTargetOriginTag 显式设置目标来源标签，不改变语义版本。
func SetTargetOriginTag(store *memory.Store, targetID string, tag memory.TargetOriginTag) error {
	if store == nil {
		return errors.New("记忆库 store 不能为空")
	}
	if strings.TrimSpace(targetID) == "" {
		return errors.New("设置目标来源标签缺少 target_id")
	}
	if !memory.ValidTargetOriginTag(tag) {
		return fmt.Errorf("非法目标来源标签: %q", tag)
	}
	target, err := store.GetLearningTarget(targetID)
	if err != nil {
		return fmt.Errorf("读取学习目标失败: %w", err)
	}
	target.OriginTag = tag
	if _, err := store.UpdateLearningTargetMeta(target); err != nil {
		return fmt.Errorf("设置目标来源标签失败: %w", err)
	}
	return nil
}

func resolveOrSaveOutlineSource(store *memory.Store, src memory.Source) (memory.Source, error) {
	if strings.TrimSpace(src.ID) != "" {
		existing, err := store.GetSource(src.ID)
		if err == nil {
			return existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return src, fmt.Errorf("读取资料失败: %w", err)
		}
	}
	saved, err := store.SaveSource(src)
	if err != nil {
		return src, fmt.Errorf("保存资料失败: %w", err)
	}
	return saved, nil
}

func prepareChunksForSource(chunks []memory.Chunk, sourceID string) []memory.Chunk {
	out := make([]memory.Chunk, len(chunks))
	copy(out, chunks)
	for i := range out {
		out[i].SourceID = sourceID
		if out[i].Seq <= 0 {
			out[i].Seq = i + 1
		}
	}
	return out
}

func sameSavedChunks(existing, incoming []memory.Chunk) bool {
	if len(existing) != len(incoming) || len(incoming) == 0 {
		return false
	}
	bySeq := make(map[int]memory.Chunk, len(existing))
	for _, ch := range existing {
		bySeq[ch.Seq] = ch
	}
	for _, ch := range incoming {
		old, ok := bySeq[ch.Seq]
		if !ok ||
			old.Heading != ch.Heading ||
			old.PageNo != ch.PageNo ||
			old.StartLine != ch.StartLine ||
			old.EndLine != ch.EndLine ||
			old.Content != ch.Content {
			return false
		}
	}
	return true
}

func mergeSourceForExtraction(existing, updated memory.Source) memory.Source {
	out := existing
	if updated.Title != "" {
		out.Title = updated.Title
	}
	if updated.SourceType != "" {
		out.SourceType = updated.SourceType
	}
	if updated.OriginPath != "" {
		out.OriginPath = updated.OriginPath
	}
	if updated.ContentHash != "" {
		out.ContentHash = updated.ContentHash
	}
	if updated.Subject != "" {
		out.Subject = updated.Subject
	}
	if updated.MetadataJSON != "" {
		out.MetadataJSON = updated.MetadataJSON
	}
	return out
}

func buildChapterGroups(chunks []memory.Chunk, sourceMetadata string) ([]*chapterGroup, []string) {
	ordered := sortedChunks(chunks)
	meta := parseSourceReliabilityMeta(sourceMetadata)
	warnings := append([]string(nil), meta.warnings...)
	globalMetaGap := ""
	if meta.emptyPageCount > 0 {
		globalMetaGap = fmt.Sprintf("资料元数据报告有 %d 个空页或扫描页，相关页面无法可靠解析", meta.emptyPageCount)
		warnings = append(warnings, globalMetaGap)
	}
	if meta.globalNote != "" {
		globalMetaGap = uniqueJoin([]string{globalMetaGap, meta.globalNote}, "；")
	}

	groups := make([]*chapterGroup, 0)
	byChapter := map[string]*chapterGroup{}
	unreliableSet := map[string]bool{}
	for i, ch := range ordered {
		chapter := topLevelChapter(ch)
		group := byChapter[chapter]
		if group == nil {
			group = &chapterGroup{chapter: chapter}
			if globalMetaGap != "" {
				group.gapNotes = append(group.gapNotes, globalMetaGap)
			}
			byChapter[chapter] = group
			groups = append(groups, group)
		}
		group.chunks = append(group.chunks, ch)
		unreliable, reason := detectUnreliableChunk(ch, meta)
		if unreliable {
			group.badChunks = append(group.badChunks, ch)
			if reason == "" {
				reason = "片段信息残缺，无法确定可靠的学习目标或评分依据"
			}
			group.gapNotes = append(group.gapNotes, reason)
			if ch.ID != "" && !unreliableSet[ch.ID] {
				unreliableSet[ch.ID] = true
				warnings = append(warnings, fmt.Sprintf("切片 %q（%s）解析不可靠：%s", ch.ID, effectiveSeqLabel(ch, i), reason))
			}
			continue
		}
		group.reliableChunks = append(group.reliableChunks, ch)
	}

	for _, group := range groups {
		ids := make([]string, 0, len(group.chunks))
		for _, ch := range group.chunks {
			if ch.ID != "" {
				ids = append(ids, ch.ID)
			}
		}
		state := memory.ExpansionCoarse
		if len(group.reliableChunks) == 0 {
			state = memory.ExpansionUnreliable
		}
		group.outline = ChapterOutline{
			Chapter:        group.chapter,
			ChunkIDs:       ids,
			PageRange:      chapterRangeText(group.chunks),
			ExpansionState: state,
			GapNote:        uniqueJoin(group.gapNotes, "；"),
		}
	}
	return groups, uniqueStrings(warnings)
}

func parseSourceReliabilityMeta(raw string) sourceReliabilityMeta {
	meta := sourceReliabilityMeta{emptyPages: map[int]bool{}}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return meta
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		if hasReliabilityMarker(trimmed) {
			meta.globalNote = "资料元数据报告解析异常，片段可靠性不足"
			meta.warnings = append(meta.warnings, meta.globalNote)
		}
		return meta
	}

	if value, ok := obj["empty_pages"]; ok {
		switch typed := value.(type) {
		case float64:
			if typed > 0 {
				meta.emptyPageCount = int(typed)
			}
		case []any:
			for _, item := range typed {
				if page, ok := anyInt(item); ok && page > 0 {
					meta.emptyPages[page] = true
				}
			}
			if len(meta.emptyPages) > 0 {
				meta.emptyPageCount = len(meta.emptyPages)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil && n > 0 {
				meta.emptyPageCount = n
			}
		}
	}
	appendWarnings := func(value any) {
		switch typed := value.(type) {
		case string:
			if w := strings.TrimSpace(typed); w != "" {
				meta.warnings = append(meta.warnings, w)
			}
		case []any:
			for _, item := range typed {
				if w, ok := item.(string); ok && strings.TrimSpace(w) != "" {
					meta.warnings = append(meta.warnings, strings.TrimSpace(w))
				}
			}
		}
	}
	appendWarnings(obj["warnings"])
	appendWarnings(obj["warning"])

	for _, key := range []string{"unreliable", "corrupted", "ocr_failed", "scan_failed"} {
		if value, ok := obj[key].(bool); ok && value {
			meta.globalNote = "资料元数据报告解析不可靠，不能据此生成可靠评分依据"
			meta.warnings = append(meta.warnings, meta.globalNote)
		}
	}
	if value, ok := obj["scan_pages"]; ok {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				if page, ok := anyInt(item); ok && page > 0 {
					meta.emptyPages[page] = true
				}
			}
		case float64:
			if int(typed) > 0 {
				meta.emptyPageCount = int(typed)
			}
		}
	}
	return meta
}

func anyInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case int:
		return typed, true
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		return n, err == nil
	}
	return 0, false
}

func detectUnreliableChunk(ch memory.Chunk, meta sourceReliabilityMeta) (bool, string) {
	content := strings.TrimSpace(ch.Content)
	lower := strings.ToLower(content + "\n" + ch.Heading)
	reasons := make([]string, 0, 3)

	if meta.emptyPages[ch.PageNo] {
		reasons = append(reasons, fmt.Sprintf("第 %d 页为空页或扫描页，无法可靠解析", ch.PageNo))
	}
	if meta.globalNote != "" {
		reasons = append(reasons, meta.globalNote)
	}
	for _, warning := range meta.warnings {
		if !hasReliabilityMarker(warning) {
			continue
		}
		if page, ok := warningPage(warning); ok {
			if ch.PageNo == page {
				reasons = append(reasons, "资料元数据告警："+warning)
			}
			continue
		}
		reasons = append(reasons, "资料元数据告警："+warning)
	}

	markers := []string{
		"[扫描页]", "【扫描页】", "[扫描图像]", "[空白页]", "[缺列]", "[内容缺失]", "[乱码]",
		"[无法识别]", "[ocr失败]", "[ocr 失败]", "empty_pages", "扫描页：", "乱码告警：", "ocr失败：",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			reasons = append(reasons, "片段含解析失败或扫描缺口标记")
			break
		}
	}
	if strings.ContainsRune(content, utf8.RuneError) {
		reasons = append(reasons, "片段含替换字符，可能是 OCR 乱码")
	}
	if containsUnexpectedControlRune(content) {
		reasons = append(reasons, "片段含异常控制字符，无法可靠解析")
	}
	if !hasSubstantiveBody(ch) {
		reasons = append(reasons, "片段仅有标题或正文过短，无法确定可靠学习目标与评分依据")
	}
	if len(reasons) == 0 {
		return false, ""
	}
	reasons = uniqueStrings(reasons)
	note := uniqueJoin(reasons, "；")
	if !containsHan(note) {
		note = "资料解析不可靠：" + note
	}
	return true, note
}

func hasReliabilityMarker(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"扫描", "空页", "empty_pages", "乱码", "缺列", "无法识别", "ocr", "unreadable", "corrupt", "解析失败", "内容缺失",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func warningPage(text string) (int, bool) {
	match := rePageMention.FindStringSubmatch(text)
	if len(match) < 3 {
		return 0, false
	}
	raw := match[1]
	if raw == "" {
		raw = match[2]
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page <= 0 {
		return 0, false
	}
	return page, true
}

func containsUnexpectedControlRune(text string) bool {
	total, bad := 0, 0
	for _, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			bad++
		}
	}
	return total > 0 && bad > 0
}

func hasSubstantiveBody(ch memory.Chunk) bool {
	content := strings.TrimSpace(ch.Content)
	if content == "" {
		return false
	}
	if normalizeLabel(content) == normalizeLabel(ch.Heading) && normalizeLabel(content) != "" {
		return false
	}
	body := make([]string, 0)
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if reMarkdownHeading.MatchString(line) {
			continue
		}
		if rePageOnlyLine.MatchString(trimmed) {
			continue
		}
		if onlyDecoration(trimmed) {
			continue
		}
		body = append(body, trimmed)
	}
	if len(body) == 0 {
		return false
	}
	normalized := normalizeLabel(strings.Join(body, " "))
	return utf8.RuneCountInString(normalized) >= 2
}

func onlyDecoration(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return false
		}
	}
	return true
}

func topLevelChapter(ch memory.Chunk) string {
	if heading := strings.TrimSpace(ch.Heading); heading != "" && !reLocatorOnlyHeading.MatchString(heading) {
		if idx := strings.Index(heading, ">"); idx >= 0 {
			if top := strings.TrimSpace(heading[:idx]); top != "" {
				return top
			}
		}
		return heading
	}
	if ch.PageNo > 0 {
		return fmt.Sprintf("第 %d 页", ch.PageNo)
	}
	return "正文"
}

func effectiveSeqLabel(ch memory.Chunk, index int) string {
	if ch.Seq > 0 {
		return fmt.Sprintf("seq=%d", ch.Seq)
	}
	return fmt.Sprintf("seq=%d", index+1)
}

func chapterRangeText(chunks []memory.Chunk) string {
	minPage, maxPage := 0, 0
	minLine, maxLine := 0, 0
	for _, ch := range chunks {
		if ch.PageNo > 0 {
			if minPage == 0 || ch.PageNo < minPage {
				minPage = ch.PageNo
			}
			if ch.PageNo > maxPage {
				maxPage = ch.PageNo
			}
		}
		if ch.StartLine > 0 {
			if minLine == 0 || ch.StartLine < minLine {
				minLine = ch.StartLine
			}
			end := ch.EndLine
			if end <= 0 {
				end = ch.StartLine
			}
			if end > maxLine {
				maxLine = end
			}
		}
	}
	parts := make([]string, 0, 2)
	if minPage > 0 {
		if minPage == maxPage {
			parts = append(parts, fmt.Sprintf("第 %d 页", minPage))
		} else {
			parts = append(parts, fmt.Sprintf("第 %d-%d 页", minPage, maxPage))
		}
	}
	if minLine > 0 {
		if minLine == maxLine {
			parts = append(parts, fmt.Sprintf("L%d", minLine))
		} else {
			parts = append(parts, fmt.Sprintf("L%d-L%d", minLine, maxLine))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "；")
}

func detailedChunkLocator(ch memory.Chunk) string {
	parts := make([]string, 0, 3)
	if ch.PageNo > 0 {
		parts = append(parts, fmt.Sprintf("第 %d 页", ch.PageNo))
	}
	if ch.StartLine > 0 {
		if ch.EndLine > 0 && ch.EndLine != ch.StartLine {
			parts = append(parts, fmt.Sprintf("L%d-L%d", ch.StartLine, ch.EndLine))
		} else {
			parts = append(parts, fmt.Sprintf("L%d", ch.StartLine))
		}
	}
	if heading := strings.TrimSpace(ch.Heading); heading != "" {
		parts = append(parts, heading)
	}
	if len(parts) == 0 {
		return FormatChunkLocator(ch)
	}
	return strings.Join(parts, "；")
}

func findChapterGroup(groups []*chapterGroup, chapter string) *chapterGroup {
	for _, group := range groups {
		if sameChapter(group.chapter, chapter) {
			return group
		}
	}
	for _, group := range groups {
		if normalizeLabel(strings.Split(group.chapter, ">")[0]) == normalizeLabel(strings.Split(chapter, ">")[0]) {
			return group
		}
	}
	return nil
}

func sameChapter(a, b string) bool {
	an, bn := normalizeLabel(topLevelChapter(memory.Chunk{Heading: a})), normalizeLabel(topLevelChapter(memory.Chunk{Heading: b}))
	return an != "" && an == bn
}

func seedPDFTargets(store *memory.Store, src memory.Source, groups []*chapterGroup, existing *[]memory.LearningTarget) error {
	byChunk := make(map[string]string)
	for _, group := range groups {
		for _, ch := range group.reliableChunks {
			byChunk[ch.ID] = group.chapter
		}
	}
	linked := make(map[string]bool)
	for _, target := range *existing {
		linked[target.KPID] = true
	}
	points, err := store.ListKnowledgePoints(memory.KPFilter{SourceID: src.ID, OnlyEnabled: true})
	if err != nil {
		return err
	}
	for _, kp := range points {
		chapter, ok := byChunk[kp.ChunkID]
		if !ok || linked[kp.ID] {
			continue
		}
		goal := strings.TrimSpace(kp.Summary)
		if goal == "" {
			goal = kp.Title
		}
		target, err := store.SaveLearningTarget(memory.LearningTarget{
			SourceID: src.ID, Subject: kp.Subject, KPID: kp.ID, ChunkID: kp.ChunkID,
			Chapter: chapter, Title: kp.Title, ActionGoal: goal, SourceLocator: kp.SourceLocator,
			OriginTag: memory.OriginTagExtracted, ExpansionState: memory.ExpansionExpanded,
			Status: memory.TargetActive,
		})
		if err != nil {
			return fmt.Errorf("关联 PDF 知识点失败: %w", err)
		}
		*existing = append(*existing, target)
	}
	return nil
}

func reconcileOutlineChapter(store *memory.Store, src memory.Source, group *chapterGroup, existing *[]memory.LearningTarget) error {
	if err := ensureUnreliableChapterTargets(store, src, group, existing); err != nil {
		return err
	}
	if len(group.reliableChunks) > 0 {
		hasExpanded := false
		hasCoarse := false
		for _, target := range currentTargets(*existing) {
			if !sameChapter(target.Chapter, group.chapter) {
				continue
			}
			if target.ExpansionState == memory.ExpansionExpanded {
				hasExpanded = true
			}
			if isOutlineCoarsePlaceholder(target, group.chapter) {
				hasCoarse = true
			}
		}
		if !hasExpanded && !hasCoarse {
			subject := resolveSubject("", "", src.Subject)
			target := memory.LearningTarget{
				SourceID:       src.ID,
				ChunkID:        group.reliableChunks[0].ID,
				Subject:        subject,
				Chapter:        group.chapter,
				Title:          group.chapter,
				ActionGoal:     "能说明本章的关键条件并完成相应任务",
				Conditions:     []string{},
				SourceLocator:  group.outline.PageRange,
				OriginTag:      memory.OriginTagExtracted,
				ExpansionState: memory.ExpansionCoarse,
				GapNote:        group.outline.GapNote,
				Status:         memory.TargetActive,
			}
			saved, err := store.SaveLearningTarget(target)
			if err != nil {
				return fmt.Errorf("保存章节粗粒度目标失败: %w", err)
			}
			*existing = append(*existing, saved)
		}
	}

	candidates := scanQuestionCandidates(group.chapter, group.reliableChunks)
	for _, candidate := range candidates {
		if hasQuestionCandidateTarget(*existing, candidate) {
			continue
		}
		subject := resolveSubject("", "", src.Subject)
		original := originalQuestionFromCandidate(src.ID, candidate)
		target := memory.LearningTarget{
			SourceID:         src.ID,
			ChunkID:          candidate.ChunkID,
			Subject:          subject,
			Chapter:          group.chapter,
			Title:            questionTargetTitle(candidate),
			ActionGoal:       "",
			Conditions:       []string{},
			SourceLocator:    candidate.SourceLocator,
			OriginTag:        memory.OriginTagSourceQuestion,
			ExpansionState:   memory.ExpansionCoarse,
			GapNote:          "已保留资料原题；动作级条件待章节展开。",
			OriginalQuestion: &original,
			Status:           memory.TargetActive,
		}
		saved, err := store.SaveLearningTarget(target)
		if err != nil {
			return fmt.Errorf("保存资料原题候选失败: %w", err)
		}
		*existing = append(*existing, saved)
	}
	return nil
}

func ensureUnreliableChapterTargets(store *memory.Store, src memory.Source, group *chapterGroup, existing *[]memory.LearningTarget) error {
	meta := parseSourceReliabilityMeta(src.MetadataJSON)
	for i, ch := range group.badChunks {
		found := false
		for _, target := range currentTargets(*existing) {
			if target.ExpansionState == memory.ExpansionUnreliable && target.ChunkID == ch.ID && sameChapter(target.Chapter, group.chapter) {
				found = true
				break
			}
		}
		if found {
			continue
		}
		_, reason := detectUnreliableChunk(ch, meta)
		for _, groupNote := range group.gapNotes {
			if strings.Contains(groupNote, "元数据") {
				reason = groupNote
				break
			}
		}
		if reason == "" {
			reason = "片段信息残缺，无法确定可靠的学习目标或评分依据；可补充资料或跳过"
		}
		title := group.chapter
		if len(group.badChunks) > 1 {
			title = fmt.Sprintf("%s（解析不可靠片段 %d）", group.chapter, i+1)
		}
		target := memory.LearningTarget{
			SourceID:       src.ID,
			ChunkID:        ch.ID,
			Subject:        resolveSubject("", "", src.Subject),
			Chapter:        group.chapter,
			Title:          title,
			ActionGoal:     "",
			Conditions:     []string{},
			SourceLocator:  detailedChunkLocator(ch),
			OriginTag:      memory.OriginTagExtracted,
			ExpansionState: memory.ExpansionUnreliable,
			GapNote:        reason,
			Status:         memory.TargetActive,
		}
		saved, err := store.SaveLearningTarget(target)
		if err != nil {
			return fmt.Errorf("保存不可靠片段目标失败: %w", err)
		}
		*existing = append(*existing, saved)
	}
	return nil
}

func isOutlineCoarsePlaceholder(target memory.LearningTarget, chapter string) bool {
	return target.OriginalQuestion == nil &&
		target.ExpansionState == memory.ExpansionCoarse &&
		normalizeLabel(target.Title) == normalizeLabel(chapter) &&
		normalizeLabel(target.ActionGoal) == normalizeLabel("能说明本章的关键条件并完成相应任务")
}

func scanQuestionCandidates(chapter string, chunks []memory.Chunk) []questionCandidate {
	out := make([]questionCandidate, 0)
	seen := map[string]bool{}
	for chunkIndex, ch := range chunks {
		lines := strings.Split(ch.Content, "\n")
		inFence := false
		for i := 0; i < len(lines); i++ {
			trimmed := strings.TrimSpace(lines[i])
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = !inFence
				continue
			}
			if inFence || trimmed == "" || reMarkdownHeading.MatchString(lines[i]) {
				continue
			}

			questionNo, question, rawText, ok := parseQuestionLine(trimmed)
			if !ok {
				continue
			}
			question, rawText, i = collectQuestionContinuation(lines, i, question, rawText)
			question = strings.TrimSpace(question)
			if question == "" {
				continue
			}
			key := normalizeLabel(question)
			if key != "" && seen[key] {
				continue
			}
			seen[key] = true
			candidate := questionCandidate{
				Chapter:       chapter,
				ChunkID:       ch.ID,
				ChunkSeq:      effectiveSeq(ch, chunkIndex),
				PageNo:        ch.PageNo,
				QuestionNo:    strings.TrimSpace(questionNo),
				Question:      question,
				RawText:       strings.TrimSpace(rawText),
				SourceLocator: detailedChunkLocator(ch),
			}
			out = append(out, candidate)
		}
	}
	return out
}

func parseQuestionLine(line string) (questionNo, question, rawText string, ok bool) {
	if match := reExplicitQuestion.FindStringSubmatch(line); len(match) == 4 {
		label := strings.ToLower(strings.TrimSpace(match[1]))
		questionNo = strings.TrimSpace(match[2])
		question = strings.TrimSpace(match[3])
		explicit := label == "原题" || label == "题目" || label == "例题" || label == "练习" || label == "question" || label == "q"
		if explicit || looksLikeQuestionText(question) {
			return questionNo, question, line, true
		}
	}
	if match := reNumberedQuestion.FindStringSubmatch(line); len(match) == 3 {
		question = strings.TrimSpace(match[2])
		if looksLikeQuestionText(question) {
			return strings.TrimSpace(match[1]), question, line, true
		}
	}
	if match := reParenthesizedQuestion.FindStringSubmatch(line); len(match) == 3 {
		question = strings.TrimSpace(match[2])
		if looksLikeQuestionText(question) {
			return strings.TrimSpace(match[1]), question, line, true
		}
	}
	if strings.ContainsAny(line, "?？") && utf8.RuneCountInString(normalizeLabel(line)) >= 3 {
		return "", strings.TrimSpace(line), line, true
	}
	return "", "", "", false
}

func collectQuestionContinuation(lines []string, index int, question, rawText string) (string, string, int) {
	if question != "" && strings.ContainsAny(question, "?？") {
		return question, rawText, index
	}
	questionParts := make([]string, 0, 4)
	rawParts := make([]string, 0, 4)
	if strings.TrimSpace(question) != "" {
		questionParts = append(questionParts, strings.TrimSpace(question))
	}
	rawParts = append(rawParts, strings.TrimSpace(rawText))
	lastIndex := index
	for next := index + 1; next < len(lines) && len(questionParts) < 4; next++ {
		trimmed := strings.TrimSpace(lines[next])
		if trimmed == "" || reMarkdownHeading.MatchString(lines[next]) || isContinuationStop(trimmed) || isNewQuestionStart(trimmed) {
			break
		}
		questionParts = append(questionParts, trimmed)
		rawParts = append(rawParts, trimmed)
		lastIndex = next
	}
	return strings.Join(questionParts, "\n"), strings.Join(rawParts, "\n"), lastIndex
}

func isContinuationStop(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	for _, prefix := range []string{"答案：", "答案:", "答：", "答:", "解析：", "解析:", "解析 ", "解答：", "解答:", "解：", "解:"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isNewQuestionStart(line string) bool {
	if match := reExplicitQuestion.FindStringSubmatch(line); len(match) == 4 {
		return strings.TrimSpace(match[3]) != ""
	}
	if match := reNumberedQuestion.FindStringSubmatch(line); len(match) == 3 {
		return looksLikeQuestionText(match[2])
	}
	if match := reParenthesizedQuestion.FindStringSubmatch(line); len(match) == 3 {
		return looksLikeQuestionText(match[2])
	}
	return false
}

func looksLikeQuestionText(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	return strings.ContainsAny(text, "?？") || reTaskLead.MatchString(text)
}

func originalQuestionFromCandidate(sourceID string, candidate questionCandidate) memory.OriginalQuestionRef {
	return memory.OriginalQuestionRef{
		SourceID:      sourceID,
		ChunkID:       candidate.ChunkID,
		SourceLocator: candidate.SourceLocator,
		Locator:       candidate.SourceLocator,
		PageNo:        candidate.PageNo,
		QuestionNo:    candidate.QuestionNo,
		Question:      candidate.Question,
		Stem:          candidate.Question,
		RawText:       candidate.RawText,
	}
}

func questionTargetTitle(candidate questionCandidate) string {
	if candidate.QuestionNo != "" {
		return "资料原题 " + candidate.QuestionNo
	}
	return "资料原题：" + truncateRunes(candidate.Question, 24)
}

func hasQuestionCandidateTarget(targets []memory.LearningTarget, candidate questionCandidate) bool {
	for _, target := range currentTargets(targets) {
		if target.OriginalQuestion == nil {
			continue
		}
		if sameQuestion(*target.OriginalQuestion, candidate) {
			return true
		}
	}
	return false
}

func sameQuestion(original memory.OriginalQuestionRef, candidate questionCandidate) bool {
	if normalizeLabel(original.Question) != "" && normalizeLabel(original.Question) == normalizeLabel(candidate.Question) {
		return true
	}
	if strings.TrimSpace(original.QuestionNo) != "" &&
		strings.TrimSpace(original.QuestionNo) == strings.TrimSpace(candidate.QuestionNo) &&
		original.PageNo > 0 && original.PageNo == candidate.PageNo &&
		original.ChunkID != "" && original.ChunkID == candidate.ChunkID {
		return true
	}
	return false
}

func finalizeChapterOutlines(groups []*chapterGroup, allTargets []memory.LearningTarget) ([]ChapterOutline, []string) {
	chapters := make([]ChapterOutline, len(groups))
	unreliableIDs := make([]string, 0)
	seenBad := map[string]bool{}
	for i, group := range groups {
		outline := group.outline
		for _, ch := range group.badChunks {
			if ch.ID != "" && !seenBad[ch.ID] {
				seenBad[ch.ID] = true
				unreliableIDs = append(unreliableIDs, ch.ID)
			}
		}
		targets := filterChapterTargets(allTargets, group.chapter)
		outline.TargetCount = len(targets)
		outline.OriginalQuestionCount = 0
		hasExpanded, hasCoarse, hasUnreliable := false, false, false
		gapNotes := append([]string(nil), group.gapNotes...)
		for _, target := range targets {
			if target.OriginalQuestion != nil {
				outline.OriginalQuestionCount++
			}
			switch target.ExpansionState {
			case memory.ExpansionExpanded:
				hasExpanded = true
			case memory.ExpansionCoarse:
				hasCoarse = true
			case memory.ExpansionUnreliable:
				hasUnreliable = true
			}
			if strings.TrimSpace(target.GapNote) != "" &&
				(target.ExpansionState == memory.ExpansionUnreliable || target.ExpansionState == memory.ExpansionExpanded) {
				gapNotes = append(gapNotes, strings.TrimSpace(target.GapNote))
			}
		}
		switch {
		case len(group.reliableChunks) == 0:
			outline.ExpansionState = memory.ExpansionUnreliable
		case hasExpanded:
			outline.ExpansionState = memory.ExpansionExpanded
		case hasUnreliable && !hasCoarse:
			outline.ExpansionState = memory.ExpansionUnreliable
		default:
			outline.ExpansionState = memory.ExpansionCoarse
		}
		outline.GapNote = uniqueJoin(gapNotes, "；")
		chapters[i] = outline
	}
	return chapters, unreliableIDs
}

func generateChapterTargetPrompt(src memory.Source, group *chapterGroup, opts TargetExpandOptions) (string, string) {
	system := `你是一名严谨的课程资料学习目标设计器。请把章节内容拆成学生读得懂、可单独验证的动作级学习目标。
只输出一个合法 JSON 对象，不要输出 Markdown 代码块或额外解释。JSON 结构如下：
{"subject":"学科名称","expansion_state":"expanded|unreliable","gap_note":"资料缺口（无则空）","targets":[{"title":"目标标题","action_goal":"学完能做什么","conditions":["关键条件"],"pitfalls":"易混点","short_example":"一个短例子","source_locator":"原文定位","origin_tag":"extracted|source_question|teacher_emphasis","expansion_state":"expanded|unreliable","gap_note":"","chunk_seq":1,"original_question":{"question_no":"题号","question":"原始问法","answer":"仅在原文明确给出时填写","source_locator":"出处","page_no":1}}]}
必须遵守：
1. title 要具体，action_goal 使用“能……”描述学生学完后可执行的动作；conditions 列出决定答案或做法的关键条件；pitfalls 写易混点；short_example 写一个短例子；source_locator 回到资料原文。
2. 资料中出现的原题必须逐字保留原始 question 问法、question_no、条件和 source_locator，设置 origin_tag="source_question"。不要改写、补全或猜测原题。
3. 只有资料明确标注老师强调或划重点时，才可使用 origin_tag="teacher_emphasis"；没有资料依据绝不宣称“必考”。
4. answer 只能填写原文明确给出的答案。资料未规定、只有标题、表格缺列、扫描残缺或无法确定可靠答案时，必须设置 expansion_state="unreliable" 并填写中文 gap_note；允许讨论但不得编造评分要点或答案。
5. 不要把“标注页码、写出来源或待核实”设计成学生必须完成的动作或条件。
6. chunk_seq 必须来自输入切片的 [seq=...] 标头；targets 数量不超过 ` + fmt.Sprintf("%d", opts.MaxTargetsPerChapter) + `。`
	if spec := strings.TrimSpace(opts.AgentSpec); spec != "" {
		system += "\n\n额外行为规范：\n" + spec
	}

	var user strings.Builder
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = "未命名资料"
	}
	fmt.Fprintf(&user, "资料标题：%s\n", title)
	fmt.Fprintf(&user, "学科：%s\n", resolveSubject("", "", src.Subject))
	fmt.Fprintf(&user, "当前章节：%s\n", group.chapter)
	if group.outline.GapNote != "" {
		fmt.Fprintf(&user, "已知解析缺口：%s\n", group.outline.GapNote)
	}
	user.WriteString("\n章节可靠原文切片（按 seq 编号）：\n")
	chunkText := formatTargetChapterChunks(group.reliableChunks)
	truncatedText, truncated := truncateUTF8(chunkText, DefaultMaxPromptBytes)
	user.WriteString(truncatedText)
	if truncated {
		user.WriteString("\n（原文超长，已按 UTF-8 安全截断）\n")
	}
	candidates := scanQuestionCandidates(group.chapter, group.reliableChunks)
	if len(candidates) > 0 {
		user.WriteString("\n资料原题候选（若输出原题，必须逐字沿用以下问法与定位）：\n")
		for i, candidate := range candidates {
			fmt.Fprintf(&user, "[候选 %d] question_no=%q page_no=%d source_locator=%q\n原始问法：%s\n",
				i+1, candidate.QuestionNo, candidate.PageNo, candidate.SourceLocator, candidate.Question)
		}
	}
	return system, user.String()
}

func formatTargetChapterChunks(chunks []memory.Chunk) string {
	var b strings.Builder
	for i, ch := range chunks {
		fmt.Fprintf(&b, "[seq=%d | heading=%s | locator=%s]\n%s\n\n",
			effectiveSeq(ch, i), strings.TrimSpace(ch.Heading), detailedChunkLocator(ch), ch.Content)
	}
	return b.String()
}

func (e *Extractor) generateChapterTargets(ctx context.Context, src memory.Source, group *chapterGroup, opts TargetExpandOptions) ([]targetDraft, []string, error) {
	if e == nil || e.provider == nil {
		return nil, nil, errors.New("学习目标展开器未配置模型供应商 provider")
	}
	system, user := generateChapterTargetPrompt(src, group, opts)
	temperature := 0.1
	resp, err := e.provider.Chat(ctx, llm.Request{
		Messages:       []llm.Message{llm.SystemMessage(system), llm.UserMessage(user)},
		Temperature:    &temperature,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("模型展开章节目标失败: %w", err)
	}
	raw, err := parseTargetExpansion(resp.Content)
	if err != nil {
		return nil, nil, err
	}
	rawTargets := raw.Targets
	if len(rawTargets) == 0 {
		rawTargets = raw.LearningTargets
	}
	if len(rawTargets) == 0 {
		rawTargets = raw.Items
	}
	warnings := make([]string, 0)
	if len(rawTargets) > opts.MaxTargetsPerChapter {
		warnings = append(warnings, fmt.Sprintf("章节「%s」返回 %d 个目标，超过上限 %d，已截断", group.chapter, len(rawTargets), opts.MaxTargetsPerChapter))
		rawTargets = rawTargets[:opts.MaxTargetsPerChapter]
	}

	subject := resolveSubject("", raw.Subject, src.Subject)
	chapterUnreliable := normalizeExpansionState(raw.ExpansionState) == memory.ExpansionUnreliable
	chapterGap := strings.TrimSpace(raw.GapNote)
	if chapterGap != "" {
		chapterGap = ensureChineseGapNote(chapterGap, "")
	}
	if chapterUnreliable && chapterGap == "" {
		chapterGap = "资料信息不完整，暂时无法确定可靠的目标条件或答案；可补充资料或跳过。"
	}
	chapterText := joinChunkContents(group.reliableChunks)
	chapterGap, changed := sanitizeMustTestClaim(chapterGap, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」缺口说明含无资料依据的必考声明，已降级措辞", group.chapter))
	}
	chapterGap, changed = sanitizeStudentCitationRequirement(chapterGap)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写章节「%s」缺口说明中的页码、出处或待核实要求", group.chapter))
	}
	candidates := scanQuestionCandidates(group.chapter, group.reliableChunks)
	candidateUsed := make([]bool, len(candidates))
	drafts := make([]targetDraft, 0, len(rawTargets)+1)
	seenKeys := map[string]bool{}

	for _, rawTarget := range rawTargets {
		target, candidateIndex, targetWarnings := normalizeExpandedTarget(src, group, subject, chapterText, rawTarget, chapterUnreliable, chapterGap, candidates)
		warnings = append(warnings, targetWarnings...)
		key := normalizeLabel(target.Title) + "\x00" + normalizeLabel(target.ActionGoal) + "\x00" + normalizeLabel(strings.Join(target.Conditions, "|"))
		if target.OriginalQuestion != nil {
			key = "q:" + normalizeLabel(target.OriginalQuestion.Question)
		}
		if key != "" && seenKeys[key] {
			warnings = append(warnings, fmt.Sprintf("章节「%s」返回了重复目标，已去重", group.chapter))
			continue
		}
		seenKeys[key] = true
		if candidateIndex >= 0 && candidateIndex < len(candidateUsed) {
			candidateUsed[candidateIndex] = true
		}
		drafts = append(drafts, targetDraft{Target: target, ChunkSeq: rawTarget.ChunkSeq})
	}

	for i, candidate := range candidates {
		if candidateUsed[i] {
			continue
		}
		original := originalQuestionFromCandidate(src.ID, candidate)
		target := memory.LearningTarget{
			SourceID:         src.ID,
			ChunkID:          candidate.ChunkID,
			Subject:          subject,
			Chapter:          group.chapter,
			Title:            questionTargetTitle(candidate),
			ActionGoal:       "",
			Conditions:       []string{},
			SourceLocator:    candidate.SourceLocator,
			OriginTag:        memory.OriginTagSourceQuestion,
			ExpansionState:   memory.ExpansionCoarse,
			GapNote:          "模型未把该原题绑定到动作级目标；已原样保留资料原题，未补写答案。",
			OriginalQuestion: &original,
			Status:           memory.TargetActive,
		}
		drafts = append(drafts, targetDraft{Target: target, ChunkSeq: candidate.ChunkSeq})
		warnings = append(warnings, fmt.Sprintf("章节「%s」的原题「%s」未被模型绑定，已单独保留", group.chapter, candidate.QuestionNo))
	}

	if chapterUnreliable {
		for i := range drafts {
			drafts[i].Target.ExpansionState = memory.ExpansionUnreliable
			if strings.TrimSpace(drafts[i].Target.GapNote) == "" {
				drafts[i].Target.GapNote = chapterGap
			}
			if drafts[i].Target.OriginalQuestion != nil {
				drafts[i].Target.OriginalQuestion.Answer = ""
			}
		}
	}
	if len(group.badChunks) > 0 {
		drafts = append(drafts, unreliableDraftsForGroup(src, group)...)
	}
	if len(drafts) == 0 {
		draft := unreliableChapterDraft(src, group, subject, chapterGap)
		drafts = append(drafts, draft)
		warnings = append(warnings, fmt.Sprintf("章节「%s」未返回可用目标，已标记为不可靠", group.chapter))
	}
	return drafts, uniqueStrings(warnings), nil
}

func normalizeExpandedTarget(src memory.Source, group *chapterGroup, subject, chapterText string, raw rawExpansionTarget, chapterUnreliable bool, chapterGap string, candidates []questionCandidate) (memory.LearningTarget, int, []string) {
	warnings := make([]string, 0)
	title := strings.TrimSpace(raw.Title)
	actionGoal := strings.TrimSpace(raw.ActionGoal)
	if title == "" && actionGoal != "" {
		title = truncateRunes(actionGoal, 30)
	}
	if title == "" && actionGoal == "" {
		title = group.chapter
	}
	title, changed := sanitizeStudentCitationRequirement(title)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写目标「%s」中要求标注页码、出处或待核实的措辞", title))
	}
	actionGoal, changed = sanitizeStudentCitationRequirement(actionGoal)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写目标「%s」中要求标注页码、出处或待核实的措辞", title))
	}

	conditions := make([]string, 0, len(raw.Conditions))
	for _, condition := range raw.Conditions {
		condition = strings.TrimSpace(condition)
		if condition == "" {
			continue
		}
		if asksStudentForCitation(condition) {
			warnings = append(warnings, fmt.Sprintf("已移除要求学生标注页码、出处或待核实的条件：%s", condition))
			continue
		}
		condition, changed = sanitizeMustTestClaim(condition, chapterText)
		if changed {
			warnings = append(warnings, fmt.Sprintf("章节「%s」存在无资料依据的必考声明，已降级措辞", group.chapter))
		}
		conditions = append(conditions, condition)
	}
	conditions = uniqueStrings(conditions)

	title, changed = sanitizeMustTestClaim(title, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」存在无资料依据的必考声明，已降级措辞", group.chapter))
	}
	actionGoal, changed = sanitizeMustTestClaim(actionGoal, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」存在无资料依据的必考声明，已降级措辞", group.chapter))
	}
	pitfalls := strings.TrimSpace(raw.Pitfalls)
	pitfalls, changed = sanitizeStudentCitationRequirement(pitfalls)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写目标「%s」中要求标注页码、出处或待核实的措辞", title))
	}
	pitfalls, changed = sanitizeMustTestClaim(pitfalls, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」存在无资料依据的必考声明，已降级措辞", group.chapter))
	}
	shortExample := strings.TrimSpace(raw.ShortExample)
	shortExample, changed = sanitizeStudentCitationRequirement(shortExample)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写目标「%s」中要求标注页码、出处或待核实的措辞", title))
	}
	shortExample, changed = sanitizeMustTestClaim(shortExample, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」存在无资料依据的必考声明，已降级措辞", group.chapter))
	}

	state := normalizeExpansionState(raw.ExpansionState)
	if chapterUnreliable {
		state = memory.ExpansionUnreliable
	}
	gapNote := strings.TrimSpace(raw.GapNote)
	if gapNote != "" {
		gapNote = ensureChineseGapNote(gapNote, "")
	}
	if chapterUnreliable && gapNote == "" {
		gapNote = chapterGap
	}
	if state == memory.ExpansionUnreliable && gapNote == "" {
		if chapterGap != "" {
			gapNote = chapterGap
		} else {
			gapNote = "资料信息不完整，暂时无法确定可靠的目标条件或答案；可补充资料或跳过。"
		}
	}
	gapNote, changed = sanitizeMustTestClaim(gapNote, chapterText)
	if changed {
		warnings = append(warnings, fmt.Sprintf("章节「%s」缺口说明含无资料依据的必考声明，已降级措辞", group.chapter))
	}
	gapNote, changed = sanitizeStudentCitationRequirement(gapNote)
	if changed {
		warnings = append(warnings, fmt.Sprintf("已改写章节「%s」缺口说明中的页码、出处或待核实要求", group.chapter))
	}
	if state == "" {
		state = memory.ExpansionExpanded
	}
	if state == memory.ExpansionExpanded && actionGoal == "" {
		state = memory.ExpansionUnreliable
		if gapNote == "" {
			gapNote = "未得到可执行的动作目标，无法可靠计分；可补充资料或跳过。"
		}
		warnings = append(warnings, fmt.Sprintf("目标「%s」缺少 action_goal，已标记为不可靠", title))
	}

	originTag := normalizeOriginTag(raw.OriginTag)
	if originTag == memory.OriginTagTeacherEmphasis && !sourceHasTeacherEmphasis(chapterText) {
		originTag = memory.OriginTagExtracted
		warnings = append(warnings, fmt.Sprintf("目标「%s」缺少老师划重点的原文依据，未标记为 teacher_emphasis", title))
	}

	chunkSeq := raw.ChunkSeq
	chunkID := ""
	locator := strings.TrimSpace(raw.SourceLocator)
	if chunkSeq > 0 {
		if ch, ok := findChunkBySeq(group.reliableChunks, chunkSeq); ok {
			chunkID = ch.ID
			if locator == "" {
				locator = detailedChunkLocator(ch)
			}
		}
	}
	if locator == "" {
		locator = group.outline.PageRange
	}
	if locator == "" && len(group.reliableChunks) > 0 {
		locator = detailedChunkLocator(group.reliableChunks[0])
	}
	if chunkID == "" && len(group.reliableChunks) > 0 {
		chunkID = group.reliableChunks[0].ID
		if chunkSeq <= 0 {
			chunkSeq = effectiveSeq(group.reliableChunks[0], 0)
		}
	}

	candidateIndex := -1
	var original *memory.OriginalQuestionRef
	if raw.OriginalQuestion != nil {
		matchedIndex := matchOriginalCandidate(*raw.OriginalQuestion, candidates, chunkSeq)
		var q memory.OriginalQuestionRef
		if matchedIndex >= 0 {
			candidateIndex = matchedIndex
			candidate := candidates[matchedIndex]
			q = originalQuestionFromCandidate(src.ID, candidate)
			if chunkSeq <= 0 {
				chunkSeq = candidate.ChunkSeq
			}
			chunkID = candidate.ChunkID
			locator = candidate.SourceLocator
		} else {
			question := strings.TrimSpace(raw.OriginalQuestion.Question)
			if question == "" {
				question = strings.TrimSpace(raw.OriginalQuestion.Stem)
			}
			if question == "" || !normalizedContains(chapterText, question) {
				warnings = append(warnings, fmt.Sprintf("已移除原文中无法逐字定位的原题：%s", truncateRunes(question, 40)))
			} else {
				q = memory.OriginalQuestionRef{
					SourceID:      src.ID,
					ChunkID:       chunkID,
					SourceLocator: firstNonEmpty(strings.TrimSpace(raw.OriginalQuestion.SourceLocator), strings.TrimSpace(raw.OriginalQuestion.Locator), locator),
					Locator:       firstNonEmpty(strings.TrimSpace(raw.OriginalQuestion.Locator), strings.TrimSpace(raw.OriginalQuestion.SourceLocator), locator),
					PageNo:        validChunkPage(raw.OriginalQuestion.PageNo, group.reliableChunks),
					QuestionNo:    strings.TrimSpace(raw.OriginalQuestion.QuestionNo),
					Question:      question,
					Stem:          firstNonEmpty(strings.TrimSpace(raw.OriginalQuestion.Stem), question),
					Answer:        strings.TrimSpace(raw.OriginalQuestion.Answer),
					RawText:       firstNonEmpty(strings.TrimSpace(raw.OriginalQuestion.RawText), question),
				}
			}
		}
		if q.Question != "" {
			answer := strings.TrimSpace(raw.OriginalQuestion.Answer)
			answerContext := questionAnswerScope(chapterText, q.Question)
			if state == memory.ExpansionUnreliable {
				answer = ""
			} else if answer != "" && !answerSupportedBySource(answer, answerContext) {
				warnings = append(warnings, fmt.Sprintf("已移除原文未直接支持的原题答案：%s", truncateRunes(answer, 40)))
				answer = ""
			}
			q.Answer = answer
			original = &q
			originTag = memory.OriginTagSourceQuestion
		}
	}
	if original == nil && originTag == memory.OriginTagSourceQuestion {
		originTag = memory.OriginTagExtracted
		warnings = append(warnings, fmt.Sprintf("目标「%s」声明为资料原题但未保留可定位原题，已改为一般抽取", title))
	}

	if state == memory.ExpansionUnreliable && original != nil {
		original.Answer = ""
	}
	target := memory.LearningTarget{
		SourceID:         src.ID,
		ChunkID:          chunkID,
		Subject:          subject,
		Chapter:          group.chapter,
		Title:            title,
		ActionGoal:       actionGoal,
		Conditions:       conditions,
		Pitfalls:         pitfalls,
		ShortExample:     shortExample,
		SourceLocator:    locator,
		OriginTag:        originTag,
		ExpansionState:   state,
		GapNote:          gapNote,
		OriginalQuestion: original,
		Status:           memory.TargetActive,
	}
	return target, candidateIndex, uniqueStrings(warnings)
}

func parseTargetExpansion(content string) (rawExpansionEnvelope, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return rawExpansionEnvelope{}, errors.New("模型返回内容为空，无法解析目标展开 JSON")
	}
	start := strings.IndexByte(trimmed, '{')
	if start < 0 {
		return rawExpansionEnvelope{}, fmt.Errorf("模型返回内容中未找到目标展开 JSON 对象")
	}
	var raw rawExpansionEnvelope
	if err := json.NewDecoder(strings.NewReader(trimmed[start:])).Decode(&raw); err != nil {
		return rawExpansionEnvelope{}, fmt.Errorf("解析目标展开 JSON 失败: %w", err)
	}
	return raw, nil
}

func normalizeExpansionState(raw string) memory.TargetExpansionState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(memory.ExpansionExpanded):
		return memory.ExpansionExpanded
	case string(memory.ExpansionCoarse):
		return memory.ExpansionCoarse
	case string(memory.ExpansionUnreliable):
		return memory.ExpansionUnreliable
	}
	return ""
}

func normalizeOriginTag(raw string) memory.TargetOriginTag {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(memory.OriginTagSourceQuestion):
		return memory.OriginTagSourceQuestion
	case string(memory.OriginTagTeacherEmphasis):
		return memory.OriginTagTeacherEmphasis
	case string(memory.OriginTagExtracted):
		return memory.OriginTagExtracted
	}
	// system_recommended 只能由系统依据个人表现显式设置，不能由资料抽取模型自封。
	return memory.OriginTagExtracted
}

func ensureChineseGapNote(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return strings.TrimSpace(fallback)
	}
	if containsHan(raw) {
		return raw
	}
	return "资料存在缺口：" + raw
}

func containsHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func asksStudentForCitation(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, marker := range []string{
		"标注页码", "标页码", "标出页码", "标明页码", "写出页码", "写明页码", "注明页码", "列出页码", "附上页码", "提供页码", "填写页码",
		"标注出处", "标出处", "标出出处", "标明出处", "写出出处", "写明出处", "注明出处", "列出出处", "附上出处", "提供出处", "填写出处",
		"标注来源", "标出来源", "写出来源", "注明来源", "标注原文位置", "写出原文位置",
		"待核实", "待确认出处", "需核实出处", "待核对出处",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return reEnglishCitationNeed.MatchString(text)
}

func sanitizeStudentCitationRequirement(text string) (string, bool) {
	if text == "" || !asksStudentForCitation(text) {
		return text, false
	}
	replacer := strings.NewReplacer(
		"标注页码", "说明关键条件", "标出页码", "说明关键条件", "标明页码", "说明关键条件",
		"写出页码", "说明关键条件", "写明页码", "说明关键条件", "注明页码", "说明关键条件",
		"列出页码", "说明关键条件", "附上页码", "说明关键条件", "提供页码", "说明关键条件",
		"填写页码", "说明关键条件", "标页码", "说明关键条件",
		"标注出处", "说明依据", "标出出处", "说明依据", "标明出处", "说明依据",
		"写出出处", "说明依据", "写明出处", "说明依据", "注明出处", "说明依据",
		"列出出处", "说明依据", "附上出处", "说明依据", "提供出处", "说明依据",
		"填写出处", "说明依据", "标出处", "说明依据",
		"标注来源", "说明依据", "标出来源", "说明依据", "写出来源", "说明依据",
		"注明来源", "说明依据", "标注原文位置", "说明依据", "写出原文位置", "说明依据",
		"待确认出处", "回到资料原文", "需核实出处", "回到资料原文", "待核对出处", "回到资料原文",
		"待核实", "回到资料原文",
	)
	cleaned := replacer.Replace(text)
	cleaned = reEnglishCitationNeed.ReplaceAllStringFunc(cleaned, func(match string) string {
		lower := strings.ToLower(match)
		switch {
		case strings.Contains(lower, "page"):
			return "explain the key conditions"
		case strings.Contains(lower, "verified"):
			return "return to the source material"
		default:
			return "explain the basis"
		}
	})
	return cleaned, cleaned != text
}

func sourceHasTeacherEmphasis(text string) bool {
	for _, marker := range []string{
		"老师强调", "教师强调", "划重点", "重点掌握", "考试重点", "教学重点", "本节重点",
		"重点：", "重点:", "重点内容", "重点是", "重点在于", "【重点】", "（重点）", "(重点)", "★", "必考",
	} {
		for offset := 0; offset < len(text); {
			index := strings.Index(text[offset:], marker)
			if index < 0 {
				break
			}
			index += offset
			prefix := []rune(strings.TrimSpace(text[:index]))
			if len(prefix) > 12 {
				prefix = prefix[len(prefix)-12:]
			}
			clauseStart := 0
			for i, r := range prefix {
				if strings.ContainsRune("。！？!?；;，,\n", r) {
					clauseStart = i + 1
				}
			}
			context := string(prefix[clauseStart:])
			if strings.Contains(context, "没有") ||
				strings.Contains(context, "没") ||
				strings.Contains(context, "未") ||
				strings.Contains(context, "并非") ||
				strings.Contains(context, "不是") ||
				strings.Contains(context, "不要求") ||
				strings.Contains(context, "不必") ||
				strings.Contains(context, "不用") ||
				strings.Contains(context, "无") ||
				strings.HasSuffix(context, "不") {
				offset = index + len(marker)
				continue
			}
			return true
		}
	}
	return false
}

func sanitizeMustTestClaim(text, sourceText string) (string, bool) {
	if text == "" || sourceHasTeacherEmphasis(sourceText) {
		return text, false
	}
	changed := false
	replacer := strings.NewReplacer(
		"一定会考到", "需要学习",
		"一定会考", "需要学习",
		"肯定要考", "需要学习",
		"肯定会考", "需要学习",
		"必定要考", "需要学习",
		"保证会考", "需要学习",
		"肯定考", "需要学习",
		"必定考", "需要学习",
		"保证考", "需要学习",
		"老师重点强调", "需要学习",
		"老师划重点", "需要掌握",
		"老师强调", "需要掌握",
		"教师强调", "需要掌握",
		"必考", "需要掌握",
	)
	result := replacer.Replace(text)
	if result != text {
		changed = true
	}
	return result, changed
}

func findChunkBySeq(chunks []memory.Chunk, seq int) (memory.Chunk, bool) {
	for i, ch := range chunks {
		if effectiveSeq(ch, i) == seq {
			return ch, true
		}
	}
	return memory.Chunk{}, false
}

func matchOriginalCandidate(original rawOriginalQuestion, candidates []questionCandidate, chunkSeq int) int {
	rawQuestion := strings.TrimSpace(original.Question)
	if rawQuestion == "" {
		rawQuestion = strings.TrimSpace(original.Stem)
	}
	rawNo := strings.TrimSpace(original.QuestionNo)
	best := -1
	for i, candidate := range candidates {
		questionEqual := normalizeLabel(rawQuestion) != "" && normalizeLabel(rawQuestion) == normalizeLabel(candidate.Question)
		numberEqual := rawNo != "" && rawNo == strings.TrimSpace(candidate.QuestionNo)
		seqEqual := chunkSeq > 0 && chunkSeq == candidate.ChunkSeq
		switch {
		case questionEqual:
			return i
		case numberEqual && (seqEqual || original.PageNo == 0 || original.PageNo == candidate.PageNo):
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	for i, candidate := range candidates {
		if normalizeLabel(rawQuestion) != "" && (normalizedContains(candidate.Question, rawQuestion) || normalizedContains(rawQuestion, candidate.Question)) {
			return i
		}
	}
	return -1
}

func normalizedContains(haystack, needle string) bool {
	h := normalizeLabel(haystack)
	n := normalizeLabel(needle)
	return h != "" && n != "" && strings.Contains(h, n)
}

func questionAnswerScope(sourceText, question string) string {
	firstLine := strings.TrimSpace(strings.Split(question, "\n")[0])
	firstNorm := normalizeLabel(firstLine)
	if firstNorm == "" {
		return sourceText
	}
	lines := strings.Split(sourceText, "\n")
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.Contains(normalizeLabel(trimmed), firstNorm) {
			start = i
			break
		}
	}
	if start < 0 {
		return sourceText
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		if isNewQuestionStart(trimmed) {
			end = i
			break
		}
		if reMarkdownHeading.MatchString(lines[i]) && !isAnswerHeading(trimmed) {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func isAnswerHeading(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	for _, marker := range []string{"答案", "解析", "解答", "参考答案", "answer"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func validChunkPage(page int, chunks []memory.Chunk) int {
	if page <= 0 {
		return 0
	}
	for _, ch := range chunks {
		if ch.PageNo == page {
			return page
		}
	}
	return 0
}

func answerSupportedBySource(answer, sourceText string) bool {
	answerRunes := []rune(normalizeLabel(answer))
	if len(answerRunes) == 0 {
		return false
	}
	lowerSource := strings.ToLower(sourceText)
	markers := []string{
		"参考答案：", "参考答案:", "参考答案为", "参考答案是",
		"正确答案：", "正确答案:", "正确答案为", "正确答案是",
		"答案：", "答案:", "答案为", "答案是", "答：", "答:",
	}
	for _, marker := range markers {
		marker = strings.ToLower(marker)
		for offset := 0; offset < len(lowerSource); {
			index := strings.Index(lowerSource[offset:], marker)
			if index < 0 {
				break
			}
			index += offset
			tail := lowerSource[index+len(marker):]
			runes := []rune(tail)
			if len(runes) > 200 {
				runes = runes[:200]
			}
			if answerMatchesExplicitSource(string(runes), answerRunes) {
				return true
			}
			offset = index + len(marker)
		}
	}
	return false
}

func answerMatchesExplicitSource(tail string, answer []rune) bool {
	segment := firstAnswerClause(tail)
	segmentRunes := []rune(normalizeLabel(segment))
	if len(segmentRunes) == 0 || len(answer) == 0 || len(answer) > len(segmentRunes) {
		return false
	}
	strictBoundary := isASCIITokenRune(answer[len(answer)-1])
	for i := 0; i+len(answer) <= len(segmentRunes); i++ {
		matched := true
		for j := range answer {
			if segmentRunes[i+j] != answer[j] {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		if strictBoundary {
			if i > 0 && isASCIITokenRune(segmentRunes[i-1]) {
				continue
			}
			if i+len(answer) < len(segmentRunes) && isASCIITokenRune(segmentRunes[i+len(answer)]) {
				continue
			}
		}
		return true
	}
	return false
}

func firstAnswerClause(tail string) string {
	trimmed := strings.TrimLeftFunc(tail, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("：:，,。.；;、（）()[]【】\"'“”‘’", r)
	})
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "\n\r。！？!?；;，,"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return strings.TrimSpace(trimmed)
}

func isASCIITokenRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z')
}

func joinChunkContents(chunks []memory.Chunk) string {
	var b strings.Builder
	for i, ch := range chunks {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(ch.Content)
	}
	return b.String()
}

func unreliableChapterDraft(src memory.Source, group *chapterGroup, subject, note string) targetDraft {
	chunk := group.chunks[0]
	seq := effectiveSeq(chunk, 0)
	if len(group.reliableChunks) > 0 {
		chunk = group.reliableChunks[0]
		seq = effectiveSeq(chunk, 0)
	}
	return targetDraft{
		Target: memory.LearningTarget{
			SourceID:       src.ID,
			ChunkID:        chunk.ID,
			Subject:        subject,
			Chapter:        group.chapter,
			Title:          group.chapter,
			ActionGoal:     "",
			Conditions:     []string{},
			SourceLocator:  detailedChunkLocator(chunk),
			OriginTag:      memory.OriginTagExtracted,
			ExpansionState: memory.ExpansionUnreliable,
			GapNote:        ensureChineseGapNote(note, "资料信息不足，暂时无法确定可靠答案；可补充资料或跳过。"),
			Status:         memory.TargetActive,
		},
		ChunkSeq: seq,
	}
}

func unreliableDraftsForGroup(src memory.Source, group *chapterGroup) []targetDraft {
	if len(group.badChunks) == 0 {
		note := "资料信息不足，暂时无法确定可靠答案；可补充资料或跳过。"
		if len(group.gapNotes) > 0 {
			note = group.gapNotes[0]
		}
		return []targetDraft{unreliableChapterDraft(src, group, resolveSubject("", "", src.Subject), note)}
	}
	meta := parseSourceReliabilityMeta(src.MetadataJSON)
	drafts := make([]targetDraft, 0, len(group.badChunks))
	for i, chunk := range group.badChunks {
		_, note := detectUnreliableChunk(chunk, meta)
		if note == "" {
			for _, groupNote := range group.gapNotes {
				if strings.Contains(groupNote, "元数据") {
					note = groupNote
					break
				}
			}
		}
		if note == "" {
			note = "片段信息残缺，无法确定可靠的学习目标或评分依据；可补充资料或跳过。"
		}
		title := group.chapter
		if len(group.badChunks) > 1 {
			title = fmt.Sprintf("%s（解析不可靠片段 %d）", group.chapter, i+1)
		}
		drafts = append(drafts, targetDraft{
			Target: memory.LearningTarget{
				SourceID:       src.ID,
				ChunkID:        chunk.ID,
				Subject:        resolveSubject("", "", src.Subject),
				Chapter:        group.chapter,
				Title:          title,
				ActionGoal:     "",
				Conditions:     []string{},
				SourceLocator:  detailedChunkLocator(chunk),
				OriginTag:      memory.OriginTagExtracted,
				ExpansionState: memory.ExpansionUnreliable,
				GapNote:        note,
				Status:         memory.TargetActive,
			},
			ChunkSeq: effectiveSeq(chunk, 0),
		})
	}
	return drafts
}

func reconcileExpandedChapter(store *memory.Store, src memory.Source, group *chapterGroup, drafts []targetDraft, opts TargetExpandOptions) error {
	all, err := store.ListLearningTargets(memory.TargetFilter{SourceID: src.ID})
	if err != nil {
		return fmt.Errorf("读取待升级目标失败: %w", err)
	}
	existing := filterChapterTargets(currentTargets(all), group.chapter)
	used := make([]bool, len(existing))
	placeholderMatched := false

	for i := range drafts {
		target := drafts[i].Target
		target.Chapter = group.chapter
		target.SourceID = src.ID
		if draftChunk, ok := findChunkBySeq(group.reliableChunks, drafts[i].ChunkSeq); ok && drafts[i].ChunkSeq > 0 {
			target.ChunkID = draftChunk.ID
			if strings.TrimSpace(target.SourceLocator) == "" {
				target.SourceLocator = detailedChunkLocator(draftChunk)
			}
		}
		if target.ChunkID == "" && len(group.reliableChunks) > 0 {
			target.ChunkID = group.reliableChunks[0].ID
		}

		match := matchExpansionTarget(existing, used, target, group.chapter, &placeholderMatched)
		reused := match >= 0
		reusedExpanded := false
		if reused {
			old := existing[match]
			used[match] = true
			target.ID = old.ID
			target.KPID = old.KPID
			target.Status = old.Status
			target.PersonalTag = old.PersonalTag
			target.PersonalNote = old.PersonalNote
			target.MergedIntoID = ""
			reusedExpanded = old.ExpansionState == memory.ExpansionExpanded
		}

		if target.ExpansionState == memory.ExpansionExpanded && target.KPID == "" {
			kpID, err := ensureExpandedTargetKP(store, src, target)
			if err != nil {
				return err
			}
			target.KPID = kpID
		}
		if reused && !reusedExpanded {
			if _, err := store.SaveLearningTarget(target, false); err != nil {
				return fmt.Errorf("保存展开目标失败: %w", err)
			}
		} else {
			if _, err := store.SaveLearningTarget(target); err != nil {
				return fmt.Errorf("保存展开目标失败: %w", err)
			}
		}
	}

	for i, old := range existing {
		if used[i] || old.Status == memory.TargetArchived || old.Status == memory.TargetMerged {
			continue
		}
		archive := isOutlineCoarsePlaceholder(old, group.chapter)
		if opts.ForceReexpand && old.ExpansionState == memory.ExpansionExpanded {
			archive = true
		}
		if len(group.reliableChunks) > 0 && old.ExpansionState == memory.ExpansionUnreliable &&
			old.OriginalQuestion == nil && normalizeLabel(old.Title) == normalizeLabel(group.chapter) {
			archive = true
		}
		if !archive {
			continue
		}
		old.Status = memory.TargetArchived
		if _, err := store.UpdateLearningTargetMeta(old); err != nil {
			return fmt.Errorf("归档旧章节占位目标失败: %w", err)
		}
	}
	return nil
}

func matchExpansionTarget(existing []memory.LearningTarget, used []bool, target memory.LearningTarget, chapter string, placeholderMatched *bool) int {
	for i, old := range existing {
		if used[i] {
			continue
		}
		if old.OriginalQuestion != nil && target.OriginalQuestion != nil &&
			normalizeLabel(old.OriginalQuestion.Question) == normalizeLabel(target.OriginalQuestion.Question) {
			return i
		}
	}
	for i, old := range existing {
		if used[i] {
			continue
		}
		if normalizeLabel(old.Title) != "" && normalizeLabel(old.Title) == normalizeLabel(target.Title) {
			return i
		}
	}
	for i, old := range existing {
		if used[i] || old.OriginalQuestion != nil || target.OriginalQuestion != nil {
			continue
		}
		if placeholderMatched != nil && !*placeholderMatched && isOutlineCoarsePlaceholder(old, chapter) {
			*placeholderMatched = true
			return i
		}
	}
	for i, old := range existing {
		if used[i] || !sameChapter(old.Chapter, chapter) {
			continue
		}
		if old.ChunkID != "" && old.ChunkID == target.ChunkID &&
			old.SourceLocator != "" && old.SourceLocator == target.SourceLocator &&
			targetTitleSimilarity(old.Title, target.Title) >= 0.4 {
			return i
		}
	}
	return -1
}

func ensureExpandedTargetKP(store *memory.Store, src memory.Source, target memory.LearningTarget) (string, error) {
	if strings.TrimSpace(target.KPID) != "" {
		if kp, err := store.GetKnowledgePoint(target.KPID); err == nil && kp.SourceID == src.ID {
			return kp.ID, nil
		}
	}
	points, err := store.ListKnowledgePoints(memory.KPFilter{SourceID: src.ID})
	if err != nil {
		return "", fmt.Errorf("读取同资料知识点失败: %w", err)
	}
	bestID, bestScore := "", 0.0
	for _, kp := range points {
		score := targetTitleSimilarity(kp.Title, target.Title)
		if score > bestScore {
			bestScore = score
			bestID = kp.ID
		}
	}
	if bestID != "" && bestScore >= 0.6 {
		return bestID, nil
	}
	subject := strings.TrimSpace(target.Subject)
	if subject == "" {
		subject = resolveSubject("", "", src.Subject)
	}
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID:      src.ID,
		ChunkID:       target.ChunkID,
		Subject:       subject,
		Title:         target.Title,
		Summary:       target.ActionGoal,
		SourceLocator: target.SourceLocator,
		Status:        memory.StatusUntested,
		Enabled:       true,
	})
	if err != nil {
		return "", fmt.Errorf("创建配套知识点失败: %w", err)
	}
	return kp.ID, nil
}

func materializeDraftChunkIDs(drafts []targetDraft, savedChunks []memory.Chunk, groups []*chapterGroup) []targetDraft {
	bySeq := map[int]memory.Chunk{}
	for i, ch := range savedChunks {
		bySeq[effectiveSeq(ch, i)] = ch
	}
	assignChunk := func(target *memory.LearningTarget, ch memory.Chunk) {
		target.ChunkID = ch.ID
		if target.OriginalQuestion != nil && target.OriginalQuestion.ChunkID == "" {
			target.OriginalQuestion.ChunkID = ch.ID
		}
	}
	for i := range drafts {
		if ch, ok := bySeq[drafts[i].ChunkSeq]; ok {
			assignChunk(&drafts[i].Target, ch)
			continue
		}
		if drafts[i].Target.ChunkID != "" {
			continue
		}
		if group := findChapterGroup(groups, drafts[i].Target.Chapter); group != nil {
			if len(group.reliableChunks) > 0 {
				if ch, ok := bySeq[group.reliableChunks[0].Seq]; ok {
					assignChunk(&drafts[i].Target, ch)
					drafts[i].ChunkSeq = ch.Seq
					continue
				}
			}
			if len(group.chunks) > 0 {
				if ch, ok := bySeq[group.chunks[0].Seq]; ok {
					assignChunk(&drafts[i].Target, ch)
					drafts[i].ChunkSeq = ch.Seq
				}
			}
		}
	}
	return drafts
}

func assignChunkIDs(chunks []memory.Chunk) []memory.Chunk {
	used := make(map[string]bool, len(chunks))
	for _, ch := range chunks {
		if ch.ID != "" {
			used[ch.ID] = true
		}
	}
	for i := range chunks {
		if chunks[i].ID != "" {
			continue
		}
		chunks[i].ID = newKnowledgeID(used)
		used[chunks[i].ID] = true
	}
	return chunks
}

func archiveSupersededOutlinePlaceholders(store *memory.Store, sourceID string, updates []memory.LearningTarget) error {
	if len(updates) == 0 {
		return nil
	}
	updatedIDs := make(map[string]bool, len(updates))
	updatedChapters := make([]string, 0, len(updates))
	for _, update := range updates {
		updatedIDs[update.ID] = true
		updatedChapters = append(updatedChapters, update.Chapter)
	}
	targets, err := store.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
	if err != nil {
		return fmt.Errorf("读取迁移后的学习目标失败: %w", err)
	}
	for _, target := range currentTargets(targets) {
		if updatedIDs[target.ID] || !isOutlineCoarsePlaceholder(target, target.Chapter) {
			continue
		}
		covered := false
		for _, chapter := range updatedChapters {
			if sameChapter(target.Chapter, chapter) {
				covered = true
				break
			}
		}
		if !covered {
			continue
		}
		target.Status = memory.TargetArchived
		if _, err := store.UpdateLearningTargetMeta(target); err != nil {
			return fmt.Errorf("归档被修订目标取代的粗粒度占位目标失败: %w", err)
		}
	}
	return nil
}

func assignMigrationTargetIDs(oldTargets []memory.LearningTarget, updates []memory.LearningTarget) []memory.LearningTarget {
	pool := currentTargets(oldTargets)
	used := make([]bool, len(pool))
	usedIDs := map[string]bool{}
	for _, old := range pool {
		usedIDs[old.ID] = true
	}
	for i := range updates {
		match := matchMigrationTarget(pool, used, updates[i])
		if match >= 0 {
			used[match] = true
			old := pool[match]
			updates[i].ID = old.ID
			if updates[i].KPID == "" {
				updates[i].KPID = old.KPID
			}
			updates[i].PersonalTag = old.PersonalTag
			updates[i].PersonalNote = old.PersonalNote
			continue
		}
		updates[i].ID = newKnowledgeID(usedIDs)
		usedIDs[updates[i].ID] = true
	}
	return updates
}

func matchMigrationTarget(pool []memory.LearningTarget, used []bool, update memory.LearningTarget) int {
	for i, old := range pool {
		if used[i] || old.OriginalQuestion == nil || update.OriginalQuestion == nil {
			continue
		}
		oldQ := normalizeLabel(old.OriginalQuestion.Question)
		newQ := normalizeLabel(update.OriginalQuestion.Question)
		if oldQ != "" && oldQ == newQ {
			return i
		}
		if old.OriginalQuestion.QuestionNo != "" &&
			old.OriginalQuestion.QuestionNo == update.OriginalQuestion.QuestionNo &&
			old.OriginalQuestion.PageNo == update.OriginalQuestion.PageNo {
			return i
		}
	}
	for i, old := range pool {
		if used[i] || !sameChapter(old.Chapter, update.Chapter) {
			continue
		}
		if normalizeLabel(old.Title) != "" && normalizeLabel(old.Title) == normalizeLabel(update.Title) {
			return i
		}
	}
	for i, old := range pool {
		if used[i] {
			continue
		}
		if normalizeLabel(old.Title) != "" && normalizeLabel(old.Title) == normalizeLabel(update.Title) {
			return i
		}
	}
	for i, old := range pool {
		if used[i] {
			continue
		}
		if normalizeLabel(old.ActionGoal) != "" && normalizeLabel(old.ActionGoal) == normalizeLabel(update.ActionGoal) {
			return i
		}
	}
	newLoc := normalizeLabel(update.SourceLocator)
	if newLoc != "" {
		exactLocations := make([]int, 0, 2)
		for i, old := range pool {
			if used[i] || !sameChapter(old.Chapter, update.Chapter) {
				continue
			}
			if normalizeLabel(old.SourceLocator) == newLoc {
				exactLocations = append(exactLocations, i)
			}
		}
		if len(exactLocations) == 1 {
			return exactLocations[0]
		}
	}
	for i, old := range pool {
		if used[i] || !sameChapter(old.Chapter, update.Chapter) {
			continue
		}
		oldLoc := normalizeLabel(old.SourceLocator)
		if oldLoc == "" || newLoc == "" {
			continue
		}
		locMatch := oldLoc == newLoc || strings.Contains(oldLoc, newLoc) || strings.Contains(newLoc, oldLoc)
		if locMatch && (targetTitleSimilarity(old.Title, update.Title) >= 0.4 || targetTitleSimilarity(old.ActionGoal, update.ActionGoal) >= 0.5) {
			return i
		}
	}
	return -1
}

func newKnowledgeID(used map[string]bool) string {
	for attempt := 0; attempt < 4; attempt++ {
		var b [16]byte
		if _, err := rand.Read(b[:]); err == nil {
			id := hex.EncodeToString(b[:])
			if !used[id] {
				return id
			}
		}
	}
	for {
		id := fmt.Sprintf("%x%x", time.Now().UnixNano(), len(used))
		if !used[id] {
			return id
		}
		used[id] = true
	}
}

func mergeLocatorText(a, b string) string {
	parts := make([]string, 0, 2)
	seen := map[string]bool{}
	add := func(value string) {
		for _, piece := range strings.FieldsFunc(value, func(r rune) bool {
			return r == '；' || r == ';' || r == '\n'
		}) {
			piece = strings.TrimSpace(piece)
			if piece == "" || seen[normalizeLabel(piece)] {
				continue
			}
			seen[normalizeLabel(piece)] = true
			parts = append(parts, piece)
		}
	}
	add(a)
	add(b)
	return strings.Join(parts, "；")
}

func normalizeLabel(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func targetTitleSimilarity(a, b string) float64 {
	an, bn := normalizeLabel(a), normalizeLabel(b)
	if an == "" || bn == "" {
		return 0
	}
	if an == bn {
		return 1
	}
	if utf8.RuneCountInString(an) >= 3 && (strings.Contains(an, bn) || strings.Contains(bn, an)) {
		return 0.85
	}
	ar, br := []rune(an), []rune(bn)
	gramsA := runeBigrams(ar)
	gramsB := runeBigrams(br)
	union := 0
	inter := 0
	for gram := range gramsA {
		union++
		if gramsB[gram] {
			inter++
		}
	}
	for gram := range gramsB {
		if !gramsA[gram] {
			union++
		}
	}
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func runeBigrams(runes []rune) map[string]bool {
	out := map[string]bool{}
	if len(runes) == 1 {
		out[string(runes)] = true
		return out
	}
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = true
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func uniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func uniqueJoin(values []string, sep string) string {
	return strings.Join(uniqueStrings(values), sep)
}

func currentTargets(targets []memory.LearningTarget) []memory.LearningTarget {
	out := make([]memory.LearningTarget, 0, len(targets))
	for _, target := range targets {
		if target.Status == memory.TargetArchived || target.Status == memory.TargetMerged {
			continue
		}
		out = append(out, target)
	}
	return out
}

func filterChapterTargets(targets []memory.LearningTarget, chapter string) []memory.LearningTarget {
	out := make([]memory.LearningTarget, 0)
	for _, target := range targets {
		if sameChapter(target.Chapter, chapter) {
			out = append(out, target)
		}
	}
	return out
}

func currentChapterTargets(targets []memory.LearningTarget, chapter string, state memory.TargetExpansionState) []memory.LearningTarget {
	out := make([]memory.LearningTarget, 0)
	for _, target := range currentTargets(targets) {
		if sameChapter(target.Chapter, chapter) && target.ExpansionState == state {
			out = append(out, target)
		}
	}
	return sortChapterTargets(out)
}

func sortChapterTargets(targets []memory.LearningTarget) []memory.LearningTarget {
	out := append([]memory.LearningTarget(nil), targets...)
	sort.SliceStable(out, func(i, j int) bool {
		left, right := expansionSortRank(out[i].ExpansionState), expansionSortRank(out[j].ExpansionState)
		if left != right {
			return left < right
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func expansionSortRank(state memory.TargetExpansionState) int {
	switch state {
	case memory.ExpansionExpanded:
		return 0
	case memory.ExpansionCoarse:
		return 1
	case memory.ExpansionUnreliable:
		return 2
	}
	return 3
}

func targetsInChapterOrder(targets []memory.LearningTarget, groups []*chapterGroup) []memory.LearningTarget {
	out := make([]memory.LearningTarget, 0, len(targets))
	used := make([]bool, len(targets))
	for _, group := range groups {
		chapterTargets := make([]memory.LearningTarget, 0)
		for i, target := range targets {
			if used[i] || !sameChapter(target.Chapter, group.chapter) {
				continue
			}
			used[i] = true
			chapterTargets = append(chapterTargets, target)
		}
		out = append(out, sortChapterTargets(chapterTargets)...)
	}
	for i, target := range targets {
		if !used[i] {
			out = append(out, target)
		}
	}
	return out
}
