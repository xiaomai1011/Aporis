package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
	"github.com/xiaomai1011/Aporis/desktop/studio"
	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

// tools/build-windows.go enables the embedded Studio WebView only after installing
// the MyGo v0.11.1 WebView2 shutdown cleanup patch.
var webViewCleanup string

func embeddedStudioEnabled() bool {
	return runtime.GOOS != "windows" || webViewCleanup == "enabled"
}

// Exactly 2 primary spaces + secondary Settings drawer.
const (
	SpaceDesk     = "desk"
	SpaceLibrary  = "library"
	SpaceSettings = "settings"
)

// StateOptions allows headless tests to inject isolated config dir, memory secrets, and custom provider.
type StateOptions struct {
	ConfigDir string
	Secrets   SecretStore
	Window    *mygo.Window
	Provider  llm.Provider
}

// AppState is the single-threaded UI state & controller for Aporis v2.
// Background goroutines always dispatch state mutations back via postUI().
type AppState struct {
	// Navigation & Layout (strictly 2 primary spaces)
	ActiveSpace    string
	ShowEmptyFocus bool
	ZenFocus       bool
	RightOpen      bool
	StudioMode     string // "pdf" | "handout" | "text"
	StudioZoom     float64
	ShowStudioMenu bool
	SplitPct       float32

	// Coarse Sessions (Desk)
	Sessions        []memory.StudySession
	ActiveSession   *memory.StudySession
	ActiveFiles     []memory.ManagedFile
	ActiveFileChunks []memory.Chunk
	Messages        []memory.SessionMessage
	CurrentPage     int
	TotalPages      int
	ActiveHandout   *memory.DynamicHandout

	// Composer & Micro-Interactions
	EmptyTopicInput string
	DraftInput      string
	PendingAttach   []memory.SessionMessageAttachment
	ShowSlashMenu   bool
	CropModeActive  bool
	StreamingText   string
	WhisperStatus   string
	Busy            bool
	ErrorNotice     string
	ToastNotice     string // Used only for explicit user actions like Copy/Save settings; NEVER for background KB distill!

	// On-Demand Quiz ("考考我")
	ActiveQuiz      *pedagogy.V2QuizSession
	QuizModeInput   string // "quick" | "comprehensive"
	QuizAnswers     []string
	QuizCurtainOn   bool

	// Fine Knowledge Base ("知识库")
	ConceptCards     []memory.ConceptCard
	ConceptFilter    string // "all" | "needs_review" | "verified"
	ConceptQuery     string
	SelectedCardID   string
	SelectedCard     *memory.ConceptCard
	SelectedLinks    []memory.ConceptLink
	CardEditing      bool
	EditCore         string
	EditBoundaries   string
	EditInsights     string
	EditPitfalls     string
	EditCourse       string
	LastKBUpdateAt   time.Time
	LastKBMergedName string

	// Settings & Developer Diagnostics (hidden by default)
	Cfg               AppConfig
	APIKeyInput       string
	APIKeySaved       bool
	WebSearchKeyInput string
	WebSearchKeySaved bool
	AvailableModels   []string
	ModelsLoading     bool
	ModelsStatus      string
	AgentSpecDraft       string
	AgentSpecStatus      string
	LearnerProfileDraft  string
	LearnerProfileStatus string
	DevTraces            []string

	// Internal runtime resources
	configDir       string
	secrets         SecretStore
	customProvider  llm.Provider
	window          *mygo.Window
	invalidateMu    sync.RWMutex
	invalidate      func()
	pendingMu       sync.Mutex
	pending         []func()
	wg              sync.WaitGroup
	ctx             context.Context
	cancel          context.CancelFunc
	chatCancel      context.CancelFunc
	harness         *engine.Harness
	provider        llm.Provider
	studioServer    *studio.Server
	studioWV        *mygo.WebView
	studioReady     bool
	studioLoadedURL string
	sessionEpoch    uint64
	mdOpts          any
	mdOptsDark      bool
}

// NewAppState loads isolated config, OS keychain secrets, SQLite Schema v4 Harness,
// and starts the loopback Studio asset server.
func NewAppState(opts StateOptions) (*AppState, error) {
	configDir := resolveConfigDir(opts.ConfigDir)
	cfg, err := LoadAppConfig(configDir)
	if err != nil {
		return nil, err
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = mygoSecretStore{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	st := &AppState{
		ActiveSpace:    SpaceDesk,
		ShowEmptyFocus: true,
		RightOpen:      true,
		StudioMode:     "handout",
		StudioZoom:     1.0,
		SplitPct:       53,
		CurrentPage:    1,
		QuizModeInput:  "quick",
		ConceptFilter:  "all",
		Cfg:            cfg,
		configDir:      configDir,
		secrets:        secrets,
		customProvider: opts.Provider,
		window:         opts.Window,
		ctx:            ctx,
		cancel:         cancel,
	}
	if srv, err := studio.NewServer(); err == nil {
		st.studioServer = srv
	}
	if key, err := secrets.Get(apiKeySecretKey); err == nil && strings.TrimSpace(key) != "" {
		st.APIKeySaved = true
	}
	if key, err := secrets.Get(webSearchSecretKey); err == nil && strings.TrimSpace(key) != "" {
		st.WebSearchKeySaved = true
	}
	if spec, err := engine.LoadAgentSpec(cfg.AgentSpecPath); err == nil {
		st.AgentSpecDraft = spec
		st.AgentSpecStatus = fmt.Sprintf("已加载（%d 字）", utf8.RuneCountInString(spec))
	} else {
		st.AgentSpecStatus = "未加载"
	}
	if err := st.ReloadHarness(); err != nil {
		cancel()
		if st.studioServer != nil {
			_ = st.studioServer.Close()
		}
		return nil, err
	}
	st.bindStudioBridge()
	st.RefreshAll()
	st.loadLearnerProfileDraft()
	if len(st.Sessions) > 0 {
		st.ShowEmptyFocus = false
		st.SelectSession(st.Sessions[0].ID)
	}
	if st.Cfg.ProviderMode == "openai" || st.Cfg.ProviderMode == "ollama" {
		st.FetchModelsAsync()
	}
	return st, nil
}

// SourcesDir returns the local managed copy folder (<configDir>/sources).
func (s *AppState) SourcesDir() string {
	return filepath.Join(s.configDir, "sources")
}

// SetInvalidate hooks MyGo's UI redraw trigger.
func (s *AppState) SetInvalidate(fn func()) {
	s.invalidateMu.Lock()
	s.invalidate = fn
	s.invalidateMu.Unlock()
}

func (s *AppState) triggerInvalidate() {
	s.invalidateMu.RLock()
	fn := s.invalidate
	s.invalidateMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (s *AppState) postUI(fn func()) {
	if fn == nil {
		return
	}
	s.pendingMu.Lock()
	s.pending = append(s.pending, fn)
	s.pendingMu.Unlock()
	s.triggerInvalidate()
}

// DrainPending runs queued UI mutations on the UI thread.
func (s *AppState) DrainPending() {
	s.pendingMu.Lock()
	if len(s.pending) == 0 {
		s.pendingMu.Unlock()
		return
	}
	batch := s.pending
	s.pending = nil
	s.pendingMu.Unlock()
	for _, fn := range batch {
		fn()
	}
}

// WaitIdle drains background goroutines and pending UI updates (used by tests).
func (s *AppState) WaitIdle() {
	s.wg.Wait()
	s.DrainPending()
}

func (s *AppState) launchOp(fn func(ctx context.Context)) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn(s.ctx)
	}()
}

// Close releases background tasks, the single persistent Studio WebView, loopback server, and SQLite.
func (s *AppState) Close() error {
	if s == nil {
		return nil
	}
	studio.ClearBridgeHandlers()
	if s.chatCancel != nil {
		s.chatCancel()
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	var firstErr error
	if s.studioWV != nil {
		wv := s.studioWV
		s.studioWV = nil
		func() {
			defer func() { _ = recover() }()
			if !wv.IsDestroyed() {
				wv.Destroy()
			}
		}()
	}
	if s.studioServer != nil {
		if err := s.studioServer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.studioServer = nil
	}
	if s.harness != nil {
		if err := s.harness.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.harness = nil
	}
	return firstErr
}

// ReloadHarness builds the provider, grounder, and SQLite v4 Harness from current config.
func (s *AppState) ReloadHarness() error {
	prov, err := s.buildProvider()
	if err != nil {
		return err
	}
	groundCfg := grounding.Config{
		Enabled:  s.Cfg.WebSearchEnabled && s.Cfg.WebSearchProvider != "off",
		Provider: s.Cfg.WebSearchProvider,
	}
	if key, err := s.secrets.Get(webSearchSecretKey); err == nil {
		groundCfg.APIKey = strings.TrimSpace(key)
	}
	agentSpec := ""
	for _, cand := range []string{
		s.Cfg.AgentSpecPath,
		engine.ResolveAgentSpecPath(s.Cfg.AgentSpecPath),
		filepath.Join("..", engine.DefaultAgentSpecPath),
	} {
		if strings.TrimSpace(cand) == "" {
			continue
		}
		if loaded, loadErr := engine.LoadAgentSpec(cand); loadErr == nil {
			agentSpec = loaded
			s.Cfg.AgentSpecPath = cand
			break
		}
	}
	autoTargets := false
	h, err := engine.NewHarness(engine.Config{
		DBPath:           s.Cfg.DBPath,
		Provider:         prov,
		AgentSpec:        agentSpec,
		NotesDir:         s.Cfg.NotesDir,
		Grounding:        groundCfg,
		AutoBuildTargets: &autoTargets,
	})
	if err != nil {
		return err
	}
	if s.harness != nil {
		_ = s.harness.Close()
	}
	s.harness = h
	s.provider = prov
	return nil
}

func (s *AppState) buildProvider() (llm.Provider, error) {
	if s.customProvider != nil {
		return s.customProvider, nil
	}
	mode := strings.ToLower(strings.TrimSpace(s.Cfg.ProviderMode))
	if mode == "" || mode == "mock" {
		return newV2MockProvider(), nil
	}
	apiKey, _ := s.secrets.Get(apiKeySecretKey)
	var vision *bool
	switch strings.ToLower(strings.TrimSpace(s.Cfg.SupportsVision)) {
	case "yes":
		v := true
		vision = &v
	case "no":
		v := false
		vision = &v
	}
	kind := llm.ProviderOpenAI
	if mode == "ollama" {
		kind = llm.ProviderOllama
	}
	return llm.NewOpenAIClient(llm.Config{
		Provider:       kind,
		BaseURL:        s.Cfg.BaseURL,
		APIKey:         apiKey,
		Model:          s.Cfg.Model,
		SupportsVision: vision,
	})
}

// ensureStudioWebView creates the SINGLE persistent Studio WebView once per window.
// Strictly never created inside chat messages or destroyed between sessions.
func (s *AppState) ensureStudioWebView() *mygo.WebView {
	if !embeddedStudioEnabled() || s.window == nil || s.studioServer == nil {
		return nil
	}
	if s.studioWV != nil && !s.studioWV.IsDestroyed() {
		return s.studioWV
	}
	bg := "#F0F2F6"
	if s.Cfg.DarkMode {
		bg = "#0F1116"
	}
	url := s.studioServer.StudioURLWithChrome(s.Cfg.DarkMode, true)
	wv, err := s.window.NewWebView(mygo.WebViewOptions{
		URL:             url,
		BackgroundColor: bg,
		Page: mygo.PageOptions{
			TrustedOrigins: []string{s.studioServer.Origin()},
		},
	})
	if err != nil {
		s.recordDevTrace("Studio WebView init failed: " + err.Error())
		return nil
	}
	s.studioWV = wv
	s.studioLoadedURL = url
	return wv
}

func (s *AppState) bindStudioBridge() {
	studio.SetBridgeHandlers(studio.Handlers{
		OnPageChanged: func(sessionID string, page, total int) {
			s.postUI(func() {
				if page <= 0 {
					return
				}
				if s.ActiveSession != nil && (sessionID == "" || sessionID == s.ActiveSession.ID) {
					s.CurrentPage = page
					if total > 0 {
						s.TotalPages = total
					}
					s.ActiveSession.LastPage = page
					if s.harness != nil {
						_ = s.harness.UpdateV2SessionPage(s.ActiveSession.ID, page)
					}
				}
			})
		},
		OnTextSelected: func(sessionID string, page int, text, action string) {
			s.postUI(func() {
				text = strings.TrimSpace(text)
				if text == "" {
					return
				}
				if action == "pitfall" {
					s.PendingAttach = append(s.PendingAttach, memory.SessionMessageAttachment{
						Kind:  "quote",
						Page:  page,
						Label: fmt.Sprintf("记入易错点 · 第 %d 页", page),
						Text:  text,
					})
					if strings.TrimSpace(s.DraftInput) == "" {
						s.DraftInput = "帮我把这段容易混淆的点拆开讲清楚，并记进知识库易错点。"
					}
					return
				}
				s.PendingAttach = append(s.PendingAttach, memory.SessionMessageAttachment{
					Kind:  "quote",
					Page:  page,
					Label: fmt.Sprintf("引用第 %d 页", page),
					Text:  text,
				})
			})
		},
		OnRegionCropped: func(sessionID string, page int, pngBase64 string) {
			s.postUI(func() {
				s.CropModeActive = false
				if strings.TrimSpace(pngBase64) == "" {
					return
				}
				s.PendingAttach = append(s.PendingAttach, memory.SessionMessageAttachment{
					Kind:     "image_crop",
					Page:     page,
					Label:    fmt.Sprintf("第 %d 页公式/图表截图", page),
					ImageB64: pngBase64,
					MIME:     "image/png",
				})
			})
		},
		OnSpineJump: func(sessionID string, page int) {
			s.postUI(func() {
				if page > 0 {
					s.CurrentPage = page
					if s.ActiveSession != nil && s.harness != nil {
						s.ActiveSession.LastPage = page
						_ = s.harness.UpdateV2SessionPage(s.ActiveSession.ID, page)
					}
				}
			})
		},
		OnStudioReady: func(_ string) {
			s.postUI(func() {
				s.studioReady = true
				s.syncStudioState()
			})
		},
		OnModeChanged: func(_ string, mode string) {
			s.postUI(func() {
				if mode == "pdf" || mode == "handout" || mode == "text" {
					s.StudioMode = mode
				}
			})
		},
		OnZoomChanged: func(_ string, zoom float64) {
			s.postUI(func() {
				if zoom > 0.2 && zoom <= 4.0 {
					s.StudioZoom = zoom
				}
			})
		},
	})
}

func (s *AppState) SetStudioMode(mode string) {
	if mode != "pdf" && mode != "handout" && mode != "text" {
		return
	}
	s.StudioMode = mode
	s.ShowStudioMenu = false
	if mode != "pdf" {
		s.CropModeActive = false
	}
	_ = studio.EmitSetViewMode(s.studioWV, mode)
}

func (s *AppState) ZoomStudio(action string) {
	switch action {
	case "in":
		z := s.StudioZoom
		if z <= 0 {
			z = 1.0
		}
		if z < 2.2 {
			z = float64(int((z+0.15)*100+0.5)) / 100
			if z > 2.2 {
				z = 2.2
			}
		}
		s.StudioZoom = z
	case "out":
		z := s.StudioZoom
		if z <= 0 {
			z = 1.0
		}
		if z > 0.6 {
			z = float64(int((z-0.15)*100+0.5)) / 100
			if z < 0.6 {
				z = 0.6
			}
		}
		s.StudioZoom = z
	default:
		action = "reset"
		s.StudioZoom = 1.0
	}
	s.ShowStudioMenu = false
	_ = studio.EmitSetZoom(s.studioWV, action)
}

func (s *AppState) ToggleStudioCrop() {
	if s.ActivePrimaryFile() == nil {
		return
	}
	s.RightOpen = true
	s.StudioMode = "pdf"
	s.CropModeActive = !s.CropModeActive
	_ = studio.EmitSetViewMode(s.studioWV, "pdf")
	_ = studio.EmitToggleCropMode(s.studioWV, s.CropModeActive)
}

func (s *AppState) recordDevTrace(line string) {
	ts := time.Now().Format("15:04:05")
	s.DevTraces = append(s.DevTraces, ts+" · "+line)
	if len(s.DevTraces) > 60 {
		s.DevTraces = s.DevTraces[len(s.DevTraces)-60:]
	}
}

// RefreshAll reloads coarse sessions and fine knowledge base cards from SQLite.
func (s *AppState) RefreshAll() {
	if s.harness == nil {
		return
	}
	sessions, err := s.harness.ListV2Sessions(false)
	if err == nil {
		s.Sessions = sessions
	}
	s.RefreshConceptCards()
	if s.ActiveSession != nil {
		s.SelectSession(s.ActiveSession.ID)
	} else if len(s.Sessions) > 0 && !s.ShowEmptyFocus {
		s.SelectSession(s.Sessions[0].ID)
	}
}

// RefreshConceptCards queries filtered atomic concept cards from SQLite + FTS5.
func (s *AppState) RefreshConceptCards() {
	if s.harness == nil {
		return
	}
	filter := memory.ConceptCardFilter{
		Query: strings.TrimSpace(s.ConceptQuery),
		Limit: 200,
	}
	switch s.ConceptFilter {
	case "needs_review":
		filter.OnlyNeedsReview = true
	case "verified":
		filter.OnlyVerified = true
	}
	cards, err := s.harness.ListConceptCards(filter)
	if err != nil {
		return
	}
	s.ConceptCards = cards
	if len(cards) == 0 {
		s.SelectedCardID = ""
		s.SelectedCard = nil
		s.SelectedLinks = nil
		return
	}
	found := false
	for _, c := range cards {
		if c.ID == s.SelectedCardID {
			found = true
			break
		}
	}
	if !found {
		s.SelectedCardID = cards[0].ID
	}
	s.loadSelectedCardDetails()
}

func (s *AppState) loadSelectedCardDetails() {
	if s.harness == nil || s.SelectedCardID == "" {
		s.SelectedCard = nil
		s.SelectedLinks = nil
		return
	}
	card, links, err := s.harness.GetConceptCardWithLinks(s.SelectedCardID)
	if err != nil {
		s.SelectedCard = nil
		s.SelectedLinks = nil
		return
	}
	s.SelectedCard = &card
	s.SelectedLinks = links
}

// SelectSession switches the Desk to a coarse study session without destroying Studio WebView.
func (s *AppState) SelectSession(sessionID string) {
	if s.harness == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sess, files, msgs, err := s.harness.GetV2Session(sessionID)
	if err != nil {
		return
	}
	s.sessionEpoch++
	s.ActiveSpace = SpaceDesk
	s.ShowEmptyFocus = false
	s.ActiveSession = &sess
	s.ActiveFiles = files
	s.Messages = msgs
	s.CurrentPage = sess.LastPage
	if s.CurrentPage <= 0 {
		s.CurrentPage = 1
	}
	s.TotalPages = 0
	s.ActiveFileChunks = nil
	if activeFile := s.ActivePrimaryFile(); activeFile != nil {
		s.TotalPages = activeFile.PageCount
		if activeFile.SourceID != "" {
			if chunks, err := s.harness.Store().ListChunks(activeFile.SourceID); err == nil {
				s.ActiveFileChunks = chunks
			}
		}
		s.StudioMode = "pdf"
	} else {
		s.StudioMode = "handout"
	}
	s.ActiveHandout = parseSessionHandout(sess.HandoutJSON)
	s.ActiveQuiz = nil
	s.QuizCurtainOn = false
	s.PendingAttach = nil
	s.ShowSlashMenu = false
	s.ErrorNotice = ""
	deskJumpChatToBottom()
	s.syncStudioState()
}

func parseSessionHandout(raw string) *memory.DynamicHandout {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return nil
	}
	var h memory.DynamicHandout
	if err := json.Unmarshal([]byte(raw), &h); err != nil {
		return nil
	}
	if h.Title == "" && len(h.Steps) == 0 && len(h.Sections) == 0 && len(h.Widgets) == 0 {
		return nil
	}
	return &h
}

// ActivePrimaryFile returns the active managed file attached to the current session, if any.
func (s *AppState) ActivePrimaryFile() *memory.ManagedFile {
	if s.ActiveSession == nil || len(s.ActiveFiles) == 0 {
		return nil
	}
	for i := range s.ActiveFiles {
		if s.ActiveFiles[i].ID == s.ActiveSession.ActiveFileID {
			return &s.ActiveFiles[i]
		}
	}
	return &s.ActiveFiles[0]
}

// OpenEmptyFocus switches the Desk to the clean "今天从哪里开始" focus card.
func (s *AppState) OpenEmptyFocus() {
	s.ActiveSpace = SpaceDesk
	s.ShowEmptyFocus = true
	s.ActiveQuiz = nil
	s.QuizCurtainOn = false
	s.ShowSlashMenu = false
	s.ErrorNotice = ""
}

// StartBlankTopic creates a zero-material coarse session and immediately kicks off Turn 1.
func (s *AppState) StartBlankTopic(topic string) {
	topic = strings.TrimSpace(topic)
	if topic == "" || s.harness == nil {
		return
	}
	sess, err := s.harness.CreateV2Session(topic, "", "")
	if err != nil {
		s.ErrorNotice = "创建主题失败：" + err.Error()
		return
	}
	s.EmptyTopicInput = ""
	s.RefreshAll()
	s.SelectSession(sess.ID)
	s.RightOpen = true
	s.StudioMode = "handout"
	s.DraftInput = topic
	s.SendChatAsync()
}

// OpenImportFileDialog opens the OS native file picker to import or attach a material.
func (s *AppState) OpenImportFileDialog(attachToCurrent bool) {
	if s.window == nil {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: s.window,
		Title:  "选择学习资料（PDF / Markdown / 代码 / 图片）",
		Filters: []mygo.FileFilter{
			{Name: "学习资料", Extensions: []string{"pdf", "md", "markdown", "txt", "docx", "png", "jpg", "jpeg", "go", "py"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	if attachToCurrent && s.ActiveSession != nil && !s.ShowEmptyFocus {
		s.AttachFileAsync(paths[0])
	} else {
		s.ImportFileAsync(paths[0])
	}
}

// ImportFileAsync imports a file by copying a SHA-256 managed copy to sources/
// and opening its continuous coarse session directly (no mandatory KP tree wall).
func (s *AppState) ImportFileAsync(filePath string) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" || s.harness == nil || s.Busy {
		return
	}
	s.Busy = true
	s.WhisperStatus = "正在托管原件并准备精读工作台…"
	s.ErrorNotice = ""
	sourcesDir := s.SourcesDir()
	h := s.harness
	s.launchOp(func(ctx context.Context) {
		managed, _, _, err := h.ImportManagedFile(ctx, sourcesDir, filePath, "")
		if err != nil {
			s.postUI(func() {
				s.Busy = false
				s.WhisperStatus = ""
				s.ErrorNotice = "导入资料失败：" + err.Error()
			})
			return
		}
		title := managed.OrigName
		if title == "" {
			title = filepath.Base(filePath)
		}
		sess, err := h.CreateV2Session(title, "", managed.ID)
		s.postUI(func() {
			s.Busy = false
			s.WhisperStatus = ""
			if err != nil {
				s.ErrorNotice = "创建学习会话失败：" + err.Error()
				return
			}
			s.RefreshAll()
			s.SelectSession(sess.ID)
			s.RightOpen = true
			s.StudioMode = "pdf"
			s.syncStudioState()
		})
	})
}

// AttachFileAsync attaches a PDF/file mid-session to an existing zero-material session
// without resetting or losing any prior conversation context.
func (s *AppState) AttachFileAsync(filePath string) {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" || s.harness == nil || s.ActiveSession == nil || s.Busy {
		return
	}
	sessionID := s.ActiveSession.ID
	sourcesDir := s.SourcesDir()
	h := s.harness
	s.Busy = true
	s.WhisperStatus = "正在挂接课件并保留当前对话…"
	s.ErrorNotice = ""
	s.launchOp(func(ctx context.Context) {
		_, err := h.AttachFileToV2Session(ctx, sessionID, sourcesDir, filePath)
		s.postUI(func() {
			s.Busy = false
			s.WhisperStatus = ""
			if err != nil {
				s.ErrorNotice = "挂接课件失败：" + err.Error()
				return
			}
			s.RefreshAll()
			s.SelectSession(sessionID)
			s.RightOpen = true
			s.StudioMode = "pdf"
			s.syncStudioState()
		})
	})
}

// DeleteSession removes a coarse session from the left sidebar.
func (s *AppState) DeleteSession(sessionID string) {
	if s.harness == nil || sessionID == "" {
		return
	}
	_ = s.harness.DeleteV2Session(sessionID)
	if s.ActiveSession != nil && s.ActiveSession.ID == sessionID {
		s.ActiveSession = nil
		s.ActiveFiles = nil
		s.Messages = nil
		s.ShowEmptyFocus = true
	}
	s.RefreshAll()
}

// SendChatAsync handles slash commands (/quiz, /analogy, /handout, /attach) or sends a v2 turn.
func (s *AppState) SendChatAsync() {
	if s.harness == nil || s.Busy {
		return
	}
	text := strings.TrimSpace(s.DraftInput)
	if text == "" && len(s.PendingAttach) == 0 {
		return
	}
	// Handle "/" quick commands.
	switch strings.ToLower(text) {
	case "/quiz":
		s.DraftInput = ""
		s.ShowSlashMenu = false
		s.StartQuizAsync("", s.QuizModeInput)
		return
	case "/attach":
		s.DraftInput = ""
		s.ShowSlashMenu = false
		s.OpenImportFileDialog(true)
		return
	case "/analogy":
		text = "请换一个贴近日常生活的直觉比喻，再讲一遍刚才的核心思路。"
	case "/handout":
		text = "请把刚才讨论的核心内容、公式和学习步骤同步更新到右侧动态讲义。"
	}

	if s.ActiveSession == nil {
		title := text
		if r := []rune(title); len(r) > 20 {
			title = string(r[:20])
		}
		sess, err := s.harness.CreateV2Session(title, "", "")
		if err != nil {
			s.ErrorNotice = "创建会话失败：" + err.Error()
			return
		}
		s.RefreshAll()
		s.SelectSession(sess.ID)
	}

	sessionID := s.ActiveSession.ID
	epoch := s.sessionEpoch
	page := s.CurrentPage
	attachments := append([]memory.SessionMessageAttachment(nil), s.PendingAttach...)
	allowWeb := s.Cfg.WebSearchEnabled && s.Cfg.WebSearchProvider != "off"
	activeFile := s.ActivePrimaryFile()
	fileID, fileName := "", ""
	if activeFile != nil {
		fileID = activeFile.ID
		fileName = activeFile.OrigName
	}
	course := s.ActiveSession.Folder
	if course == "" {
		course = s.ActiveSession.Title
	}
	h := s.harness

	s.DraftInput = ""
	s.PendingAttach = nil
	s.ShowSlashMenu = false
	s.ErrorNotice = ""
	s.Busy = true
	s.StreamingText = ""
	if activeFile != nil {
		s.WhisperStatus = fmt.Sprintf("翻阅第 %d 页原文…", page)
	} else {
		s.WhisperStatus = "整理思路与关联旧笔记…"
	}
	deskJumpChatToBottom()

	turnCtx, cancel := context.WithCancel(s.ctx)
	s.chatCancel = cancel

	s.launchOp(func(_ context.Context) {
		defer cancel()
		var streamBuf strings.Builder
		res, err := h.RunV2Turn(turnCtx, pedagogy.V2TurnRequest{
			SessionID:      sessionID,
			UserText:       text,
			CurrentPage:    page,
			Attachments:    attachments,
			AllowWebVerify: allowWeb,
			OnToolStatus: func(whisper string) {
				s.postUI(func() {
					if s.sessionEpoch == epoch {
						s.WhisperStatus = whisper
						s.recordDevTrace("tool: " + whisper)
					}
				})
			},
			OnHandoutUpdated: func(handout memory.DynamicHandout) {
				s.postUI(func() {
					if s.sessionEpoch == epoch {
						cp := handout
						s.ActiveHandout = &cp
						s.emitHandoutToStudio()
					}
				})
			},
			OnChunk: func(chunk llm.StreamChunk) error {
				if chunk.Delta != "" {
					streamBuf.WriteString(chunk.Delta)
					cur := streamBuf.String()
					s.postUI(func() {
						if s.sessionEpoch == epoch {
							s.StreamingText = cur
						}
					})
				}
				return nil
			},
		})
		s.postUI(func() {
			s.Busy = false
			s.StreamingText = ""
			s.WhisperStatus = ""
			s.chatCancel = nil
			if err != nil {
				if turnCtx.Err() == nil {
					s.ErrorNotice = "生成回答失败：" + err.Error()
				}
				return
			}
			if s.sessionEpoch == epoch {
				s.RefreshAll()
				s.SelectSession(sessionID)
				if res.HandoutUpdated != nil {
					s.ActiveHandout = res.HandoutUpdated
					s.emitHandoutToStudio()
				}
				if res.QuizTrigger != nil {
					s.StartQuizAsync(res.QuizTrigger.Scope, res.QuizTrigger.Mode)
				}
			}
			// Silent background atomic concept distillation & zero-friction rolling compaction
			// (zero popups, zero UI blocking, never mutates original session messages).
			s.distillTurnAsync(pedagogy.DistillRequest{
				SessionID: sessionID,
				Course:    course,
				FileID:    fileID,
				FileName:  fileName,
				Page:      page,
				UserText:  text,
				ReplyText: res.Reply,
				Citations: res.Citations,
				NotesDir:  s.Cfg.NotesDir,
			})
			s.compactSessionAsync(sessionID)
		})
	})
}

func (s *AppState) distillTurnAsync(req pedagogy.DistillRequest) {
	if s.harness == nil {
		return
	}
	h := s.harness
	s.launchOp(func(ctx context.Context) {
		res, err := h.DistillV2Turn(ctx, req)
		if err != nil {
			s.postUI(func() {
				s.recordDevTrace("silent distill skipped: " + err.Error())
			})
			return
		}
		if len(res.UpdatedCards) == 0 && !res.ProfileUpdated {
			return
		}
		s.postUI(func() {
			if res.ProfileUpdated {
				s.LearnerProfileDraft = res.UpdatedProfile
				s.LearnerProfileStatus = fmt.Sprintf("已自动记住（%d 字）", utf8.RuneCountInString(res.UpdatedProfile))
				s.recordDevTrace("silent profile updated")
			}
			if len(res.UpdatedCards) > 0 {
				s.LastKBUpdateAt = time.Now()
				s.LastKBMergedName = res.UpdatedCards[0].CanonicalName
				s.recordDevTrace(fmt.Sprintf("silent distill: %d merged, %d created (%s)", res.MergedCount, res.CreatedCount, s.LastKBMergedName))
				s.RefreshConceptCards()
			}
		})
	})
}

// compactSessionAsync silently rolls earlier messages into the session's plain-text
// memory brief between turns so sending the next message has 0ms compaction wait.
func (s *AppState) compactSessionAsync(sessionID string) {
	if s.harness == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	h := s.harness
	s.launchOp(func(ctx context.Context) {
		res, err := h.CompactV2Session(ctx, sessionID)
		if err != nil {
			s.postUI(func() {
				s.recordDevTrace("silent compact skipped: " + err.Error())
			})
			return
		}
		if !res.Compacted {
			return
		}
		s.postUI(func() {
			if s.ActiveSession != nil && s.ActiveSession.ID == sessionID {
				s.ActiveSession.RollingSummary = res.Summary
				s.ActiveSession.SummarizedUntilSeq = res.SummarizedUntil
			}
			s.recordDevTrace(fmt.Sprintf("silent compact: collapsed %d msgs up to seq %d", res.CollapsedCount, res.SummarizedUntil))
		})
	})
}

// CancelChat cancels an in-flight response cleanly.
func (s *AppState) CancelChat() {
	if s.chatCancel != nil {
		s.chatCancel()
	}
}

// ---------- On-Demand Quiz ("考考我") & Frosted Curtain ----------

// StartQuizAsync starts an on-demand quick or comprehensive quiz and lowers the Frosted Glass Curtain.
func (s *AppState) StartQuizAsync(scope, mode string) {
	s.StartQuizForConcept("", scope, mode)
}

// StartQuizForConcept starts an on-demand quiz optionally targeting a specific Knowledge Base concept card.
func (s *AppState) StartQuizForConcept(conceptCardID, scope, mode string) {
	if s.harness == nil || s.Busy {
		return
	}
	if s.ActiveSession == nil {
		title := strings.TrimSpace(scope)
		if title == "" {
			title = "随堂检验"
		}
		sess, err := s.harness.CreateV2Session(title, "", "")
		if err != nil {
			s.ErrorNotice = "准备检验失败：" + err.Error()
			return
		}
		s.RefreshAll()
		s.SelectSession(sess.ID)
	}
	s.ActiveSpace = SpaceDesk
	s.ShowEmptyFocus = false
	if mode == "" {
		mode = s.QuizModeInput
	}
	if mode == "" {
		mode = "quick"
	}
	s.QuizModeInput = mode
	sessionID := s.ActiveSession.ID
	h := s.harness

	s.Busy = true
	s.WhisperStatus = "正在出题并锁定检验视角…"
	s.ErrorNotice = ""
	s.QuizCurtainOn = true
	_ = studio.EmitSetCurtain(s.studioWV, studio.SetCurtainPayload{
		Active:  true,
		Message: "检验中 · 交卷后自动揭幕并定位出处",
	})

	s.launchOp(func(ctx context.Context) {
		quiz, err := h.StartV2Quiz(ctx, pedagogy.V2QuizStartRequest{
			SessionID:     sessionID,
			ConceptCardID: conceptCardID,
			Scope:         scope,
			Mode:          mode,
		})
		s.postUI(func() {
			s.Busy = false
			s.WhisperStatus = ""
			if err != nil {
				s.QuizCurtainOn = false
				_ = studio.EmitSetCurtain(s.studioWV, studio.SetCurtainPayload{Active: false})
				s.ErrorNotice = "出题失败：" + err.Error()
				return
			}
			s.ActiveQuiz = quiz
			s.QuizAnswers = make([]string, len(quiz.Items))
			deskJumpChatToBottom()
		})
	})
}

// RequestQuizHintAsync fetches a natural progressive hint (no L1/L2/L3 labels) guarded against leaking answers.
func (s *AppState) RequestQuizHintAsync(itemIdx int) {
	if s.harness == nil || s.ActiveQuiz == nil || s.Busy {
		return
	}
	quiz := s.ActiveQuiz
	h := s.harness
	s.Busy = true
	s.WhisperStatus = "整理一条思路提示…"
	s.launchOp(func(ctx context.Context) {
		_, err := h.RequestV2QuizHint(ctx, quiz, itemIdx)
		s.postUI(func() {
			s.Busy = false
			s.WhisperStatus = ""
			if err != nil {
				s.ErrorNotice = "获取提示失败：" + err.Error()
			}
		})
	})
}

// SubmitQuizAsync grades the quiz, lifts the Frosted Glass Curtain in 240ms with source highlight,
// and silently writes evidence back to the Knowledge Base concept cards.
func (s *AppState) SubmitQuizAsync() {
	if s.harness == nil || s.ActiveQuiz == nil || s.Busy {
		return
	}
	quiz := s.ActiveQuiz
	answers := append([]string(nil), s.QuizAnswers...)
	notesDir := s.Cfg.NotesDir
	h := s.harness
	s.Busy = true
	s.WhisperStatus = "批改作答并同步知识库证据…"
	s.launchOp(func(ctx context.Context) {
		graded, err := h.SubmitV2Quiz(ctx, quiz, answers, notesDir)
		s.postUI(func() {
			s.Busy = false
			s.WhisperStatus = ""
			if err != nil {
				s.ErrorNotice = "交卷批改失败：" + err.Error()
				return
			}
			s.ActiveQuiz = graded
			s.QuizCurtainOn = false
			_ = studio.EmitSetCurtain(s.studioWV, studio.SetCurtainPayload{
				Active:        false,
				RevealPage:    graded.RevealPage,
				RevealSnippet: graded.RevealQuote,
			})
			if graded.RevealPage > 0 {
				s.CurrentPage = graded.RevealPage
			}
			s.LastKBUpdateAt = time.Now()
			s.RefreshConceptCards()
		})
	})
}

// ExitQuiz exits quiz mode and clears the Frosted Glass Curtain.
func (s *AppState) ExitQuiz() {
	s.ActiveQuiz = nil
	s.QuizAnswers = nil
	s.QuizCurtainOn = false
	_ = studio.EmitSetCurtain(s.studioWV, studio.SetCurtainPayload{Active: false})
}

// ---------- Studio Synchronization & Citation Bridges ----------

func (s *AppState) syncStudioState() {
	_ = studio.EmitSyncTheme(s.studioWV, s.Cfg.DarkMode)
	if s.ActiveSession == nil {
		return
	}
	file := s.ActivePrimaryFile()
	if file != nil && s.studioServer != nil {
		pdfURL := s.studioServer.RegisterPDF(file.ID, file.StoredPath)
		_ = studio.EmitLoadPDF(s.studioWV, studio.LoadPDFPayload{
			SessionID:     s.ActiveSession.ID,
			FileID:        file.ID,
			URL:           pdfURL,
			Title:         file.OrigName,
			Page:          s.CurrentPage,
			TotalPages:    file.PageCount,
			ExtractedText: s.extractedTextPreview(),
			SpineTicks:    s.buildSpineTicks(),
		})
	} else {
		_ = studio.EmitLoadPDF(s.studioWV, studio.LoadPDFPayload{
			SessionID: s.ActiveSession.ID,
		})
	}
	s.emitHandoutToStudio()
	_ = studio.EmitSetViewMode(s.studioWV, s.StudioMode)
	if s.QuizCurtainOn {
		_ = studio.EmitSetCurtain(s.studioWV, studio.SetCurtainPayload{
			Active:  true,
			Message: "检验中 · 交卷后自动揭幕并定位出处",
		})
	}
}

func (s *AppState) emitHandoutToStudio() {
	if s.ActiveSession == nil {
		return
	}
	payload := studio.RenderHandoutPayload{
		SessionID: s.ActiveSession.ID,
		Title:     s.ActiveSession.Title,
		HasPDF:    s.ActivePrimaryFile() != nil,
	}
	if s.ActiveHandout != nil {
		if s.ActiveHandout.Title != "" {
			payload.Title = s.ActiveHandout.Title
		}
		for _, st := range s.ActiveHandout.Steps {
			payload.Steps = append(payload.Steps, studio.HandoutStep{
				Title: st.Title, Status: st.Status, Summary: st.Summary,
			})
		}
		for _, sec := range s.ActiveHandout.Sections {
			payload.Sections = append(payload.Sections, studio.HandoutSection{
				Heading: sec.Heading, Body: sec.Body, Formula: sec.Formula, SourceNote: sec.SourceNote,
			})
		}
		for _, w := range s.ActiveHandout.Widgets {
			payload.Widgets = append(payload.Widgets, studio.HandoutWidget{
				Kind: w.Kind, Title: w.Title, Data: w.Data,
			})
		}
		for _, cit := range s.ActiveHandout.Citations {
			payload.Citations = append(payload.Citations, studio.HandoutCitation{
				Label: cit.Label, URL: cit.URL, Verified: cit.Verified,
			})
		}
	}
	_ = studio.EmitRenderHandout(s.studioWV, payload)
}

func (s *AppState) buildSpineTicks() []studio.SpineTick {
	ticks := []studio.SpineTick{}
	seen := map[int]bool{}
	for _, m := range s.Messages {
		for _, c := range m.Citations {
			if c.Page > 0 && !seen[c.Page] {
				seen[c.Page] = true
				ticks = append(ticks, studio.SpineTick{Page: c.Page, Kind: "asked", Label: fmt.Sprintf("P%d · 曾讨论", c.Page)})
			}
		}
		for _, a := range m.Attachments {
			if a.Page > 0 && !seen[a.Page] {
				seen[a.Page] = true
				ticks = append(ticks, studio.SpineTick{Page: a.Page, Kind: "asked", Label: fmt.Sprintf("P%d · 曾提问", a.Page)})
			}
		}
	}
	return ticks
}

func (s *AppState) extractedTextPreview() string {
	if len(s.ActiveFileChunks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, ch := range s.ActiveFileChunks {
		if ch.PageNo > 0 {
			fmt.Fprintf(&b, "--- 第 %d 页 ---\n", ch.PageNo)
		}
		b.WriteString(strings.TrimSpace(ch.Content))
		b.WriteString("\n\n")
		if b.Len() > 60000 {
			break
		}
	}
	return b.String()
}

// JumpToCitationPage smoothly scrolls the single Studio WebView to the cited page and flashes it.
func (s *AppState) JumpToCitationPage(page int, snippet string) {
	if page <= 0 {
		return
	}
	s.RightOpen = true
	s.CurrentPage = page
	if s.ActivePrimaryFile() != nil {
		s.StudioMode = "pdf"
	}
	if s.ActiveSession != nil && s.harness != nil {
		s.ActiveSession.LastPage = page
		_ = s.harness.UpdateV2SessionPage(s.ActiveSession.ID, page)
	}
	_ = studio.EmitHighlightCitation(s.studioWV, studio.HighlightCitationPayload{
		SessionID: s.activeSessionID(),
		Page:      page,
		Snippet:   snippet,
		Flash:     true,
	})
}

// HoverCitation illuminates the 2px cobalt sightline in the right Studio WebView.
func (s *AppState) HoverCitation(page int, active bool) {
	_ = studio.EmitHoverSightline(s.studioWV, studio.HoverSightlinePayload{
		SessionID: s.activeSessionID(),
		Page:      page,
		Active:    active,
	})
}

// PageExcerpt returns a concise preview snippet for [P14] link hover tooltips.
func (s *AppState) PageExcerpt(page int) (title, body string, ok bool) {
	if page <= 0 {
		return "", "", false
	}
	title = fmt.Sprintf("第 %d 页原文预览", page)
	for _, ch := range s.ActiveFileChunks {
		if ch.PageNo == page && strings.TrimSpace(ch.Content) != "" {
			r := []rune(strings.TrimSpace(ch.Content))
			if len(r) > 160 {
				body = string(r[:160]) + "…"
			} else {
				body = string(r)
			}
			return title, body, true
		}
	}
	return title, "点击平滑跳转至右侧原课件对应页", true
}

func (s *AppState) activeSessionID() string {
	if s.ActiveSession == nil {
		return ""
	}
	return s.ActiveSession.ID
}

// ---------- Knowledge Base Editing (Never Mutates Session Messages!) ----------

func (s *AppState) SelectConceptCard(cardID string) {
	s.SelectedCardID = cardID
	s.CardEditing = false
	s.loadSelectedCardDetails()
}

func (s *AppState) BeginEditSelectedCard() {
	if s.SelectedCard == nil {
		return
	}
	c := s.SelectedCard
	s.EditCourse = c.Course
	s.EditCore = c.CoreSummary
	s.EditBoundaries = strings.Join(c.Boundaries, "\n")
	var ins []string
	for _, x := range c.UserInsights {
		ins = append(ins, x.Text)
	}
	s.EditInsights = strings.Join(ins, "\n")
	var pits []string
	for _, p := range c.Pitfalls {
		pits = append(pits, p.Description)
	}
	s.EditPitfalls = strings.Join(pits, "\n")
	s.CardEditing = true
}

func (s *AppState) SaveEditedCard() {
	if s.harness == nil || s.SelectedCard == nil {
		return
	}
	c := *s.SelectedCard
	c.Course = strings.TrimSpace(s.EditCourse)
	c.CoreSummary = strings.TrimSpace(s.EditCore)
	c.Boundaries = splitNonEmptyLines(s.EditBoundaries)
	now := time.Now().UTC().Format("2006-01-02")
	var insights []memory.ConceptInsight
	for _, line := range splitNonEmptyLines(s.EditInsights) {
		insights = append(insights, memory.ConceptInsight{Text: line, RecordedAt: now})
	}
	c.UserInsights = insights
	var pitfalls []memory.ConceptPitfall
	for i, line := range splitNonEmptyLines(s.EditPitfalls) {
		resolved := false
		if i < len(s.SelectedCard.Pitfalls) && s.SelectedCard.Pitfalls[i].Description == line {
			resolved = s.SelectedCard.Pitfalls[i].Resolved
		}
		pitfalls = append(pitfalls, memory.ConceptPitfall{Description: line, Resolved: resolved, CreatedAt: now})
	}
	c.Pitfalls = pitfalls
	// Pass nil for links so existing outbound AND inbound wikilinks stay untouched.
	saved, err := s.harness.SaveConceptCardAndSync(c, nil)
	if err != nil {
		s.ErrorNotice = "保存卡片失败：" + err.Error()
		return
	}
	s.SelectedCard = &saved
	s.CardEditing = false
	s.ToastNotice = "已保存并同步到本地 Markdown"
	s.RefreshConceptCards()
}

func (s *AppState) DeleteSelectedCard() {
	if s.harness == nil || s.SelectedCard == nil {
		return
	}
	if err := s.harness.DeleteConceptCardAndSync(s.SelectedCard.ID); err != nil {
		s.ErrorNotice = "移出卡片失败：" + err.Error()
		return
	}
	s.CardEditing = false
	s.SelectedCard = nil
	s.SelectedCardID = ""
	s.RefreshConceptCards()
}

func (s *AppState) OpenSelectedCardMarkdown() {
	if s.SelectedCard == nil || strings.TrimSpace(s.SelectedCard.MarkdownPath) == "" {
		return
	}
	p := s.SelectedCard.MarkdownPath
	if _, err := os.Stat(p); err != nil {
		s.ToastNotice = "本地 Markdown 路径：" + p
		return
	}
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("explorer", "/select,", p).Start()
	case "darwin":
		_ = exec.Command("open", "-R", p).Start()
	}
}

func splitNonEmptyLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ---------- Appearance, Zen Focus & Settings ----------

// syncWindowAppearance keeps the native Windows 11 caption buttons (— □ ×),
// DWM window border/background, and embedded WebView theme seamlessly aligned
// with Silver Frost (light) or Space Black (dark).
func (s *AppState) syncWindowAppearance() {
	if s.window == nil {
		return
	}
	if s.Cfg.DarkMode {
		mygo.Theme.SetSource(mygo.ThemeDark)
		s.window.SetWindowButtonsTheme(mygo.ThemeDark)
		_ = s.window.SetBackgroundColor("#0B0C0F")
	} else {
		mygo.Theme.SetSource(mygo.ThemeLight)
		s.window.SetWindowButtonsTheme(mygo.ThemeLight)
		_ = s.window.SetBackgroundColor("#F7F8FA")
	}
}

func (s *AppState) ToggleDarkMode() {
	s.Cfg.DarkMode = !s.Cfg.DarkMode
	_ = SaveAppConfig(s.configDir, s.Cfg)
	s.syncWindowAppearance()
	_ = studio.EmitSyncTheme(s.studioWV, s.Cfg.DarkMode)
	if s.studioWV != nil && !s.studioWV.IsDestroyed() {
		bg := "#F0F2F6"
		if s.Cfg.DarkMode {
			bg = "#0F1116"
		}
		_ = s.studioWV.SetBackgroundColor(bg)
	}
}

func (s *AppState) ToggleZenFocus() {
	s.ZenFocus = !s.ZenFocus
}

func (s *AppState) SaveSettings() {
	if strings.TrimSpace(s.APIKeyInput) != "" {
		if err := s.secrets.Set(apiKeySecretKey, strings.TrimSpace(s.APIKeyInput)); err == nil {
			s.APIKeySaved = true
			s.APIKeyInput = ""
		}
	}
	if strings.TrimSpace(s.WebSearchKeyInput) != "" {
		if err := s.secrets.Set(webSearchSecretKey, strings.TrimSpace(s.WebSearchKeyInput)); err == nil {
			s.WebSearchKeySaved = true
			s.WebSearchKeyInput = ""
		}
	}
	s.Cfg = normalizeAppConfig(s.Cfg, s.configDir)
	if err := SaveAppConfig(s.configDir, s.Cfg); err != nil {
		s.ErrorNotice = "保存设置失败：" + err.Error()
		return
	}
	if err := s.ReloadHarness(); err != nil {
		s.ErrorNotice = "重建引擎失败：" + err.Error()
		return
	}
	if s.harness != nil {
		if saved, err := s.harness.SaveLearnerProfile(s.LearnerProfileDraft); err == nil {
			s.LearnerProfileDraft = saved.Content
			if saved.Content == "" {
				s.LearnerProfileStatus = "尚未填写"
			} else {
				s.LearnerProfileStatus = fmt.Sprintf("已保存（%d 字）", utf8.RuneCountInString(saved.Content))
			}
		}
	}
	s.syncWindowAppearance()
	_ = studio.EmitSyncTheme(s.studioWV, s.Cfg.DarkMode)
	s.ErrorNotice = ""
	s.ToastNotice = "设置已保存并生效"
	s.RefreshAll()
}

func (s *AppState) ClearAPIKey() {
	_ = s.secrets.Delete(apiKeySecretKey)
	s.APIKeySaved = false
	s.APIKeyInput = ""
}

func (s *AppState) ClearWebSearchKey() {
	_ = s.secrets.Delete(webSearchSecretKey)
	s.WebSearchKeySaved = false
	s.WebSearchKeyInput = ""
}

func (s *AppState) FetchModelsAsync() {
	mode := strings.ToLower(strings.TrimSpace(s.Cfg.ProviderMode))
	if mode == "mock" {
		s.ModelsStatus = "当前为离线演示模式"
		return
	}
	s.ModelsLoading = true
	s.ModelsStatus = "正在读取模型列表…"
	cfg := llm.Config{
		Provider: llm.ProviderOpenAI,
		BaseURL:  s.Cfg.BaseURL,
		Model:    s.Cfg.Model,
	}
	if mode == "ollama" {
		cfg.Provider = llm.ProviderOllama
	}
	if key, err := s.secrets.Get(apiKeySecretKey); err == nil {
		cfg.APIKey = strings.TrimSpace(key)
	}
	s.launchOp(func(ctx context.Context) {
		models, err := llm.FetchModels(ctx, cfg)
		s.postUI(func() {
			s.ModelsLoading = false
			if err != nil {
				s.ModelsStatus = "读取失败：" + err.Error()
				return
			}
			s.AvailableModels = models
			s.ModelsStatus = fmt.Sprintf("已自动读取 %d 个可用模型", len(models))
		})
	})
}

func (s *AppState) ReloadAgentSpecDraft() {
	if spec, err := engine.LoadAgentSpec(s.Cfg.AgentSpecPath); err == nil {
		s.AgentSpecDraft = spec
		s.AgentSpecStatus = fmt.Sprintf("已重新加载（%d 字）", utf8.RuneCountInString(spec))
	}
}

func (s *AppState) SaveAgentSpecDraft() {
	if err := engine.SaveAgentSpec(s.Cfg.AgentSpecPath, s.AgentSpecDraft); err != nil {
		s.ErrorNotice = "保存规范失败：" + err.Error()
		return
	}
	s.AgentSpecStatus = fmt.Sprintf("已保存（%d 字）", utf8.RuneCountInString(s.AgentSpecDraft))
	_ = s.ReloadHarness()
	s.ToastNotice = "教学规范已保存"
}

func (s *AppState) loadLearnerProfileDraft() {
	if s.harness == nil {
		s.LearnerProfileStatus = "尚未填写"
		return
	}
	prof, err := s.harness.GetLearnerProfile()
	if err != nil || strings.TrimSpace(prof.Content) == "" {
		s.LearnerProfileDraft = ""
		s.LearnerProfileStatus = "尚未填写"
		return
	}
	s.LearnerProfileDraft = prof.Content
	s.LearnerProfileStatus = fmt.Sprintf("已记住（%d 字）", utf8.RuneCountInString(prof.Content))
}

func (s *AppState) SaveLearnerProfileDraft() {
	if s.harness == nil {
		return
	}
	saved, err := s.harness.SaveLearnerProfile(s.LearnerProfileDraft)
	if err != nil {
		s.ErrorNotice = "保存小档案失败：" + err.Error()
		return
	}
	s.LearnerProfileDraft = saved.Content
	if saved.Content == "" {
		s.LearnerProfileStatus = "已清空"
		s.ToastNotice = "学习小档案已清空"
	} else {
		s.LearnerProfileStatus = fmt.Sprintf("已保存（%d 字）", utf8.RuneCountInString(saved.Content))
		s.ToastNotice = "学习小档案已保存"
	}
	s.ErrorNotice = ""
}

func (s *AppState) ClearLearnerProfile() {
	s.LearnerProfileDraft = ""
	s.SaveLearnerProfileDraft()
}

func (s *AppState) PickNotesDirDialog() {
	if s.window == nil {
		return
	}
	dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:    s.window,
		Title:     "选择本地知识库 Markdown / Obsidian 目录",
		Directory: true,
	})
	if err == nil && len(dirs) > 0 && strings.TrimSpace(dirs[0]) != "" {
		s.Cfg.NotesDir = dirs[0]
	}
}

// ResetForTests resets package-level UI scroll state for deterministic headless tests.
func (s *AppState) ResetForTests() {
	deskResetChatScrollState()
}

// Ensure unused import guard
var _ = uisystem.Theme
var _ = ui.LightTheme
