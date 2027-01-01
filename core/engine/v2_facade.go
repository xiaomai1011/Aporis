package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

func (h *Harness) v2Store() (*memory.Store, error) {
	if h == nil || h.store == nil {
		return nil, errors.New("Harness 记忆库未就绪")
	}
	return h.store, nil
}

func v2ManagedPageCount(chunks []memory.Chunk, filePath string) int {
	maxPage := 0
	for _, chunk := range chunks {
		if chunk.PageNo > maxPage {
			maxPage = chunk.PageNo
		}
	}
	if maxPage > 0 {
		return maxPage
	}
	if strings.EqualFold(filepath.Ext(strings.TrimSpace(filePath)), ".pdf") {
		return 1
	}
	return 1
}

func v2ManagedFileFromCopy(copy ingest.ManagedFileCopy, existingID, sourceID string) memory.ManagedFile {
	return memory.ManagedFile{
		ID:          strings.TrimSpace(existingID),
		ContentHash: strings.TrimSpace(copy.ContentHash),
		OrigName:    strings.TrimSpace(copy.OrigName),
		StoredPath:  strings.TrimSpace(copy.StoredPath),
		MIMEType:    strings.TrimSpace(copy.MIMEType),
		PageCount:   copy.PageCount,
		ByteSize:    copy.ByteSize,
		SourceID:    strings.TrimSpace(sourceID),
	}
}

func (h *Harness) v2EnsureManagedSource(parsed *ingest.Result, sourceID string) (memory.Source, []memory.Chunk, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.Source{}, nil, err
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID != "" {
		if source, getErr := store.GetSource(sourceID); getErr == nil {
			chunks, listErr := store.ListChunks(source.ID)
			if listErr != nil {
				return memory.Source{}, nil, listErr
			}
			if len(chunks) == 0 && len(parsed.Chunks) > 0 {
				if saveErr := store.SaveChunks(source.ID, parsed.Chunks); saveErr != nil {
					return memory.Source{}, nil, saveErr
				}
				chunks, listErr = store.ListChunks(source.ID)
				if listErr != nil {
					return memory.Source{}, nil, listErr
				}
			}
			return source, chunks, nil
		}
		parsed.Source.ID = sourceID
	}
	source, err := store.SaveSource(parsed.Source)
	if err != nil {
		return memory.Source{}, nil, err
	}
	if err := store.SaveChunks(source.ID, parsed.Chunks); err != nil {
		return memory.Source{}, nil, err
	}
	chunks, err := store.ListChunks(source.ID)
	if err != nil {
		return memory.Source{}, nil, err
	}
	return source, chunks, nil
}

// ImportManagedFile 解析并托管一份本地资料，仅落库 source 与 chunks，不阻塞做旧版考点树抽取。
func (h *Harness) ImportManagedFile(
	ctx context.Context,
	sourcesDir, filePath, subject string,
) (memory.ManagedFile, memory.Source, []memory.Chunk, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	ctx = normalizeFacadeContext(ctx)
	if err := ctx.Err(); err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	sourcesDir = strings.TrimSpace(sourcesDir)
	filePath = strings.TrimSpace(filePath)
	if sourcesDir == "" {
		return memory.ManagedFile{}, memory.Source{}, nil, errors.New("托管目录不能为空")
	}
	if filePath == "" {
		return memory.ManagedFile{}, memory.Source{}, nil, errors.New("资料路径不能为空")
	}

	parsed, err := ingest.IngestFile(filePath, ingest.Options{Subject: strings.TrimSpace(subject)})
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	if parsed == nil {
		return memory.ManagedFile{}, memory.Source{}, nil, errors.New("资料解析结果为空")
	}
	pageCount := v2ManagedPageCount(parsed.Chunks, filePath)
	copied, err := ingest.StoreManagedFileFromPath(sourcesDir, filePath, pageCount)
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}

	existing, found, err := store.FindManagedFileByHash(copied.ContentHash)
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	sourceID := ""
	if found {
		sourceID = strings.TrimSpace(existing.SourceID)
	}
	source, chunks, err := h.v2EnsureManagedSource(parsed, sourceID)
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	managedInput := v2ManagedFileFromCopy(copied, existing.ID, source.ID)
	managed, err := store.UpsertManagedFile(managedInput)
	if err != nil {
		return memory.ManagedFile{}, memory.Source{}, nil, err
	}
	if strings.TrimSpace(managed.SourceID) == "" {
		if err := store.UpdateManagedFileSourceID(managed.ID, source.ID); err != nil {
			return memory.ManagedFile{}, memory.Source{}, nil, err
		}
		managed.SourceID = source.ID
	}
	if !strings.EqualFold(strings.TrimSpace(managed.SourceID), strings.TrimSpace(source.ID)) {
		actual, getErr := store.GetSource(managed.SourceID)
		if getErr != nil {
			return memory.ManagedFile{}, memory.Source{}, nil, fmt.Errorf("托管文件绑定的资料不存在: %w", getErr)
		}
		actualChunks, listErr := store.ListChunks(actual.ID)
		if listErr != nil {
			return memory.ManagedFile{}, memory.Source{}, nil, listErr
		}
		source, chunks = actual, actualChunks
	}
	if chunks == nil {
		chunks = []memory.Chunk{}
	}
	return managed, source, chunks, nil
}

// CreateV2Session 新建一条粗粒度学习会话；fileID 非空时立即挂为当前文件。
func (h *Harness) CreateV2Session(title, folder, fileID string) (memory.StudySession, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.StudySession{}, err
	}
	fileID = strings.TrimSpace(fileID)
	if fileID != "" {
		if _, err := store.GetManagedFile(fileID); err != nil {
			return memory.StudySession{}, err
		}
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新学习会话"
	}
	session, err := store.CreateStudySession(memory.StudySession{
		Title:  title,
		Folder: strings.TrimSpace(folder),
	})
	if err != nil {
		return memory.StudySession{}, err
	}
	if fileID == "" {
		return session, nil
	}
	if err := store.AttachFileToSession(session.ID, fileID, "primary"); err != nil {
		_ = store.DeleteStudySession(session.ID)
		return memory.StudySession{}, err
	}
	updated, err := store.GetStudySession(session.ID)
	if err != nil {
		return memory.StudySession{}, err
	}
	return updated, nil
}

// AttachFileToV2Session 解析并托管资料后挂接到既有粗会话，保留全部既有消息与上下文。
func (h *Harness) AttachFileToV2Session(
	ctx context.Context,
	sessionID, sourcesDir, filePath string,
) (memory.ManagedFile, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.ManagedFile{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return memory.ManagedFile{}, errors.New("缺少会话 ID")
	}
	if _, err := store.GetStudySession(sessionID); err != nil {
		return memory.ManagedFile{}, err
	}
	managed, _, _, err := h.ImportManagedFile(ctx, sourcesDir, filePath, "")
	if err != nil {
		return memory.ManagedFile{}, err
	}
	if err := store.AttachFileToSession(sessionID, managed.ID, "primary"); err != nil {
		return memory.ManagedFile{}, err
	}
	return managed, nil
}

// ListV2Sessions 列出粗会话，默认过滤归档会话。
func (h *Harness) ListV2Sessions(includeArchived bool) ([]memory.StudySession, error) {
	store, err := h.v2Store()
	if err != nil {
		return nil, err
	}
	return store.ListStudySessions(includeArchived)
}

// GetV2Session 读取粗会话、挂接文件与按序原始消息。
func (h *Harness) GetV2Session(
	sessionID string,
) (memory.StudySession, []memory.ManagedFile, []memory.SessionMessage, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.StudySession{}, nil, nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return memory.StudySession{}, nil, nil, errors.New("缺少会话 ID")
	}
	session, err := store.GetStudySession(sessionID)
	if err != nil {
		return memory.StudySession{}, nil, nil, err
	}
	files, err := store.ListSessionFiles(session.ID)
	if err != nil {
		return memory.StudySession{}, nil, nil, err
	}
	messages, err := store.ListSessionMessages(session.ID)
	if err != nil {
		return memory.StudySession{}, nil, nil, err
	}
	return session, files, messages, nil
}

// UpdateV2SessionPage 更新粗会话当前页码。
func (h *Harness) UpdateV2SessionPage(sessionID string, page int) error {
	store, err := h.v2Store()
	if err != nil {
		return err
	}
	return store.UpdateStudySessionPage(strings.TrimSpace(sessionID), page)
}

// DeleteV2Session 删除粗会话并级联清理挂接关系与消息。
func (h *Harness) DeleteV2Session(sessionID string) error {
	store, err := h.v2Store()
	if err != nil {
		return err
	}
	return store.DeleteStudySession(strings.TrimSpace(sessionID))
}

// CompactV2Session 转发后台前情备忘压缩。
func (h *Harness) CompactV2Session(ctx context.Context, sessionID string) (pedagogy.V2CompactResult, error) {
	if h == nil || h.tutor == nil {
		return pedagogy.V2CompactResult{}, errors.New("Harness 教学编排器未就绪")
	}
	return h.tutor.CompactV2Session(normalizeFacadeContext(ctx), strings.TrimSpace(sessionID))
}

// GetLearnerProfile 转发跨会话学习小档案读取。
func (h *Harness) GetLearnerProfile() (memory.LearnerProfile, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.LearnerProfile{}, err
	}
	return store.GetLearnerProfile()
}

// SaveLearnerProfile 转发跨会话学习小档案写入。
func (h *Harness) SaveLearnerProfile(content string) (memory.LearnerProfile, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.LearnerProfile{}, err
	}
	return store.SaveLearnerProfile(content)
}

// RunV2Turn 执行一轮 v2 结构化教学对话。
func (h *Harness) RunV2Turn(ctx context.Context, req pedagogy.V2TurnRequest) (pedagogy.V2TurnResult, error) {
	if h == nil || h.tutor == nil {
		return pedagogy.V2TurnResult{}, errors.New("Harness 教学编排器未就绪")
	}
	return h.tutor.RunV2Turn(normalizeFacadeContext(ctx), req)
}

// DistillV2Turn 在后台静默提炼或归并原子概念卡并同步 Obsidian Markdown。
func (h *Harness) DistillV2Turn(ctx context.Context, req pedagogy.DistillRequest) (pedagogy.DistillResult, error) {
	if h == nil || h.tutor == nil {
		return pedagogy.DistillResult{}, errors.New("Harness 教学编排器未就绪")
	}
	if strings.TrimSpace(req.NotesDir) == "" {
		req.NotesDir = h.notesDir
	}
	return h.tutor.DistillV2Turn(normalizeFacadeContext(ctx), req)
}

// StartV2Quiz 发起随堂快测或综合小测。
func (h *Harness) StartV2Quiz(ctx context.Context, req pedagogy.V2QuizStartRequest) (*pedagogy.V2QuizSession, error) {
	if h == nil || h.tutor == nil {
		return nil, errors.New("Harness 教学编排器未就绪")
	}
	return h.tutor.StartV2Quiz(normalizeFacadeContext(ctx), req)
}

// RequestV2QuizHint 为一道检验题返回自然渐进提示。
func (h *Harness) RequestV2QuizHint(
	ctx context.Context,
	quiz *pedagogy.V2QuizSession,
	itemIndex int,
) (string, error) {
	if h == nil || h.tutor == nil {
		return "", errors.New("Harness 教学编排器未就绪")
	}
	return h.tutor.RequestV2QuizHint(normalizeFacadeContext(ctx), quiz, itemIndex)
}

// SubmitV2Quiz 交卷批改、揭示错题出处并静默回写概念卡。
func (h *Harness) SubmitV2Quiz(
	ctx context.Context,
	quiz *pedagogy.V2QuizSession,
	answers []string,
	notesDir string,
) (*pedagogy.V2QuizSession, error) {
	if h == nil || h.tutor == nil {
		return nil, errors.New("Harness 教学编排器未就绪")
	}
	if strings.TrimSpace(notesDir) == "" {
		notesDir = h.notesDir
	}
	return h.tutor.SubmitV2Quiz(normalizeFacadeContext(ctx), quiz, answers, notesDir)
}

// ListConceptCards 转发原子概念卡列表查询。
func (h *Harness) ListConceptCards(filter memory.ConceptCardFilter) ([]memory.ConceptCard, error) {
	store, err := h.v2Store()
	if err != nil {
		return nil, err
	}
	return store.ListConceptCards(filter)
}

// GetConceptCardWithLinks 读取概念卡及其双向关联。
func (h *Harness) GetConceptCardWithLinks(cardID string) (memory.ConceptCard, []memory.ConceptLink, error) {
	store, err := h.v2Store()
	if err != nil {
		return memory.ConceptCard{}, nil, err
	}
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return memory.ConceptCard{}, nil, errors.New("缺少概念卡 ID")
	}
	card, err := store.GetConceptCard(cardID)
	if err != nil {
		return memory.ConceptCard{}, nil, err
	}
	links, err := store.ListConceptLinks(card.ID)
	if err != nil {
		return memory.ConceptCard{}, nil, err
	}
	return card, links, nil
}

// SaveConceptCardAndSync 写入概念卡与关联，并原子同步 Obsidian Markdown，绝不触碰 session_messages。
func (h *Harness) SaveConceptCardAndSync(
	card memory.ConceptCard,
	links []memory.ConceptLink,
) (memory.ConceptCard, error) {
	store, err := h.v2Store()
	if err != nil {
		return card, err
	}
	saved, err := store.SaveConceptCard(card)
	if err != nil {
		return card, err
	}
	if links != nil {
		if err := store.SetConceptCardLinks(saved.ID, links); err != nil {
			return saved, err
		}
	}
	if strings.TrimSpace(h.notesDir) != "" {
		if _, err := memory.SyncConceptCardAndPersistPath(store, h.notesDir, saved.ID); err != nil {
			return saved, err
		}
		if reloaded, getErr := store.GetConceptCard(saved.ID); getErr == nil {
			saved = reloaded
		}
	}
	return saved, nil
}

// DeleteConceptCardAndSync 软删概念卡并移除其 Obsidian Markdown，绝不触碰 session_messages。
func (h *Harness) DeleteConceptCardAndSync(cardID string) error {
	store, err := h.v2Store()
	if err != nil {
		return err
	}
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return errors.New("缺少概念卡 ID")
	}
	card, err := store.GetConceptCard(cardID)
	if err != nil {
		return err
	}
	if err := store.SoftDeleteConceptCard(card.ID); err != nil {
		return err
	}
	if strings.TrimSpace(card.MarkdownPath) != "" && strings.TrimSpace(h.notesDir) != "" {
		if err := memory.RemoveConceptCardMarkdown(h.notesDir, card.MarkdownPath); err != nil {
			return err
		}
	}
	return nil
}

// NotesDir 返回概念卡 Markdown 镜像根目录。
func (h *Harness) NotesDir() string {
	if h == nil {
		return ""
	}
	return h.notesDir
}
