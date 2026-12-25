package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
	"github.com/xiaomai1011/Aporis/core/plugin"
)

// 五大板块导航常量。
const (
	TabWorkbench = "workbench"
	TabWeakness  = "weakness"
	TabQuickRef  = "quickref"
	TabPlugins   = "plugins"
	TabSettings  = "settings"
)

const sampleMaterialMarkdown = `# 计算机网络基础

本资料梳理计算机网络中连接建立、安全传输与域名解析三个核心主题，帮助理解协议之间的协作关系。

## TCP 三次握手

TCP 建立连接需要三次握手：客户端先发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文。三次握手用于确认双方收发能力正常，并同步初始序列号，避免历史连接请求造成混乱。

## HTTP 与 HTTPS

HTTP 以明文传输数据，默认使用 80 端口；HTTPS 在 HTTP 与 TCP 之间加入 TLS 加密层，通过数字证书校验服务端身份并保护传输内容，默认使用 443 端口。

## DNS 解析过程

DNS 将域名解析为 IP 地址：浏览器先检查本地缓存，再向递归解析器发起查询，解析器依次询问根域名服务器、顶级域名服务器与权威域名服务器，最后返回解析结果并缓存。
`

// ChatMessage 是工作台对话区的一条消息。
type ChatMessage struct {
	experimentOpen bool
	Role           string
	Title          string
	Body           string
	Badge          string
	Timestamp      string
	MD             markdown.Options
	SkipHistory    bool
	Study          *memory.StudyTurn
	StudyID        string
	guideStart     string
}

// StateOptions 允许单测注入配置目录、凭据存储与窗口。
type StateOptions struct {
	ConfigDir string
	Secrets   SecretStore
	Window    *mygo.Window
}

// AppState 是桌面端单线程 UI 状态与控制器。
// 所有导出字段仅允许在主线程读写；后台 goroutine 通过 postUI 入队更新。
type AppState struct {
	digest          *memory.CourseDigest
	digestEpoch     uint64
	courseBack      courseLocation
	archive         studyArchive
	desk            learningDesk
	showPageTargets bool
	showPointTools  bool
	studyResolved   map[string]bool
	// 导航与状态
	ActiveTab    string
	Busy         bool
	BusyLabel    string
	StatusBanner string
	ErrorBanner  string
	ShowTrace    bool

	// 设置表单
	Cfg             AppConfig
	APIKeyInput     string
	APIKeySaved     bool
	AgentSpecDraft  string
	AgentSpecStatus string
	AvailableModels []string
	ModelsLoading   bool
	ModelsStatus    string

	// 联网查证配置
	EnableWebSearch   bool
	WebSearchKeyInput string
	WebSearchKeySaved bool

	// 自定义规则包表单
	CustomPackName             string
	CustomPackDesc             string
	CustomPackPreset           string
	CustomPackDirectives       string
	CustomPackWeaknessTemplate string

	// 工作台状态
	Sources          []memory.Source
	SelectedSourceID string
	Chunks           []memory.Chunk
	SourceEditor     *editor.State
	SourceImage      ui.ImageSource
	SourceImageInfo  string
	KnowledgePoints  []memory.KnowledgePoint
	SelectedKPID     string
	ActiveSession    *memory.Session
	SourceSessions   []memory.Session
	CurrentHintLevel int
	Messages         []ChatMessage
	StreamingText    string
	StreamingMD      markdown.Options
	AnswerInput      string
	ActiveCheckItems []pedagogy.QuestionCheckItem
	ActiveLegacyKPID string
	practiceOpen     bool
	practiceReturn   practicePosition
	PendingRetry     bool
	RetryPassedSeqs  []int
	FreeAskExcerpt   string
	FreeAskQuestion  string
	focusChatDraft   bool
	ShowAddKP        bool
	NewKPTitle       string
	NewKPSummary     string
	NewKPLocator     string
	ShowManualModal  bool
	ManualReason     string
	Traces           []engine.Trace

	// 私人老师学习目标与模式（M1/M3）
	Targets              []memory.LearningTarget
	SelectedTargetID     string
	TeachingMode         memory.TeachingMode
	ActiveActivity       *memory.Activity
	ActiveItems          []memory.ActivityItem
	CurrentItemIndex     int
	ActiveSnapshot       *pedagogy.FrozenItemSnapshot
	ActiveIntent         *pedagogy.DiscriminativeIntent
	ActiveEvidence       []memory.TargetEvidence
	ActiveHypotheses     []memory.ErrorHypothesis
	ActiveAppeals        []memory.GradeAppeal
	ActiveGroundingRecs  []memory.GroundingRecord
	LatestRecommendation *pedagogy.Recommendation
	TutorResumeAvailable bool
	TutorResumeSummary   string

	// 求助边界确认与错因纠正（B5/B6）
	PendingHelpConfirm         bool
	PendingHelpPrompt          string
	PendingHelpQuestion        string
	PendingHelpKind            string
	PendingHelpLevel           int
	SourceShieldUnlockedItemID string
	PendingClarification       string
	DraftDirty                 bool
	ShowHypothesisBar          bool
	HypothesisCorrection       string

	// M2 知识点库组卷与交卷讲评
	ExamSelectedTargetIDs map[string]bool
	ExamNaturalInput      string
	ExamKindInput         memory.ActivityKind
	ExamTimeMinutes       int
	ExamHelpPolicyInput   memory.HelpPolicy
	PendingExamPlan       *pedagogy.ExamPlan
	PendingExamActivityID string
	LatestExamDebrief     *pedagogy.ExamDebrief
	ExamExportPreview     string

	// M3 申诉弹窗/抽屉状态
	AppealItemID      string
	AppealAttemptID   string
	AppealReasonInput string
	AppealStatusNote  string

	// 原课件 PDF 预览
	PDFViewMode      string // "pdf" 原课件预览 | "text" 提取文本预览
	PDFWebView       *mygo.WebView
	PDFPage          int
	PDFFileAvailable bool

	// 盲区中心状态
	WeaknessSubjects       []string
	SelectedWeakSubject    string
	ShowResolvedWeaknesses bool
	Weaknesses             []memory.Weakness

	// 速查中心状态
	QuickRefQuery   string
	QuickRefSubject string
	QuickRefCards   []memory.QuickRefCard
	SelectedCardID  string

	// 插件状态
	AllPacks          []plugin.RulePack
	CapabilityPlugins []plugin.InstalledPlugin
	PluginCatalog     []plugin.CatalogEntry
	PluginStatuses    map[string]string

	// 内部字段
	configDir        string
	secrets          SecretStore
	window           *mygo.Window
	invalidateMu     sync.RWMutex
	invalidate       func()
	pendingMu        sync.Mutex
	pending          []func()
	wg               sync.WaitGroup
	harness          *engine.Harness
	provider         llm.Provider
	ctx              context.Context
	cancel           context.CancelFunc
	activeOps        int
	chunkLines       map[string]int
	sourceImages     map[string][]byte
	sourceImageInfos map[string]string
	sessionMessages  map[string][]ChatMessage
	pdfServer        *pdfPreviewServer
	tutorEpoch       uint64
	activeChat       *chatRequest
}

// NewAppState 加载配置、凭据与 Harness，并初始化 UI 状态。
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
		ActiveTab:             TabWorkbench,
		Cfg:                   cfg,
		configDir:             configDir,
		secrets:               secrets,
		window:                opts.Window,
		ctx:                   ctx,
		cancel:                cancel,
		SourceEditor:          &editor.State{Buffer: editor.NewBuffer(""), ReadOnly: true, SoftWrap: true},
		chunkLines:            map[string]int{},
		sourceImages:          map[string][]byte{},
		sourceImageInfos:      map[string]string{},
		sessionMessages:       map[string][]ChatMessage{},
		PluginStatuses:        map[string]string{},
		PDFViewMode:           "pdf",
		PDFPage:               1,
		TeachingMode:          memory.ModeExplain,
		ExamSelectedTargetIDs: map[string]bool{},
		ExamKindInput:         memory.ActivityComprehensiveExam,
		ExamTimeMinutes:       20,
		ExamHelpPolicyInput:   memory.HelpWarnBefore,
	}
	if srv, err := newPDFPreviewServer(); err == nil {
		st.pdfServer = srv
	}
	if key, err := secrets.Get(apiKeySecretKey); err != nil {
		st.ErrorBanner = "读取系统凭据失败：" + err.Error()
	} else if strings.TrimSpace(key) != "" {
		st.APIKeySaved = true
	}
	if key, err := secrets.Get(webSearchSecretKey); err != nil {
		if st.ErrorBanner == "" {
			st.ErrorBanner = "读取联网搜索凭据失败：" + err.Error()
		}
	} else if strings.TrimSpace(key) != "" {
		st.WebSearchKeySaved = true
	}
	st.EnableWebSearch = st.Cfg.WebSearchEnabled
	if spec, err := engine.LoadAgentSpec(cfg.AgentSpecPath); err == nil {
		st.AgentSpecDraft = spec
		st.AgentSpecStatus = fmt.Sprintf("已加载（%d 字）", utf8.RuneCountInString(spec))
	} else {
		st.AgentSpecStatus = "未加载：" + err.Error()
	}
	st.reloadAllPacks()
	st.RefreshCapabilityPlugins()
	if err := st.ReloadHarness(); err != nil {
		cancel()
		return nil, err
	}
	st.RefreshAll()
	if st.Cfg.ProviderMode == "openai" || st.Cfg.ProviderMode == "ollama" {
		st.FetchModelsAsync()
	}
	return st, nil
}

// Close 取消后台任务并关闭 Harness 持有的数据库连接、PDF 预览视图与服务。
func (s *AppState) Close() error {
	if s == nil {
		return nil
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	// A completed lesson may still be waiting for the next paint. Commit
	// only the current lesson through its normal context checks. Never
	// run arbitrary pending UI actions or mark unseen exam help displayed.
	if req := s.activeChat; req != nil && req.finishStudy != nil {
		req.finishStudy()
	}
	var firstErr error
	if s.PDFWebView != nil {
		wv := s.PDFWebView
		s.PDFWebView = nil
		func() {
			defer func() { _ = recover() }()
			if !wv.IsDestroyed() {
				wv.Destroy()
			}
		}()
	}
	if s.pdfServer != nil {
		if err := s.pdfServer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.pdfServer = nil
	}
	if s.harness != nil {
		if err := s.harness.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.harness = nil
	}
	return firstErr
}

// SetInvalidate 注册界面重绘回调（如 ui.Context.Invalidate）。
func (s *AppState) SetInvalidate(fn func()) {
	s.invalidateMu.Lock()
	s.invalidate = fn
	s.invalidateMu.Unlock()
}

func (s *AppState) notifyUI() {
	s.invalidateMu.RLock()
	fn := s.invalidate
	s.invalidateMu.RUnlock()
	if fn != nil {
		fn()
		return
	}
	if s.window != nil {
		s.window.Invalidate()
	}
}

func (s *AppState) postUI(fn func()) {
	if fn == nil {
		return
	}
	s.pendingMu.Lock()
	s.pending = append(s.pending, fn)
	s.pendingMu.Unlock()
	s.notifyUI()
}

// DrainPending 在主线程消费全部排队中的 UI 更新。
func (s *AppState) DrainPending() {
	for {
		s.pendingMu.Lock()
		if len(s.pending) == 0 {
			s.pendingMu.Unlock()
			return
		}
		queue := s.pending
		s.pending = nil
		s.pendingMu.Unlock()
		for _, fn := range queue {
			fn()
		}
	}
}

// WaitIdle 等待所有后台任务结束，并在调用线程消费排队中的 UI 更新（供单测确定性等待）。
func (s *AppState) WaitIdle() {
	s.wg.Wait()
	s.DrainPending()
}

func (s *AppState) beginOp(label string) {
	s.ErrorBanner = ""
	s.activeOps++
	s.Busy = true
	s.BusyLabel = label
}

func (s *AppState) endOp() {
	if s.activeOps > 0 {
		s.activeOps--
	}
	if s.activeOps == 0 {
		s.Busy = false
		s.BusyLabel = ""
	}
}

func (s *AppState) launchOp(label string, worker func(h *engine.Harness, ctx context.Context)) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.beginOp(label)
	h := s.harness
	ctx := s.ctx
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		worker(h, ctx)
	}()
}

func (s *AppState) postFinish(fn func()) {
	s.postUI(func() {
		s.endOp()
		if fn != nil {
			fn()
		}
	})
}

func (s *AppState) postFail(prefix string, err error) {
	msg := prefix
	if err != nil {
		if msg != "" {
			msg += "："
		}
		msg += err.Error()
	}
	s.postFinish(func() {
		s.ErrorBanner = msg
		s.Messages = append(s.Messages, s.newMessage("error", "操作失败", msg, "错误"))
	})
}

func (s *AppState) postLegacyFail(opCtx legacyOpContext, resolvedSessionID, prefix string, err error) {
	msg := prefix
	if err != nil {
		if msg != "" {
			msg += "："
		}
		msg += err.Error()
	}
	s.postFinish(func() {
		if !s.matchesLegacyOpContext(opCtx, resolvedSessionID) {
			return
		}
		s.ErrorBanner = msg
		s.Messages = append(s.Messages, s.newMessage("error", "操作失败", msg, "错误"))
		s.StreamingText = ""
	})
}

func (s *AppState) newMessage(role, title, body, badge string) ChatMessage {
	return ChatMessage{
		Role:      role,
		Title:     title,
		Body:      body,
		Badge:     badge,
		Timestamp: time.Now().Format("2006-01-02 15:04:05"),
	}
}

// ---------- 配置、供应商与 Harness ----------

func (s *AppState) buildProvider() (llm.Provider, error) {
	mode := strings.TrimSpace(s.Cfg.ProviderMode)
	switch mode {
	case "", "mock":
		return newInteractiveMockProvider(), nil
	case "openai", "ollama":
		key, err := s.secrets.Get(apiKeySecretKey)
		if err != nil {
			return nil, err
		}
		kind := llm.ProviderOpenAI
		if mode == "ollama" {
			kind = llm.ProviderOllama
		}
		var vision *bool
		switch strings.TrimSpace(s.Cfg.SupportsVision) {
		case "yes":
			v := true
			vision = &v
		case "no":
			v := false
			vision = &v
		}
		return llm.NewOpenAIClient(llm.Config{
			Provider:       kind,
			BaseURL:        s.Cfg.BaseURL,
			APIKey:         key,
			Model:          s.Cfg.Model,
			SupportsVision: vision,
		})
	default:
		return nil, fmt.Errorf("不支持的模型供应商模式: %q", mode)
	}
}

func (s *AppState) buildHarnessConfig(provider llm.Provider) engine.Config {
	pack := s.ActiveRulePack()
	if validPresetOverride(s.Cfg.GuardPresetOverride) && s.Cfg.GuardPresetOverride != "" {
		pack.GuardPreset = plugin.GuardPreset(s.Cfg.GuardPresetOverride)
		pack.PassThreshold = 0
	}
	enableSemantic := s.Cfg.EnableSemanticCheck
	guardCfg := pack.ToGuardConfig(&enableSemantic)
	spec, _ := engine.LoadAgentSpec(s.Cfg.AgentSpecPath)
	searchKey := ""
	if s.secrets != nil {
		if key, err := s.secrets.Get(webSearchSecretKey); err == nil {
			searchKey = strings.TrimSpace(key)
		}
	}
	demoMock := isDemoMockProvider(provider)
	groundingCfg := grounding.Config{
		Enabled:  !demoMock && s.Cfg.WebSearchEnabled && strings.TrimSpace(s.Cfg.WebSearchProvider) != "off",
		Provider: s.Cfg.WebSearchProvider,
		APIKey:   searchKey,
	}
	var grounder *grounding.Grounder
	if groundingCfg.Enabled {
		grounder = s.buildGrounder(groundingCfg)
	}
	return engine.Config{
		DBPath:               s.Cfg.DBPath,
		Provider:             provider,
		AgentSpec:            spec,
		StyleDirectives:      pack.StyleDirectives,
		HintStyleOnly:        pack.Builtin && pack.ID == "ladder",
		WeaknessNoteTemplate: pack.WeaknessNoteTemplate,
		NotesDir:             s.Cfg.NotesDir,
		GuardConfig:          &guardCfg,
		PassThreshold:        guardCfg.PassThreshold,
		Grounding:            groundingCfg,
		Grounder:             grounder,
	}
}

// buildGrounder 组装联网查证器：优先挂载已信任启用的外部搜索插件，内置搜索源作为降级兜底。
func (s *AppState) buildGrounder(cfg grounding.Config) *grounding.Grounder {
	if !cfg.Enabled {
		return nil
	}
	var searchers []grounding.Searcher
	for _, p := range s.CapabilityPlugins {
		if p.CanExecute() && p.Manifest.Kind == plugin.KindSearcher {
			searchers = append(searchers, plugin.NewRPCPluginSearcher(p.Manifest))
		}
	}
	if len(searchers) == 0 {
		return grounding.NewGrounder(cfg, nil)
	}
	if fallback := grounding.NewSearcherFromConfig(cfg, nil); fallback != nil {
		searchers = append(searchers, fallback)
	}
	return grounding.NewGrounder(cfg, grounding.NewFallbackSearcher(searchers...))
}

// ReloadHarness 按当前配置重建 Provider 与 Harness（保留本地数据库内容）。
func (s *AppState) ReloadHarness() error {
	provider, err := s.buildProvider()
	if err != nil {
		s.ErrorBanner = "初始化模型供应商失败：" + err.Error()
		return err
	}
	newHarness, err := engine.NewHarness(s.buildHarnessConfig(provider))
	if err != nil {
		s.ErrorBanner = "初始化 Harness 失败：" + err.Error()
		return err
	}
	old := s.harness
	s.harness = newHarness
	s.provider = provider
	s.rebuildCourseMemory()
	if old != nil {
		_ = old.Close()
	}
	if spec, err := engine.LoadAgentSpec(s.Cfg.AgentSpecPath); err == nil {
		s.AgentSpecStatus = fmt.Sprintf("已加载（%d 字）", utf8.RuneCountInString(spec))
	} else {
		s.AgentSpecStatus = "未加载：" + err.Error()
	}
	return nil
}

func (s *AppState) reloadAllPacks() {
	packs := plugin.BuiltinRulePacks()
	packs = append(packs, s.Cfg.CustomPacks...)
	s.AllPacks = packs
}

// ActiveRulePack 返回当前生效的规则包。
func (s *AppState) ActiveRulePack() plugin.RulePack {
	for _, p := range s.AllPacks {
		if p.ID == s.Cfg.ActivePackID {
			return p
		}
	}
	if p, ok := plugin.FindBuiltinPack(s.Cfg.ActivePackID); ok {
		return p
	}
	if p, ok := plugin.FindBuiltinPack(defaultPackID); ok {
		return p
	}
	packs := plugin.BuiltinRulePacks()
	if len(packs) > 0 {
		return packs[0]
	}
	return plugin.RulePack{ID: defaultPackID, Name: "默认规则包"}
}

func (s *AppState) saveConfig() bool {
	if err := SaveAppConfig(s.configDir, s.Cfg); err != nil {
		s.ErrorBanner = "保存配置失败：" + err.Error()
		return false
	}
	return true
}

// pickPreferredModel 从可用模型列表中优先挑选常见多模态/旗舰模型。
func pickPreferredModel(models []string) string {
	keywords := []string{
		"qwen4-max", "doubao-seed", "glm-5", "gemini",
		"gpt-4o", "claude", "deepseek-v4.1", "minimax-m4",
	}
	for _, kw := range keywords {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m), kw) {
				return m
			}
		}
	}
	if len(models) > 0 {
		return models[0]
	}
	return ""
}

func (s *AppState) effectiveAPIKey() string {
	if key := strings.TrimSpace(s.APIKeyInput); key != "" {
		return key
	}
	key, err := s.secrets.Get(apiKeySecretKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(key)
}

// FetchModelsAsync 后台拉取 OpenAI 兼容模型列表，并在当前模型不可用时自动切换。
func (s *AppState) FetchModelsAsync() {
	mode := strings.TrimSpace(s.Cfg.ProviderMode)
	if mode == "mock" || mode == "" {
		s.ModelsStatus = "离线 Mock 模式无需拉取远程模型"
		return
	}
	if mode != "openai" && mode != "ollama" {
		return
	}
	kind := llm.ProviderOpenAI
	if mode == "ollama" {
		kind = llm.ProviderOllama
	}
	cfg := llm.Config{
		Provider: kind,
		BaseURL:  strings.TrimSpace(s.Cfg.BaseURL),
		APIKey:   s.effectiveAPIKey(),
	}
	ctx := s.ctx
	s.ModelsLoading = true
	s.ModelsStatus = "正在自动读取模型列表…"
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		models, err := llm.FetchModels(ctx, cfg)
		s.postUI(func() {
			s.ModelsLoading = false
			if err != nil {
				s.ModelsStatus = "拉取模型失败：" + err.Error()
				return
			}
			s.AvailableModels = models
			s.ModelsStatus = fmt.Sprintf("已自动读取 %d 个模型", len(models))
			if len(models) == 0 {
				return
			}
			current := strings.TrimSpace(s.Cfg.Model)
			for _, m := range models {
				if m == current {
					return
				}
			}
			pick := pickPreferredModel(models)
			if pick == "" {
				return
			}
			s.Cfg.Model = pick
			if s.saveConfig() {
				_ = s.ReloadHarness()
			}
		})
	}()
}

// SelectModel 切换当前使用的模型；在远程供应商模式下立即持久化并重建 Harness。
func (s *AppState) SelectModel(modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" || modelID == s.Cfg.Model {
		return
	}
	s.Cfg.Model = modelID
	if s.Cfg.ProviderMode == "openai" || s.Cfg.ProviderMode == "ollama" {
		if !s.saveConfig() {
			return
		}
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.StatusBanner = "已切换模型：" + modelID
}

// ---------- 主线程数据刷新辅助 ----------

func findSource(sources []memory.Source, id string) (memory.Source, bool) {
	for _, src := range sources {
		if src.ID == id {
			return src, true
		}
	}
	return memory.Source{}, false
}

func findKP(kps []memory.KnowledgePoint, id string) (memory.KnowledgePoint, bool) {
	if id == "" {
		return memory.KnowledgePoint{}, false
	}
	for _, kp := range kps {
		if kp.ID == id {
			return kp, true
		}
	}
	return memory.KnowledgePoint{}, false
}

func firstEnabledKP(kps []memory.KnowledgePoint) (memory.KnowledgePoint, bool) {
	for _, kp := range kps {
		if kp.Enabled {
			return kp, true
		}
	}
	return memory.KnowledgePoint{}, false
}

func (s *AppState) scrollToChunk(chunkID string) {
	if s.SourceEditor == nil || chunkID == "" {
		return
	}
	if line, ok := s.chunkLines[chunkID]; ok {
		s.SourceEditor.ScrollTo(line)
	}
}

// ---------- 原课件 PDF 预览 ----------

var (
	cnPagePattern = regexp.MustCompile(`第\s*(\d+)\s*(?:[-–—~～至到]\s*\d+\s*)?页`)
	enPagePattern = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:page|p)\.?\s*(\d+)`)
)

// extractPageNumber 优先使用切片页码，否则从来源定位串解析首个页码。
func extractPageNumber(locator string, chunkPage int) int {
	if chunkPage > 0 {
		return chunkPage
	}
	locator = strings.TrimSpace(locator)
	if locator == "" {
		return 1
	}
	for _, re := range []*regexp.Regexp{cnPagePattern, enPagePattern} {
		if m := re.FindStringSubmatch(locator); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 1
}

// SetPDFViewMode 切换原课件 PDF 预览与提取文本预览。
func (s *AppState) SetPDFViewMode(mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "pdf" && mode != "text" {
		return
	}
	s.PDFViewMode = mode
	if mode != "pdf" {
		return
	}
	src, ok := s.SelectedSource()
	if !ok || src.SourceType != ingest.TypePDF {
		return
	}
	page := s.PDFPage
	if page < 1 {
		page = 1
	}
	s.loadPDFPreview(src, page)
}

// JumpPDFPage 更新当前定位页码并导航内嵌 PDF 视图。
func (s *AppState) JumpPDFPage(page int) {
	if page < 1 {
		page = 1
	}
	s.PDFPage = page
	if s.PDFWebView == nil || s.PDFWebView.IsDestroyed() {
		return
	}
	if !s.PDFFileAvailable || s.pdfServer == nil {
		return
	}
	src, ok := s.SelectedSource()
	if !ok {
		return
	}
	u := s.pdfServer.URLFor(src.ID, page)
	if u == "" {
		return
	}
	_ = s.PDFWebView.Page().LoadURL(u)
}

// loadPDFPreview 为本地 PDF 资料登记预览服务并按需创建或导航内嵌 WebView。
func (s *AppState) loadPDFPreview(src memory.Source, page int) {
	if page < 1 {
		page = 1
	}
	if src.SourceType != ingest.TypePDF {
		s.PDFFileAvailable = false
		return
	}
	path := strings.TrimSpace(src.OriginPath)
	if s.pdfServer == nil || !isLocalPDFFile(path) {
		s.PDFFileAvailable = false
		return
	}
	if s.PDFViewMode == "" {
		s.PDFViewMode = "pdf"
	}
	if s.pdfServer.Register(src.ID, path) == "" {
		s.PDFFileAvailable = false
		return
	}
	u := s.pdfServer.URLFor(src.ID, page)
	if u == "" {
		s.PDFFileAvailable = false
		return
	}
	s.PDFFileAvailable = true
	s.PDFPage = page
	// Defer native WebView creation until the learner opens the document.
	if !wbRightOpen || wbRightTab != "source" || s.window == nil || !embeddedPDFEnabled() || s.PDFViewMode == "text" {
		return
	}
	if s.PDFWebView == nil || s.PDFWebView.IsDestroyed() {
		var wv *mygo.WebView
		var werr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					wv = nil
					werr = fmt.Errorf("创建内嵌预览失败：%v", r)
				}
			}()
			wv, werr = s.window.NewWebView(mygo.WebViewOptions{URL: u, BackgroundColor: "#0D1017"})
		}()
		if werr != nil || wv == nil {
			s.PDFViewMode = "text"
			msg := "原课件 PDF 预览不可用，已切换为提取文本视图。"
			if werr != nil {
				msg += werr.Error()
			}
			s.ErrorBanner = msg
			return
		}
		s.PDFWebView = wv
		return
	}
	_ = s.PDFWebView.Page().LoadURL(u)
}

func (s *AppState) pdfPageForKP(kp memory.KnowledgePoint) int {
	chunkPage := 0
	if kp.ChunkID != "" {
		for _, ch := range s.Chunks {
			if ch.ID == kp.ChunkID {
				chunkPage = ch.PageNo
				break
			}
		}
	}
	return extractPageNumber(kp.SourceLocator, chunkPage)
}

func (s *AppState) rebuildSourceEditor(src memory.Source, chunks []memory.Chunk, imageData []byte) {
	if s.SourceEditor == nil {
		s.SourceEditor = &editor.State{}
	}
	s.SourceEditor.ReadOnly = true
	s.SourceEditor.SoftWrap = true
	s.chunkLines = map[string]int{}

	if src.SourceType == ingest.TypeImage {
		s.SourceImage = nil
		info := s.sourceImageInfos[src.ID]
		if info == "" {
			info = imageInfoFromSource(src)
		}
		if len(imageData) == 0 {
			imageData = s.sourceImages[src.ID]
		}
		if len(imageData) > 0 {
			if img, err := ui.DecodeImage(imageData); err == nil {
				s.SourceImage = img
				if s.sourceImageInfos[src.ID] == "" {
					info = fmt.Sprintf("图片素材（%d KB）", max(1, (len(imageData)+1023)/1024))
				}
			} else if info == "" {
				info = "图片素材（无法解码预览）"
			}
		}
		if info == "" {
			info = "图片素材"
		}
		s.SourceImageInfo = info
		buf := editor.NewBuffer("该资料为图片素材，暂无文本切片。")
		buf.SetLanguage(nil)
		s.SourceEditor.Buffer = buf
		return
	}

	s.SourceImage = nil
	s.SourceImageInfo = ""
	lines := make([]string, 0)
	for i, ch := range chunks {
		if i > 0 {
			lines = append(lines, "")
		}
		s.chunkLines[ch.ID] = len(lines)
		content := strings.ReplaceAll(ch.Content, "\r\n", "\n")
		content = strings.ReplaceAll(content, "\r", "\n")
		lines = append(lines, strings.Split(content, "\n")...)
	}
	text := strings.Join(lines, "\n")
	buf := editor.NewBuffer(text)
	if lang := editor.LanguageFor(editorFilenameForSource(src)); lang != nil {
		buf.SetLanguage(lang)
	}
	s.SourceEditor.Buffer = buf
}

func editorFilenameForSource(src memory.Source) string {
	if p := strings.TrimSpace(src.OriginPath); p != "" {
		return p
	}
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = "document"
	}
	if filepath.Ext(title) != "" {
		return title
	}
	switch src.SourceType {
	case ingest.TypeMarkdown:
		return title + ".md"
	case ingest.TypeText:
		return title + ".txt"
	case ingest.TypeCode:
		var meta struct {
			Language string `json:"language"`
		}
		_ = json.Unmarshal([]byte(src.MetadataJSON), &meta)
		return title + codeExtension(meta.Language)
	case ingest.TypePDF:
		return title + ".pdf"
	case ingest.TypeImage:
		return title + ".png"
	default:
		return title + ".txt"
	}
}

func codeExtension(language string) string {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "go":
		return ".go"
	case "python":
		return ".py"
	case "rust":
		return ".rs"
	case "typescript":
		return ".ts"
	case "javascript":
		return ".js"
	case "java":
		return ".java"
	case "c":
		return ".c"
	case "cpp":
		return ".cpp"
	case "csharp":
		return ".cs"
	case "ruby":
		return ".rb"
	case "php":
		return ".php"
	case "shell":
		return ".sh"
	case "powershell":
		return ".ps1"
	case "sql":
		return ".sql"
	case "yaml":
		return ".yml"
	case "json":
		return ".json"
	case "toml":
		return ".toml"
	case "html":
		return ".html"
	case "css":
		return ".css"
	default:
		return ".txt"
	}
}

func imageInfoFromSource(src memory.Source) string {
	var meta struct {
		MIME      string `json:"mime"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		SizeBytes int    `json:"size_bytes"`
	}
	if json.Unmarshal([]byte(src.MetadataJSON), &meta) == nil {
		if meta.MIME != "" || meta.Width > 0 || meta.Height > 0 {
			size := meta.SizeBytes
			kb := 0
			if size > 0 {
				kb = max(1, (size+1023)/1024)
			}
			return fmt.Sprintf("图片素材：%s · %dx%d · %d KB", meta.MIME, meta.Width, meta.Height, kb)
		}
	}
	return "图片素材"
}

func formatImageAssetInfo(asset *ingest.ImageAsset) string {
	if asset == nil {
		return ""
	}
	kb := max(1, (asset.SizeBytes+1023)/1024)
	return fmt.Sprintf("图片素材：%s · %dx%d · %d KB", asset.MIME, asset.Width, asset.Height, kb)
}

func (s *AppState) loadSourceIntoState(src memory.Source, resetHint bool) {
	if s.harness == nil {
		return
	}
	chunks, err := s.harness.ListChunks(src.ID)
	if err != nil {
		s.ErrorBanner = "读取资料切片失败：" + err.Error()
		return
	}
	kps, err := s.harness.ListKnowledgePoints(memory.KPFilter{SourceID: src.ID})
	if err != nil {
		s.ErrorBanner = "读取知识点失败：" + err.Error()
		return
	}
	s.SelectedSourceID = src.ID
	s.Chunks = chunks
	s.KnowledgePoints = kps

	imageData := s.sourceImages[src.ID]
	if src.SourceType == ingest.TypeImage && len(imageData) == 0 && strings.TrimSpace(src.OriginPath) != "" {
		if data, err := os.ReadFile(src.OriginPath); err == nil {
			imageData = data
			if s.sourceImages == nil {
				s.sourceImages = map[string][]byte{}
			}
			s.sourceImages[src.ID] = data
		}
	}
	s.rebuildSourceEditor(src, chunks, imageData)
	if src.SourceType == ingest.TypePDF {
		s.PDFViewMode = "pdf"
		s.loadPDFPreview(src, 1)
	} else {
		s.PDFFileAvailable = false
	}

	kp, ok := findKP(kps, s.SelectedKPID)
	if !ok {
		kp, ok = firstEnabledKP(kps)
		if !ok && len(kps) > 0 {
			kp, ok = kps[0], true
		}
		if ok {
			s.SelectedKPID = kp.ID
		} else {
			s.SelectedKPID = ""
		}
		if resetHint {
			s.CurrentHintLevel = 0
		}
	} else if resetHint {
		s.CurrentHintLevel = 0
	}
	if ok {
		s.scrollToChunk(kp.ChunkID)
		if s.PDFFileAvailable {
			s.JumpPDFPage(s.pdfPageForKP(kp))
		}
	}
}

func (s *AppState) reloadKPsForSourceInternal(sourceID string) {
	if s.harness == nil || strings.TrimSpace(sourceID) == "" {
		return
	}
	kps, err := s.harness.ListKnowledgePoints(memory.KPFilter{SourceID: sourceID})
	if err != nil {
		s.ErrorBanner = "读取知识点失败：" + err.Error()
		return
	}
	s.KnowledgePoints = kps
	if s.SelectedKPID != "" {
		if _, ok := findKP(kps, s.SelectedKPID); !ok {
			s.SelectedKPID = ""
		}
	}
	if s.SelectedKPID == "" {
		if kp, ok := firstEnabledKP(kps); ok {
			s.SelectedKPID = kp.ID
		} else if len(kps) > 0 {
			s.SelectedKPID = kps[0].ID
		}
	}
}

func (s *AppState) refreshWeaknessesInternal() {
	if s.harness == nil {
		return
	}
	subjects, err := s.harness.ListWeaknessSubjects()
	if err != nil {
		s.ErrorBanner = "读取盲区学科失败：" + err.Error()
		return
	}
	s.WeaknessSubjects = subjects
	filter := memory.WeaknessFilter{Subject: s.SelectedWeakSubject}
	if !s.ShowResolvedWeaknesses {
		filter.Status = memory.WeaknessActive
	}
	weaknesses, err := s.harness.ListWeaknesses(filter)
	if err != nil {
		s.ErrorBanner = "读取盲区列表失败：" + err.Error()
		return
	}
	s.Weaknesses = weaknesses
}

func (s *AppState) searchQuickRefInternal() {
	if s.harness == nil {
		return
	}
	cards, err := s.harness.SearchQuickRef(s.QuickRefQuery, s.QuickRefSubject, "", 50)
	if err != nil {
		s.ErrorBanner = "检索速查卡失败：" + err.Error()
		return
	}
	s.QuickRefCards = cards
	if s.SelectedCardID != "" {
		found := false
		for _, c := range cards {
			if c.ID == s.SelectedCardID {
				found = true
				break
			}
		}
		if !found {
			s.SelectedCardID = ""
		}
	}
	if s.SelectedCardID == "" && len(cards) > 0 {
		s.SelectedCardID = cards[0].ID
	}
}

func (s *AppState) refreshTracesInternal() {
	if s.harness == nil {
		return
	}
	s.Traces = s.harness.RecentTraces(50)
}

// RefreshAll 重新加载资料、知识点、盲区、速查卡、规则包与透视记录。
func (s *AppState) RefreshAll() {
	s.reloadAllPacks()
	if s.harness == nil {
		return
	}
	if sources, err := s.harness.ListSources(""); err == nil {
		s.Sources = sources
	} else {
		s.ErrorBanner = "读取资料列表失败：" + err.Error()
	}
	if s.SelectedSourceID != "" {
		if src, ok := findSource(s.Sources, s.SelectedSourceID); ok {
			s.loadSourceIntoState(src, false)
		} else {
			s.SelectedSourceID = ""
		}
	}
	if s.SelectedSourceID == "" && len(s.Sources) > 0 {
		first := s.Sources[0]
		// The last lesson can belong to an older import.
		if sessions, err := s.harness.ListSessions(""); err == nil {
			latest := first.CreatedAt
			for _, session := range sessions {
				if session.Mode == memory.SessionStudy && session.UpdatedAt.After(latest) {
					if src, ok := findSource(s.Sources, session.SourceID); ok {
						first, latest = src, session.UpdatedAt
					}
				}
			}
		}
		s.selectSourceInternal(first.ID, true)
	}
	s.refreshWeaknessesInternal()
	s.searchQuickRefInternal()
	s.refreshTracesInternal()
	s.RefreshTutorStateInternal()
}

// saveCurrentSessionMessages 将当前对话流副本缓存到当前会话 ID 下，切换资料/会话前调用。
func (s *AppState) saveCurrentSessionMessages() {
	if s.ActiveSession == nil || strings.TrimSpace(s.ActiveSession.ID) == "" {
		return
	}
	if s.sessionMessages == nil {
		s.sessionMessages = map[string][]ChatMessage{}
	}
	cp := make([]ChatMessage, len(s.Messages))
	copy(cp, s.Messages)
	s.sessionMessages[s.ActiveSession.ID] = cp
}

// listStudySessionsForSource 返回指定资料下的学习会话（按 UpdatedAt/CreatedAt 倒序，最新在前）。
func (s *AppState) listStudySessionsForSource(sourceID string) []memory.Session {
	if s.harness == nil || strings.TrimSpace(sourceID) == "" {
		return nil
	}
	all, err := s.harness.ListSessions("")
	if err != nil {
		s.ErrorBanner = "读取学习会话失败：" + err.Error()
		return nil
	}
	out := make([]memory.Session, 0)
	for _, sess := range all {
		if sess.SourceID == sourceID && sess.Mode == memory.SessionStudy {
			out = append(out, sess)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func newMessageAt(role, title, body, badge string, ts time.Time) ChatMessage {
	if ts.IsZero() {
		ts = time.Now()
	}
	return ChatMessage{
		Role:      role,
		Title:     title,
		Body:      body,
		Badge:     badge,
		Timestamp: ts.Format("2006-01-02 15:04:05"),
	}
}

func formatFreeAskBody(reply string, citations []memory.Citation, offTopic bool) string {
	body := strings.TrimSpace(reply)
	if len(citations) > 0 {
		var b strings.Builder
		b.WriteString(body)
		b.WriteString("\n\n**联网参考来源**")
		for _, c := range citations {
			label := strings.TrimSpace(c.Label)
			u := strings.TrimSpace(c.URL)
			if label == "" {
				label = u
			}
			if u != "" {
				fmt.Fprintf(&b, "\n- [%s](%s)", label, u)
			} else if label != "" {
				fmt.Fprintf(&b, "\n- %s", label)
			}
		}
		body = b.String()
	}
	if offTopic {
		body += "\n\n> *提示：该问题超出当前资料范围，未计入本学习会话上下文。*"
	}
	return body
}

type restoredLegacySessionState struct {
	KPID            string
	CheckItems      []pedagogy.QuestionCheckItem
	PendingRetry    bool
	RetryPassedSeqs []int
	HintLevel       int
	HasActiveLegacy bool
}

func applyLegacySessionStateEvent(state *restoredLegacySessionState, ev memory.Event) {
	if state == nil {
		return
	}
	switch ev.EventType {
	case "ask_question":
		var p struct {
			CheckItems []pedagogy.QuestionCheckItem `json:"check_items"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
			return
		}
		state.HasActiveLegacy = true
		state.KPID = strings.TrimSpace(ev.KPID)
		state.CheckItems = append([]pedagogy.QuestionCheckItem(nil), p.CheckItems...)
		state.PendingRetry = false
		state.RetryPassedSeqs = nil
		state.HintLevel = 0
	case "hint":
		var p struct {
			Level int `json:"level"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
			return
		}
		evKPID := strings.TrimSpace(ev.KPID)
		if state.HasActiveLegacy &&
			(state.KPID == "" || evKPID == "" || evKPID == state.KPID) &&
			p.Level > 0 && p.Level > state.HintLevel {
			state.HintLevel = pedagogy.ClampHintLevel(p.Level)
		}
	case "grade":
		var p struct {
			CanRetry   bool  `json:"can_retry"`
			PassedSeqs []int `json:"passed_seqs"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
			return
		}
		evKPID := strings.TrimSpace(ev.KPID)
		if state.HasActiveLegacy && state.KPID != "" && evKPID != "" && evKPID != state.KPID {
			return
		}
		if p.CanRetry {
			state.HasActiveLegacy = true
			state.PendingRetry = true
			state.RetryPassedSeqs = append([]int(nil), p.PassedSeqs...)
		} else {
			*state = restoredLegacySessionState{}
		}
	case "give_up":
		evKPID := strings.TrimSpace(ev.KPID)
		if state.HasActiveLegacy && state.KPID != "" && evKPID != "" && evKPID != state.KPID {
			return
		}
		*state = restoredLegacySessionState{}
	}
}

func (s *AppState) applyRestoredLegacyStateInternal(legacy restoredLegacySessionState) {
	s.ActiveCheckItems = append([]pedagogy.QuestionCheckItem(nil), legacy.CheckItems...)
	s.PendingRetry = legacy.PendingRetry
	s.RetryPassedSeqs = append([]int(nil), legacy.RetryPassedSeqs...)
	s.CurrentHintLevel = legacy.HintLevel
	s.ActiveLegacyKPID = legacy.KPID
	if legacy.HasActiveLegacy && legacy.KPID != "" {
		s.SelectedKPID = legacy.KPID
	}
}

// loadSessionMessagesFromStore 从 SQLite events 重建干净的会话消息与传统题状态。
func (s *AppState) loadSessionMessagesFromStore(sessionID string) ([]ChatMessage, restoredLegacySessionState) {
	msgs, legacy, _ := s.loadSessionMessagesFromStoreChecked(sessionID)
	return msgs, legacy
}

// loadSessionMessagesFromStoreChecked 在读取成功时返回 true，避免瞬时读取失败清空当前界面与缓存。
func (s *AppState) loadSessionMessagesFromStoreChecked(sessionID string) ([]ChatMessage, restoredLegacySessionState, bool) {
	if s.harness == nil || s.harness.Store() == nil || strings.TrimSpace(sessionID) == "" {
		return nil, restoredLegacySessionState{}, false
	}
	events, err := s.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		s.ErrorBanner = "读取会话历史失败：" + err.Error()
		return nil, restoredLegacySessionState{}, false
	}
	msgs := make([]ChatMessage, 0, len(events))
	var legacy restoredLegacySessionState
	var guide memory.Event
	for _, ev := range events {
		applyLegacySessionStateEvent(&legacy, ev)
		switch ev.EventType {
		case studyGuideEvent:
			guide = ev
		case memory.StudyTurnEvent:
			var turn memory.StudyTurn
			if json.Unmarshal([]byte(ev.PayloadJSON), &turn) == nil && turn.TargetID != "" && turn.Reply != "" {
				msgs = append(msgs, studyMessages(ev, turn)...)
			}
		case studyInterruptedEvent:
			var turn memory.StudyTurn
			if json.Unmarshal([]byte(ev.PayloadJSON), &turn) == nil && turn.TargetID != "" && turn.Question != "" {
				msgs = append(msgs, interruptedStudyMessage(turn, ev.CreatedAt))
			}
		case memory.NotebookEditEvent:
			s.applyMemoryChange(ev)
		case studyReviewEvent:
			s.applyStudyReview(ev)
		case "ask_question":
			var p struct {
				Question   string                       `json:"question"`
				CheckItems []pedagogy.QuestionCheckItem `json:"check_items"`
			}
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				continue
			}
			msgs = append(msgs, newMessageAt("tutor", "考察题", p.Question, "出题", ev.CreatedAt))
		case "hint":
			var p struct {
				Level   int              `json:"level"`
				Action  guardrail.Action `json:"action"`
				Content string           `json:"content"`
			}
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				continue
			}
			msgs = append(msgs, newMessageAt("hint", fmt.Sprintf("L%d 提示", p.Level), p.Content, guardBadge(p.Action), ev.CreatedAt))
		case "grade":
			var p struct {
				Verdict       guardrail.GradeVerdict  `json:"verdict"`
				Outcome       pedagogy.MasteryOutcome `json:"outcome"`
				WeaknessID    string                  `json:"weakness_id"`
				ResolvedCount int64                   `json:"resolved_count"`
				Answer        string                  `json:"answer"`
				IsRetry       bool                    `json:"is_retry"`
				CanRetry      bool                    `json:"can_retry"`
				PassedSeqs    []int                   `json:"passed_seqs"`
				MissedSeqs    []int                   `json:"missed_seqs"`
			}
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				continue
			}
			if ans := strings.TrimSpace(p.Answer); ans != "" {
				title := "我的作答"
				if p.IsRetry {
					title = "补答"
				}
				msgs = append(msgs, newMessageAt("user", title, ans, "", ev.CreatedAt))
			}
			res := pedagogy.AnswerResult{
				Verdict:       p.Verdict,
				Outcome:       p.Outcome,
				WeaknessID:    p.WeaknessID,
				ResolvedCount: p.ResolvedCount,
				CanRetry:      p.CanRetry,
				IsRetry:       p.IsRetry,
				PassedSeqs:    p.PassedSeqs,
				MissedSeqs:    p.MissedSeqs,
			}
			msgs = append(msgs, newMessageAt("verdict", "评分结果", formatVerdictBody(res),
				masteryStatusLabel(p.Outcome.NewStatus), ev.CreatedAt))
		case "give_up":
			var p struct {
				Explanation string `json:"explanation"`
			}
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				continue
			}
			msgs = append(msgs, newMessageAt("verdict", "参考解析", p.Explanation, "已放弃", ev.CreatedAt))
		case "free_ask":
			var p struct {
				Question  string            `json:"question"`
				Reply     string            `json:"reply"`
				Citations []memory.Citation `json:"citations"`
				OffTopic  bool              `json:"off_topic"`
			}
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				continue
			}
			msgs = append(msgs, newMessageAt("user", "自由追问", p.Question, "", ev.CreatedAt))
			msgs[len(msgs)-1].SkipHistory = p.OffTopic
			if strings.TrimSpace(p.Reply) != "" {
				badge := ""
				if p.OffTopic {
					badge = "偏题提示"
				}
				msgs = append(msgs, newMessageAt("tutor", "自由追问",
					formatFreeAskBody(p.Reply, p.Citations, p.OffTopic), badge, ev.CreatedAt))
				msgs[len(msgs)-1].SkipHistory = p.OffTopic
			}
		}
	}
	if len(msgs) == 0 && guide.ID != "" {
		msgs = s.restoreGuide(guide)
	}
	return msgs, legacy, true
}

func (s *AppState) legacySessionStateFromStore(sessionID string) restoredLegacySessionState {
	if s.harness == nil || s.harness.Store() == nil || strings.TrimSpace(sessionID) == "" {
		return restoredLegacySessionState{}
	}
	events, err := s.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		return restoredLegacySessionState{}
	}
	var state restoredLegacySessionState
	for _, ev := range events {
		applyLegacySessionStateEvent(&state, ev)
	}
	return state
}

// restoreSessionMessages 优先使用内存缓存恢复消息，并同步从 events 还原传统题状态。
func (s *AppState) restoreSessionMessages(sessionID string) ([]ChatMessage, restoredLegacySessionState) {
	if s.sessionMessages == nil {
		s.sessionMessages = map[string][]ChatMessage{}
	}
	if cached, ok := s.sessionMessages[sessionID]; ok {
		_, legacy := s.loadSessionMessagesFromStore(sessionID)
		return append([]ChatMessage(nil), cached...), legacy
	}
	msgs, legacy := s.loadSessionMessagesFromStore(sessionID)
	s.sessionMessages[sessionID] = append([]ChatMessage(nil), msgs...)
	return msgs, legacy
}

func (s *AppState) selectSourceInternal(sourceID string, resetHint bool) {
	if s.harness == nil {
		return
	}
	src, ok := findSource(s.Sources, sourceID)
	if !ok {
		if sources, err := s.harness.ListSources(""); err == nil {
			s.Sources = sources
			src, ok = findSource(sources, sourceID)
		}
	}
	if !ok {
		if got, err := s.harness.Store().GetSource(sourceID); err == nil {
			src, ok = got, true
		}
	}
	if !ok {
		s.ErrorBanner = "未找到资料：" + sourceID
		return
	}
	s.saveCurrentSessionMessages()
	s.loadSourceIntoState(src, resetHint)
	sessions := s.listStudySessionsForSource(sourceID)
	s.SourceSessions = sessions
	if len(sessions) > 0 {
		sc := sessions[0]
		s.ActiveSession = &sc
		var legacy restoredLegacySessionState
		s.Messages, legacy = s.restoreSessionMessages(sc.ID)
		s.applyRestoredLegacyStateInternal(legacy)
	} else {
		s.ActiveSession = nil
		s.Messages = nil
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
		s.CurrentHintLevel = 0
		if sess, err := s.harness.StartStudySession(sourceID, ""); err == nil {
			sc := sess
			s.ActiveSession = &sc
			s.SourceSessions = s.listStudySessionsForSource(sourceID)
		} else {
			s.ErrorBanner = "创建学习会话失败：" + err.Error()
		}
	}
	s.StreamingText = ""
	s.AnswerInput = ""
	s.StatusBanner = ""
	s.resetTutorStateInternal()
	s.RefreshTutorStateInternal()
	if len(s.Messages) == 1 && s.studying() && tutorTargetExists(s.Targets, s.Messages[0].guideStart) {
		s.SelectTarget(s.Messages[0].guideStart)
	}
	s.resumeStudy()
}

// ---------- 工作台 ----------

// collectImportWarnings 合并导入与抽取阶段的告警并保持顺序去重。
func collectImportWarnings(outcome engine.ImportOutcome) []string {
	var out []string
	seen := map[string]bool{}
	add := func(list []string) {
		for _, w := range list {
			w = strings.TrimSpace(w)
			if w == "" || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
	}
	if outcome.Ingest != nil {
		add(outcome.Ingest.Warnings)
	}
	if outcome.Extraction != nil {
		add(outcome.Extraction.Warnings)
	}
	return out
}

func (s *AppState) finishImportInWorker(h *engine.Harness, outcome engine.ImportOutcome, imageData []byte) {
	source := outcome.Ingest.Source
	if outcome.Extraction != nil {
		source = outcome.Extraction.Source
	}
	sourceID := source.ID
	sources, _ := h.ListSources("")
	if src, ok := findSource(sources, sourceID); ok {
		source = src
	}
	chunks, _ := h.ListChunks(sourceID)
	kps, _ := h.ListKnowledgePoints(memory.KPFilter{SourceID: sourceID})
	targets, _ := h.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
	if len(targets) == 0 && outcome.Outline != nil {
		targets = append(targets, outcome.Outline.Targets...)
	}
	// Reuse an existing study session for this source instead of creating a
	// duplicate when an import is retried or the same material is re-imported.
	var sess memory.Session
	var sessErr error
	if sessions, err := h.ListSessions(""); err == nil {
		for _, candidate := range sessions {
			if candidate.SourceID != sourceID || candidate.Mode != memory.SessionStudy {
				continue
			}
			if sess.ID == "" || candidate.UpdatedAt.After(sess.UpdatedAt) {
				sess = candidate
			}
		}
	}
	if sess.ID == "" {
		sess, sessErr = h.StartStudySession(sourceID, "")
	}
	var intro knowledge.LessonIntro
	if outcome.Extraction != nil {
		intro = outcome.Extraction.Intro
	}
	guide := buildStudyGuide(source, chunks, kps, targets, intro)
	info := ""
	if outcome.Ingest != nil && outcome.Ingest.Image != nil {
		if len(imageData) == 0 {
			imageData = outcome.Ingest.Image.Data
		}
		info = formatImageAssetInfo(outcome.Ingest.Image)
	}
	traces := h.RecentTraces(50)
	warnings := collectImportWarnings(outcome)

	s.postFinish(func() {
		// 切换资料前先把上一份资料的当前对话流写入其会话缓存，避免串台。
		s.saveCurrentSessionMessages()
		s.Sources = sources
		s.SelectedSourceID = sourceID
		s.Chunks = chunks
		s.KnowledgePoints = kps
		s.ActiveSession = nil
		if sessErr == nil {
			sc := sess
			s.ActiveSession = &sc
		} else {
			s.ErrorBanner = "创建学习会话失败：" + sessErr.Error()
		}
		s.CurrentHintLevel = 0
		s.AnswerInput = ""
		s.StreamingText = ""
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
		s.FreeAskExcerpt = ""
		s.FreeAskQuestion = ""
		wbRightOpen, wbRightTab = false, "source"
		s.SourceSessions = s.listStudySessionsForSource(sourceID)
		if len(imageData) > 0 {
			if s.sourceImages == nil {
				s.sourceImages = map[string][]byte{}
			}
			s.sourceImages[sourceID] = append([]byte(nil), imageData...)
		}
		if info != "" {
			if s.sourceImageInfos == nil {
				s.sourceImageInfos = map[string]string{}
			}
			s.sourceImageInfos[sourceID] = info
		}
		s.rebuildSourceEditor(source, chunks, imageData)
		if source.SourceType == ingest.TypePDF {
			s.PDFViewMode = "pdf"
			s.loadPDFPreview(source, 1)
		} else {
			s.PDFFileAvailable = false
		}
		var startKP *memory.KnowledgePoint
		if guide.StartKPID != "" {
			if kp, ok := findKP(kps, guide.StartKPID); ok {
				startKP = &kp
			}
		}
		if startKP == nil {
			if kp, ok := firstEnabledKP(kps); ok {
				startKP = &kp
			} else if len(kps) > 0 {
				kp := kps[0]
				startKP = &kp
			}
		}
		if startKP != nil {
			s.SelectedKPID = startKP.ID
			s.scrollToChunk(startKP.ChunkID)
			if s.PDFFileAvailable {
				s.JumpPDFPage(s.pdfPageForKP(*startKP))
			}
		} else {
			s.SelectedKPID = ""
		}
		if guide.StartTargetID != "" {
			s.SelectedTargetID = guide.StartTargetID
		}
		importBody := guide.Body
		if len(warnings) > 0 {
			importBody += "\n\n⚠️ 解析提示：\n- " + strings.Join(warnings, "\n- ")
		}
		s.Messages = nil
		if s.ActiveSession != nil {
			var legacy restoredLegacySessionState
			s.Messages, legacy = s.restoreSessionMessages(s.ActiveSession.ID)
			s.applyRestoredLegacyStateInternal(legacy)
		}
		if len(s.Messages) == 0 {
			s.showImportGuide(source, guide.StartTargetID, importBody)
		}
		s.Traces = traces
		s.searchQuickRefInternal()
		status := fmt.Sprintf("已导入《%s》，共 %d 个考点。", source.Title, len(kps))
		if len(warnings) > 0 {
			status += fmt.Sprintf("（含 %d 条解析提示）", len(warnings))
		}
		s.StatusBanner = ""
		if len(warnings) > 0 {
			s.StatusBanner = status
		}
		s.RefreshTutorStateInternal()
		s.resumeStudy()
		s.refreshRecommendationInternal("")
	})
}

// ImportFileAsync 后台导入本地文件并抽取考点、Rubric 与速查卡。
func (s *AppState) ImportFileAsync(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		s.ErrorBanner = "文件路径不能为空"
		return
	}
	s.launchOp("正在导入资料…", func(h *engine.Harness, ctx context.Context) {
		// A retry of the same local file should not pay for extraction twice
		// or replace an in-progress conversation with a fresh session.
		if sources, err := h.ListSources(""); err == nil {
			for _, src := range sources {
				if src.OriginPath != path || src.ContentHash == "" {
					continue
				}
				data, err := os.ReadFile(path)
				if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != src.ContentHash {
					continue
				}
				s.postFinish(func() {
					if s.SelectedSourceID != src.ID {
						s.selectSourceInternal(src.ID, true)
					}
					s.ActiveTab = TabWorkbench
					s.StatusBanner = "已打开这份资料，保留原有学习记录。"
				})
				return
			}
		}
		outcome, err := h.ImportFile(ctx, path, ingest.Options{}, knowledge.ExtractOptions{})
		if err != nil {
			s.postFail("无法导入这份资料，请检查文件是否可读", err)
			return
		}
		s.finishImportInWorker(h, outcome, nil)
	})
}

func (s *AppState) importBytesAsync(name string, data []byte, label string) {
	s.launchOp(label, func(h *engine.Harness, ctx context.Context) {
		outcome, err := h.ImportBytes(ctx, name, data, ingest.Options{}, knowledge.ExtractOptions{})
		if err != nil {
			s.postFail("导入资料失败", err)
			return
		}
		s.finishImportInWorker(h, outcome, nil)
	})
}

func openDialogSafe(opts mygo.OpenDialogOptions) (paths []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("文件对话框不可用：%v", r)
		}
	}()
	return mygo.Dialog.Open(opts)
}

func saveDialogSafe(opts mygo.SaveDialogOptions) (path string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("保存对话框不可用：%v", r)
		}
	}()
	return mygo.Dialog.Save(opts)
}

func readClipboardImageSafe() (data []byte) {
	defer func() {
		if recover() != nil {
			data = nil
		}
	}()
	return mygo.Clipboard.ReadImage()
}

// OpenImportFileDialog 弹出系统文件选择框并导入所选资料。
func (s *AppState) OpenImportFileDialog() {
	paths, err := openDialogSafe(mygo.OpenDialogOptions{
		Parent: s.window,
		Title:  "选择学习资料",
		Filters: []mygo.FileFilter{
			{
				Name: "支持的学习资料",
				Extensions: []string{
					"md", "markdown", "txt", "pdf", "docx", "png", "jpg", "jpeg", "webp", "gif",
					"go", "py", "js", "ts", "json", "yaml", "yml",
				},
			},
			{Name: "Word (*.docx)", Extensions: []string{"docx"}},
		},
	})
	if err != nil {
		s.ErrorBanner = "打开文件选择框失败：" + err.Error()
		return
	}
	if len(paths) == 0 {
		return
	}
	s.ImportFileAsync(paths[0])
}

// PasteClipboardImageAsync 读取剪贴板图片并按多模态流程导入。
func (s *AppState) PasteClipboardImageAsync() {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	if !s.CurrentCapabilities().Vision {
		s.ErrorBanner = llm.ErrVisionNotSupported.Error()
		return
	}
	s.launchOp("正在读取剪贴板图片…", func(h *engine.Harness, ctx context.Context) {
		data := readClipboardImageSafe()
		if len(data) == 0 {
			s.postFinish(func() {
				s.ErrorBanner = "剪贴板中没有可用的图片。请先截图或复制图片后再试。"
				s.Messages = append(s.Messages, s.newMessage("error", "剪贴板无图片", s.ErrorBanner, "提示"))
			})
			return
		}
		outcome, err := h.ImportImage(ctx, "剪贴板截图.png", data, ingest.Options{}, knowledge.ExtractOptions{})
		if err != nil {
			s.postFail("导入剪贴板图片失败", err)
			return
		}
		s.finishImportInWorker(h, outcome, data)
	})
}

// LoadSampleMaterialAsync 一键导入内置中文样例资料。
func (s *AppState) LoadSampleMaterialAsync() {
	s.importBytesAsync("示例-计算机网络.md", []byte(sampleMaterialMarkdown), "正在载入示例资料…")
}

// SelectSource 选中资料并重建只读原文编辑器与图片元信息。
func (s *AppState) SelectSource(sourceID string) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		s.ErrorBanner = "资料 ID 不能为空"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.ErrorBanner = ""
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	s.selectSourceInternal(sourceID, true)
}

func (s *AppState) resolveSource(sourceID string) (memory.Source, bool) {
	if src, ok := findSource(s.Sources, sourceID); ok {
		return src, true
	}
	if s.harness == nil {
		return memory.Source{}, false
	}
	if sources, err := s.harness.ListSources(""); err == nil {
		s.Sources = sources
		if src, ok := findSource(sources, sourceID); ok {
			return src, true
		}
	}
	if got, err := s.harness.Store().GetSource(sourceID); err == nil {
		return got, true
	}
	return memory.Source{}, false
}

// StartNewSourceSession 为当前/指定资料开启一个全新的学习会话并清空主画布。
func (s *AppState) StartNewSourceSession(sourceID string) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		sourceID = s.SelectedSourceID
	}
	if sourceID == "" {
		s.ErrorBanner = "资料 ID 不能为空"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.saveCurrentSessionMessages()
	if s.activeActivityBelongsToCurrentSession() && s.ActiveActivity != nil &&
		(s.ActiveActivity.Lifecycle == memory.LifecyclePlanning || s.ActiveActivity.Lifecycle == memory.LifecycleActive) {
		if item, ok := s.currentTutorItem(); ok && item.DraftText != s.AnswerInput {
			s.SaveActiveItemDraft(s.AnswerInput)
		}
	}
	if sourceID != s.SelectedSourceID {
		src, ok := s.resolveSource(sourceID)
		if !ok {
			s.ErrorBanner = "未找到资料：" + sourceID
			return
		}
		s.loadSourceIntoState(src, true)
	}
	sess, err := s.harness.StartStudySession(sourceID, "")
	if err != nil {
		s.ErrorBanner = "创建学习会话失败：" + err.Error()
		return
	}
	sc := sess
	s.ActiveSession = &sc
	s.clearTutorActivityInternal(false)
	s.LatestExamDebrief = nil
	s.PendingExamPlan = nil
	s.PendingExamActivityID = ""
	s.SourceShieldUnlockedItemID = ""
	s.bumpTutorEpoch()
	s.SourceSessions = s.listStudySessionsForSource(sourceID)
	if s.sessionMessages == nil {
		s.sessionMessages = map[string][]ChatMessage{}
	}
	s.sessionMessages[sc.ID] = nil
	s.Messages = nil
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	s.CurrentHintLevel = 0
	s.StreamingText = ""
	s.AnswerInput = ""
	s.ActiveTab = TabWorkbench
	s.ErrorBanner = ""
	s.FreeAskQuestion, s.FreeAskExcerpt = "", ""
	wbComposerMode = "auto"
	s.StatusBanner = "已开启新对话"
	s.rebuildCourseMemory()
	s.refreshRecommendationInternal("")
}

// SelectSession 切换到指定历史学习会话并还原其对话与评分键。
func (s *AppState) SelectSession(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		s.ErrorBanner = "会话 ID 不能为空"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.saveCurrentSessionMessages()
	if s.activeActivityBelongsToCurrentSession() && s.ActiveActivity != nil &&
		(s.ActiveActivity.Lifecycle == memory.LifecyclePlanning || s.ActiveActivity.Lifecycle == memory.LifecycleActive) {
		if item, ok := s.currentTutorItem(); ok && item.DraftText != s.AnswerInput {
			s.SaveActiveItemDraft(s.AnswerInput)
		}
	}
	var target memory.Session
	found := false
	for _, sess := range s.SourceSessions {
		if sess.ID == sessionID {
			target, found = sess, true
			break
		}
	}
	if !found {
		got, err := s.harness.Store().GetSession(sessionID)
		if err != nil {
			s.ErrorBanner = "未找到会话：" + sessionID
			return
		}
		target, found = got, true
	}
	if target.SourceID != s.SelectedSourceID {
		src, ok := s.resolveSource(target.SourceID)
		if !ok {
			s.ErrorBanner = "未找到资料：" + target.SourceID
			return
		}
		s.loadSourceIntoState(src, true)
	}
	sc := target
	s.ActiveSession = &sc
	s.clearTutorActivityInternal(false)
	s.LatestExamDebrief = nil
	s.PendingExamPlan = nil
	s.PendingExamActivityID = ""
	s.SourceShieldUnlockedItemID = ""
	s.bumpTutorEpoch()
	s.SourceSessions = s.listStudySessionsForSource(sc.SourceID)
	var legacy restoredLegacySessionState
	s.Messages, legacy = s.restoreSessionMessages(sc.ID)
	s.applyRestoredLegacyStateInternal(legacy)
	s.StreamingText = ""
	s.AnswerInput = ""
	s.ActiveTab = TabWorkbench
	s.ErrorBanner = ""
	s.StatusBanner = "已切换至历史对话"
	s.RefreshTutorStateInternal()
	s.resumeStudy()
}

// SelectKP 选中考点；若当前会话存在同考点活跃传统题则保留/还原其状态，否则清零提示与补答状态，并滚动到对应原文切片。
func (s *AppState) SelectKP(kpID string) {
	kpID = strings.TrimSpace(kpID)
	if kpID == "" {
		s.ErrorBanner = "知识点 ID 不能为空"
		return
	}
	kp, ok := findKP(s.KnowledgePoints, kpID)
	if !ok && s.harness != nil {
		if got, err := s.harness.Store().GetKnowledgePoint(kpID); err == nil {
			if got.SourceID != s.SelectedSourceID {
				s.selectSourceInternal(got.SourceID, true)
				kp, ok = findKP(s.KnowledgePoints, kpID)
			}
			if !ok {
				kp, ok = got, true
			}
		}
	}
	if !ok {
		s.ErrorBanner = "未找到知识点：" + kpID
		return
	}
	s.ErrorBanner = ""
	s.SelectedKPID = kpID
	if s.harness != nil && s.ActiveSession != nil && strings.TrimSpace(s.ActiveSession.ID) != "" {
		legacy := s.legacySessionStateFromStore(s.ActiveSession.ID)
		if legacy.HasActiveLegacy && legacy.KPID == kpID {
			s.applyRestoredLegacyStateInternal(legacy)
		} else {
			s.CurrentHintLevel = 0
			s.PendingRetry = false
			s.RetryPassedSeqs = nil
			s.ActiveCheckItems = nil
			s.ActiveLegacyKPID = ""
		}
	} else if kpID == strings.TrimSpace(s.ActiveLegacyKPID) {
		// 纯内存场景下重点击当前活跃传统题考点，保留原题绑定与提示等级。
	} else {
		s.CurrentHintLevel = 0
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
	}
	s.scrollToChunk(kp.ChunkID)
	if s.PDFFileAvailable {
		s.JumpPDFPage(s.pdfPageForKP(kp))
	}
	s.choosePointTarget(kp)
	s.StatusBanner = "已选择考点：" + kp.Title
}

type legacyOpContext struct {
	SessionID string
	SourceID  string
	KPID      string
	Epoch     uint64
}

func (s *AppState) captureLegacyOpContext(kpID, sourceID string) legacyOpContext {
	opCtx := legacyOpContext{
		KPID:     strings.TrimSpace(kpID),
		SourceID: strings.TrimSpace(sourceID),
		Epoch:    s.tutorEpoch,
	}
	if s.ActiveSession != nil {
		opCtx.SessionID = strings.TrimSpace(s.ActiveSession.ID)
	}
	return opCtx
}

func (s *AppState) matchesLegacyOpContext(opCtx legacyOpContext, resolvedSessionID string) bool {
	if s.tutorEpoch != opCtx.Epoch {
		return false
	}
	if opCtx.SourceID != "" && strings.TrimSpace(s.SelectedSourceID) != opCtx.SourceID {
		return false
	}
	targetSessionID := strings.TrimSpace(resolvedSessionID)
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(opCtx.SessionID)
	}
	currentSessionID := ""
	if s.ActiveSession != nil {
		currentSessionID = strings.TrimSpace(s.ActiveSession.ID)
	}
	if targetSessionID != "" {
		return currentSessionID == targetSessionID
	}
	return currentSessionID == ""
}

func (s *AppState) invalidateStaleLegacyOpResult(sessionID, sourceID string, traces []engine.Trace) {
	trimmedSession := strings.TrimSpace(sessionID)
	trimmedSource := strings.TrimSpace(sourceID)
	sameSource := trimmedSource == "" || strings.TrimSpace(s.SelectedSourceID) == trimmedSource
	activeSessionMatch := trimmedSession != "" && s.ActiveSession != nil &&
		strings.TrimSpace(s.ActiveSession.ID) == trimmedSession && sameSource
	if activeSessionMatch {
		msgs, legacy, ok := s.loadSessionMessagesFromStoreChecked(trimmedSession)
		if ok {
			if s.sessionMessages != nil && sessionID != trimmedSession {
				delete(s.sessionMessages, sessionID)
			}
			s.Messages = msgs
			if s.sessionMessages == nil {
				s.sessionMessages = map[string][]ChatMessage{}
			}
			s.sessionMessages[trimmedSession] = append([]ChatMessage(nil), msgs...)
			s.StreamingText = ""
			hasActiveTutor := s.ActiveActivity != nil &&
				(s.ActiveActivity.Lifecycle == memory.LifecyclePlanning ||
					s.ActiveActivity.Lifecycle == memory.LifecycleActive ||
					s.ActiveActivity.Lifecycle == memory.LifecycleSubmitted)
			if !hasActiveTutor {
				if legacy.HasActiveLegacy && s.ActiveActivity != nil {
					s.clearTutorActivityInternal(false)
					s.LatestExamDebrief = nil
					s.SourceShieldUnlockedItemID = ""
				}
				s.applyRestoredLegacyStateInternal(legacy)
			}
		}
	} else if s.sessionMessages != nil && sessionID != "" {
		delete(s.sessionMessages, sessionID)
		if trimmedSession != "" && trimmedSession != sessionID {
			delete(s.sessionMessages, trimmedSession)
		}
	}
	if trimmedSource == "" || strings.TrimSpace(s.SelectedSourceID) != trimmedSource {
		return
	}
	selectedKPID := s.SelectedKPID
	s.Traces = traces
	s.reloadKPsForSourceInternal(trimmedSource)
	s.SelectedKPID = selectedKPID
	s.refreshWeaknessesInternal()
}

func (s *AppState) ensureSessionInWorker(h *engine.Harness, sessionID, sourceID, title string, opCtx legacyOpContext) (string, bool) {
	if strings.TrimSpace(sessionID) != "" {
		return sessionID, true
	}
	sess, err := h.StartStudySession(sourceID, title)
	if err != nil {
		s.postLegacyFail(opCtx, "", "创建学习会话失败", err)
		return "", false
	}
	sc := sess
	s.postUI(func() {
		if s.tutorEpoch == opCtx.Epoch {
			s.ActiveSession = &sc
		}
	})
	return sess.ID, true
}

func isActiveAfterSubmitExam(activity memory.Activity) bool {
	return isExamActivity(activity) &&
		activity.RevealPolicy == memory.RevealAfterSubmit &&
		activity.Lifecycle == memory.LifecycleActive
}

// AskQuestionAsync 流式生成考察题并归档到对话记录。
func (s *AppState) AskQuestionAsync() {
	if s.IsAfterSubmitExamActive() {
		s.ErrorBanner = "当前整卷尚未交卷，请先完成并点击「交卷讲评」，或点「新对话」另开学习会话。"
		return
	}
	kp, ok := s.SelectedKP()
	kpID := s.SelectedKPID
	if !ok && kpID == "" {
		s.ErrorBanner = "请先选择一个知识点"
		return
	}
	sourceID := kp.SourceID
	title := kp.Title
	if sourceID == "" {
		if src, ok := s.SelectedSource(); ok {
			sourceID = src.ID
		}
	}
	sid := ""
	if s.ActiveSession != nil {
		sid = s.ActiveSession.ID
	}
	if s.harness != nil && sid != "" {
		activities, listErr := s.harness.ListActivities(memory.ActivityFilter{SessionID: sid})
		if listErr != nil {
			s.ErrorBanner = "读取当前学习活动失败：" + listErr.Error()
			return
		}
		for _, activity := range activities {
			if isActiveAfterSubmitExam(activity) {
				s.ErrorBanner = "当前整卷尚未交卷，请先完成并点击「交卷讲评」，或点「新对话」另开学习会话。"
				return
			}
		}
		for _, activity := range activities {
			if activity.Lifecycle != memory.LifecyclePlanning && activity.Lifecycle != memory.LifecycleActive {
				continue
			}
			if err := s.harness.Store().UpdateActivityState(memory.Activity{
				ID:        activity.ID,
				Lifecycle: memory.LifecycleClosed,
			}); err != nil {
				s.ErrorBanner = "关闭当前学习活动失败：" + err.Error()
				return
			}
		}
	}
	if s.ActiveActivity != nil {
		if s.harness != nil &&
			!isActiveAfterSubmitExam(*s.ActiveActivity) &&
			(s.ActiveActivity.Lifecycle == memory.LifecyclePlanning || s.ActiveActivity.Lifecycle == memory.LifecycleActive) {
			if err := s.harness.Store().UpdateActivityState(memory.Activity{
				ID:        s.ActiveActivity.ID,
				Lifecycle: memory.LifecycleClosed,
			}); err != nil {
				s.ErrorBanner = "关闭当前学习活动失败：" + err.Error()
				return
			}
		}
		s.clearTutorActivityInternal(false)
		s.LatestExamDebrief = nil
		s.SourceShieldUnlockedItemID = ""
		s.bumpTutorEpoch()
	}
	s.PendingExamPlan = nil
	s.PendingExamActivityID = ""
	s.StreamingText = ""
	s.AnswerInput = ""
	s.CurrentHintLevel = 0
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	opCtx := s.captureLegacyOpContext(kpID, sourceID)
	s.launchOp("正在生成考察题…", func(h *engine.Harness, ctx context.Context) {
		sessionID, ok := s.ensureSessionInWorker(h, sid, sourceID, title, opCtx)
		if !ok {
			return
		}
		res, err := h.AskQuestion(ctx, pedagogy.AskQuestionRequest{
			SessionID: sessionID,
			KPID:      kpID,
			OnChunk: func(chunk llm.StreamChunk) error {
				if chunk.Delta != "" {
					delta := chunk.Delta
					s.postUI(func() {
						if !s.matchesLegacyOpContext(opCtx, sessionID) {
							return
						}
						s.StreamingText += delta
					})
				}
				return nil
			},
		})
		if err != nil {
			s.postLegacyFail(opCtx, sessionID, "生成考察题失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesLegacyOpContext(opCtx, sessionID) {
				s.invalidateStaleLegacyOpResult(sessionID, sourceID, traces)
				return
			}
			s.StreamingText = ""
			s.ActiveCheckItems = append([]pedagogy.QuestionCheckItem(nil), res.CheckItems...)
			wbComposerMode = "auto"
			s.ActiveLegacyKPID = kpID
			s.SelectedKPID = kpID
			s.PendingRetry = false
			s.RetryPassedSeqs = nil
			s.CurrentHintLevel = 0
			s.Messages = append(s.Messages, s.newMessage("tutor", "考察题", res.Question, "出题"))
			s.Traces = traces
			s.StatusBanner = "已生成考察题，请先独立作答。"
		})
	})
}

func guardBadge(action guardrail.Action) string {
	switch action {
	case guardrail.ActionRewritten:
		return "护栏已重写（rewritten）"
	case guardrail.ActionFallback:
		return "护栏兜底（fallback）"
	case guardrail.ActionPass:
		return "护栏通过（pass）"
	default:
		return "护栏（" + string(action) + "）"
	}
}

// RequestHintAsync 请求分级提示并展示护栏动作徽章。
func (s *AppState) RequestHintAsync(level int) {
	if strings.TrimSpace(s.ActiveLegacyKPID) != "" {
		s.SelectedKPID = strings.TrimSpace(s.ActiveLegacyKPID)
	}
	kp, ok := s.SelectedKP()
	kpID := s.SelectedKPID
	if !ok && kpID == "" {
		s.ErrorBanner = "请先选择一个知识点"
		return
	}
	lvl := pedagogy.ClampHintLevel(level)
	attempt := strings.TrimSpace(s.AnswerInput)
	sourceID := kp.SourceID
	title := kp.Title
	if sourceID == "" {
		if src, ok := s.SelectedSource(); ok {
			sourceID = src.ID
		}
	}
	sid := ""
	if s.ActiveSession != nil {
		sid = s.ActiveSession.ID
	}
	history := s.buildContextHistory()
	opCtx := s.captureLegacyOpContext(kpID, sourceID)
	s.launchOp(fmt.Sprintf("正在生成 L%d 提示…", lvl), func(h *engine.Harness, ctx context.Context) {
		sessionID, ok := s.ensureSessionInWorker(h, sid, sourceID, title, opCtx)
		if !ok {
			return
		}
		res, err := h.RequestHint(ctx, pedagogy.HintRequest{
			SessionID:      sessionID,
			KPID:           kpID,
			Level:          lvl,
			LearnerAttempt: attempt,
			History:        history,
		})
		if err != nil {
			s.postLegacyFail(opCtx, sessionID, "生成提示失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesLegacyOpContext(opCtx, sessionID) {
				s.invalidateStaleLegacyOpResult(sessionID, sourceID, traces)
				return
			}
			if lvl > s.CurrentHintLevel {
				s.CurrentHintLevel = lvl
			}
			s.Messages = append(s.Messages, s.newMessage(
				"hint", fmt.Sprintf("L%d 提示", res.Level), res.Content, guardBadge(res.Action)))
			s.Traces = traces
			s.StatusBanner = fmt.Sprintf("已给出 L%d 提示（护栏：%s）", res.Level, res.Action)
		})
	})
}

func (s *AppState) statusLabelInternal(status memory.MasteryStatus) string {
	switch status {
	case memory.StatusUntested:
		return "未测试"
	case memory.StatusWeakness:
		return "盲区"
	case memory.StatusMastered:
		return "已掌握"
	case memory.StatusManualMastered:
		return "人工掌握"
	case memory.StatusManualWeakness:
		return "人工盲区"
	default:
		return string(status)
	}
}

const maxContextHistoryTurns = 12

// buildContextHistory 在主线程快照对话区最近的历史轮次，供评分、提示与自由追问使用。
func (s *AppState) buildContextHistory() []hctx.Turn {
	turns := make([]hctx.Turn, 0, maxContextHistoryTurns)
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.SkipHistory || m.Study != nil {
			continue
		}
		body := strings.TrimSpace(m.Body)
		if body == "" {
			continue
		}
		switch m.Role {
		case "tutor", "hint":
			turns = append(turns, hctx.Turn{Role: llm.RoleAssistant, Content: body})
		case "user":
			turns = append(turns, hctx.Turn{Role: llm.RoleUser, Content: body})
		}
	}
	if len(turns) > maxContextHistoryTurns {
		turns = turns[len(turns)-maxContextHistoryTurns:]
	}
	return turns
}

// latestActiveQuestion 返回当前会话最近一条尚未通过/放弃的考察题正文，用于自由追问防套题。
func (s *AppState) latestActiveQuestion() string {
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		switch m.Role {
		case "verdict":
			if m.Title == "参考解析" || m.Badge == "已放弃" || m.Badge == "已掌握" || m.Badge == "人工掌握" {
				return ""
			}
			if strings.Contains(m.Body, "已记入盲区清单，后续可一键复测拿「独立掌握」") {
				return ""
			}
			if m.Title == "评分结果" &&
				!strings.Contains(m.Body, "**得分**：") &&
				!strings.Contains(m.Body, "补答 1 次") {
				return ""
			}
		case "tutor":
			if m.Title == "考察题" || m.Title == "专项复测题" || m.Badge == "出题" || m.Badge == "复测" {
				return strings.TrimSpace(m.Body)
			}
		}
	}
	return ""
}

func (s *AppState) hasActiveLegacyQuestionInCurrentSession() bool {
	if s.harness != nil && s.ActiveSession != nil && strings.TrimSpace(s.ActiveSession.ID) != "" {
		return s.legacySessionStateFromStore(s.ActiveSession.ID).HasActiveLegacy
	}
	return len(s.ActiveCheckItems) > 0 || strings.TrimSpace(s.latestActiveQuestion()) != ""
}

func formatVerdictBody(res pedagogy.AnswerResult) string {
	var b strings.Builder
	feedback := strings.TrimSpace(res.Verdict.Feedback)
	if feedback != "" {
		b.WriteString(feedback)
		b.WriteString("\n\n")
	}
	hasAsk := false
	for _, item := range res.Verdict.ItemResults {
		if strings.TrimSpace(item.Ask) != "" {
			hasAsk = true
			break
		}
	}
	if hasAsk {
		for _, item := range res.Verdict.ItemResults {
			if item.NotAsked {
				continue
			}
			label := strings.TrimSpace(item.Ask)
			if label == "" {
				label = fmt.Sprintf("要点 %d", item.Seq)
			}
			switch {
			case item.Hit && strings.Contains(item.Evidence, "首轮已命中"):
				fmt.Fprintf(&b, "- ✅ %s（首轮已命中）\n", label)
			case item.Hit:
				fmt.Fprintf(&b, "- ✅ %s（已命中）\n", label)
			case item.Credit >= 0.4:
				fmt.Fprintf(&b, "- ◐ %s（部分命中，可再补全细节）\n", label)
			default:
				fmt.Fprintf(&b, "- ❌ %s（未完整答出）\n", label)
			}
		}
		b.WriteString("\n")
	}
	switch {
	case res.CanRetry:
		b.WriteString("你可以直接针对上方 ❌ 项补答 1 次（已 ✅ 项自动保留，无需重打），或点下方 L1–L3 提示。\n\n")
	case !res.CanRetry && res.Outcome.NewStatus == memory.StatusWeakness && res.Verdict.Passed:
		if res.Outcome.Reason == "passed_on_retry" {
			b.WriteString("补答已全对，已记入盲区清单，后续可一键复测拿「独立掌握」。\n\n")
		} else {
			b.WriteString("本次使用了提示，已记入盲区清单，后续可一键复测拿「独立掌握」。\n\n")
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		if res.Verdict.Passed {
			return "回答准确，已独立掌握。"
		}
		return "尚未完整命中要点，可在右侧「Harness 透视」查看明细。"
	}
	return out
}

func masteryStatusLabel(status memory.MasteryStatus) string {
	switch status {
	case memory.StatusUntested:
		return "未测试"
	case memory.StatusWeakness:
		return "盲区"
	case memory.StatusMastered:
		return "已掌握"
	case memory.StatusManualMastered:
		return "人工掌握"
	case memory.StatusManualWeakness:
		return "人工盲区"
	default:
		return string(status)
	}
}

// SubmitAnswerAsync 提交作答并执行客观评分与严格掌握状态机。
func (s *AppState) SubmitAnswerAsync() {
	if strings.TrimSpace(s.ActiveLegacyKPID) != "" {
		s.SelectedKPID = strings.TrimSpace(s.ActiveLegacyKPID)
	}
	kp, ok := s.SelectedKP()
	kpID := s.SelectedKPID
	if !ok && kpID == "" {
		s.ErrorBanner = "请先选择一个知识点"
		return
	}
	answer := strings.TrimSpace(s.AnswerInput)
	history := s.buildContextHistory()
	isRetry := s.PendingRetry
	passedSeqs := append([]int(nil), s.RetryPassedSeqs...)
	checkItems := append([]pedagogy.QuestionCheckItem(nil), s.ActiveCheckItems...)
	hintLevel := s.CurrentHintLevel
	sid := ""
	if s.ActiveSession != nil {
		sid = s.ActiveSession.ID
	}
	if s.harness != nil && strings.TrimSpace(sid) != "" {
		legacy := s.legacySessionStateFromStore(sid)
		if legacy.HasActiveLegacy && legacy.KPID != "" && legacy.KPID == kpID {
			hintLevel = legacy.HintLevel
			s.CurrentHintLevel = legacy.HintLevel
			if legacy.PendingRetry && (!isRetry || len(passedSeqs) == 0) {
				isRetry = true
				passedSeqs = append([]int(nil), legacy.RetryPassedSeqs...)
			}
			if len(checkItems) == 0 && len(legacy.CheckItems) > 0 {
				checkItems = append([]pedagogy.QuestionCheckItem(nil), legacy.CheckItems...)
			}
		}
	}
	if answer != "" {
		userTitle := "我的作答"
		if isRetry {
			userTitle = "补答"
		}
		s.Messages = append(s.Messages, s.newMessage("user", userTitle, answer, ""))
		s.AnswerInput = ""
	}
	sourceID := kp.SourceID
	title := kp.Title
	if sourceID == "" {
		if src, ok := s.SelectedSource(); ok {
			sourceID = src.ID
		}
	}
	opCtx := s.captureLegacyOpContext(kpID, sourceID)
	s.launchOp("正在客观评分…", func(h *engine.Harness, ctx context.Context) {
		sessionID, ok := s.ensureSessionInWorker(h, sid, sourceID, title, opCtx)
		if !ok {
			return
		}
		res, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
			SessionID:     sessionID,
			KPID:          kpID,
			Answer:        answer,
			HintLevelUsed: hintLevel,
			History:       history,
			CheckItems:    checkItems,
			IsRetry:       isRetry,
			PassedSeqs:    passedSeqs,
		})
		if err != nil {
			s.postLegacyFail(opCtx, sessionID, "提交评分失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesLegacyOpContext(opCtx, sessionID) {
				s.invalidateStaleLegacyOpResult(sessionID, sourceID, traces)
				return
			}
			s.AnswerInput = ""
			s.PendingRetry = res.CanRetry
			if res.CanRetry {
				s.RetryPassedSeqs = append([]int(nil), res.PassedSeqs...)
			} else {
				s.RetryPassedSeqs = nil
				s.ActiveCheckItems = nil
				s.ActiveLegacyKPID = ""
				s.CurrentHintLevel = 0
			}
			body := formatVerdictBody(res)
			s.Messages = append(s.Messages, s.newMessage(
				"verdict", "评分结果", body, masteryStatusLabel(res.Outcome.NewStatus)))
			s.Traces = traces
			s.reloadKPsForSourceInternal(sourceID)
			s.refreshWeaknessesInternal()
			switch {
			case res.Outcome.Reason == "passed_on_retry":
				s.StatusBanner = "补答通过：已记入盲区清单，待后续复测拿独立掌握。"
			case res.Outcome.NewStatus == memory.StatusMastered || res.Outcome.NewStatus == memory.StatusManualMastered:
				s.StatusBanner = "评分通过：已独立掌握。"
			case res.CanRetry:
				s.StatusBanner = "评分完成：可针对 ❌ 项补答 1 次（已 ✅ 项自动保留）。"
			case res.Outcome.RecordWeakness:
				s.StatusBanner = "评分完成：已记入盲区（" + res.Outcome.Reason + "）。"
			default:
				s.StatusBanner = "评分完成。"
			}
		})
	})
}

// GiveUpAsync 放弃当前考点并生成参考解析，同时记入盲区。
func (s *AppState) GiveUpAsync() {
	if strings.TrimSpace(s.ActiveLegacyKPID) != "" {
		s.SelectedKPID = strings.TrimSpace(s.ActiveLegacyKPID)
	}
	kp, ok := s.SelectedKP()
	kpID := s.SelectedKPID
	if !ok && kpID == "" {
		s.ErrorBanner = "请先选择一个知识点"
		return
	}
	sourceID := kp.SourceID
	title := kp.Title
	if sourceID == "" {
		if src, ok := s.SelectedSource(); ok {
			sourceID = src.ID
		}
	}
	sid := ""
	if s.ActiveSession != nil {
		sid = s.ActiveSession.ID
	}
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	s.CurrentHintLevel = 0
	opCtx := s.captureLegacyOpContext(kpID, sourceID)
	s.launchOp("正在生成参考解析…", func(h *engine.Harness, ctx context.Context) {
		sessionID, ok := s.ensureSessionInWorker(h, sid, sourceID, title, opCtx)
		if !ok {
			return
		}
		res, err := h.GiveUp(ctx, sessionID, kpID)
		if err != nil {
			s.postLegacyFail(opCtx, sessionID, "放弃并生成解析失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesLegacyOpContext(opCtx, sessionID) {
				s.invalidateStaleLegacyOpResult(sessionID, sourceID, traces)
				return
			}
			s.AnswerInput = ""
			s.Messages = append(s.Messages, s.newMessage("verdict", "参考解析", res.Explanation, "已放弃"))
			s.Traces = traces
			s.reloadKPsForSourceInternal(sourceID)
			s.refreshWeaknessesInternal()
			s.StatusBanner = "已放弃并记入盲区。"
		})
	})
}

// FreeAskAsync 对原文选中片段（可选）进行自由追问，支持无片段直接提问与联网查证。
func (s *AppState) FreeAskAsync() {
	if s.activeChat != nil || s.harness == nil {
		return
	}
	question := strings.TrimSpace(s.FreeAskQuestion)
	if question == "" {
		s.ErrorBanner = "请输入自由追问问题"
		return
	}
	excerpt := strings.TrimSpace(s.SelectedEditorText())
	if excerpt == "" {
		excerpt = strings.TrimSpace(s.FreeAskExcerpt)
	}
	sourceID := s.SelectedSourceID
	// Establish the local session before the first interruptible request.
	// A quick interruption must reuse it instead of creating a second one.
	if sourceID != "" && (s.ActiveSession == nil || s.ActiveSession.ID == "") {
		session, err := s.harness.StartStudySession(sourceID, "自由追问")
		if err != nil {
			s.ErrorBanner = "创建学习会话失败：" + err.Error()
			return
		}
		s.ActiveSession = &session
	}
	chatReq := &chatRequest{snap: s.captureTutorContext()}
	s.FreeAskExcerpt = excerpt
	history := s.buildContextHistory()
	query, unavailable := s.searchPlan(question)
	activeQ := s.latestActiveQuestion()
	s.Messages = append(s.Messages, s.newMessage("user", "自由追问", question, ""))
	userIdx := len(s.Messages) - 1
	s.FreeAskQuestion = ""
	s.StreamingText = ""
	s.launchChatOp("正在回答…", chatReq, func(h *engine.Harness, ctx context.Context) {
		res, err := h.FreeAsk(ctx, pedagogy.FreeAskRequest{
			SessionID:       chatReq.snap.SessionID,
			SourceID:        sourceID,
			Excerpt:         excerpt,
			Question:        question,
			History:         history,
			EnableWebSearch: query != "", SearchQuery: query, SearchUnavailable: unavailable,
			ActiveQuestion: activeQ,
			OnChunk:        s.studyStream(ctx, chatReq),
		})
		if ctx.Err() != nil {
			s.postChatFinish(chatReq, nil)
			return
		}
		if err != nil {
			s.postChatFinish(chatReq, func() {
				if s.FreeAskQuestion == "" {
					s.FreeAskQuestion = question
				}
				msg := "自由追问失败：" + err.Error()
				s.ErrorBanner = msg
				s.Messages = append(s.Messages, s.newMessage("error", "操作失败", msg, "错误"))
			})
			return
		}
		traces := h.RecentTraces(50)
		s.postChatFinish(chatReq, func() {
			s.StreamingText = ""
			body := formatFreeAskBody(res.Reply, res.Citations, res.OffTopic)
			badge := ""
			if res.OffTopic {
				badge = "偏题提示"
			}
			if res.OffTopic && userIdx >= 0 && userIdx < len(s.Messages) {
				s.Messages[userIdx].SkipHistory = true
			}
			s.Messages = append(s.Messages, s.newMessage("tutor", "自由追问", body, badge))
			if res.OffTopic {
				s.Messages[len(s.Messages)-1].SkipHistory = true
			}
			s.Traces = traces
			s.saveCurrentSessionMessages()
			switch {
			case res.OffTopic:
				s.StatusBanner = "已返回自由追问引导（偏题提示，未计入学习上下文）。"
			case len(res.Citations) > 0:
				s.StatusBanner = "已返回自由追问引导（已联网查证）。"
			default:
				s.StatusBanner = "已返回自由追问引导。"
			}
		})
	})
}

// SaveFreeAskWeaknessAsync 将自由追问发现一键收进盲区。
func (s *AppState) SaveFreeAskWeaknessAsync() {
	excerpt := strings.TrimSpace(s.SelectedEditorText())
	if excerpt == "" {
		excerpt = strings.TrimSpace(s.FreeAskExcerpt)
	}
	question := strings.TrimSpace(s.FreeAskQuestion)
	if excerpt == "" && question == "" {
		s.ErrorBanner = "没有可收进盲区的追问内容"
		return
	}
	title := question
	if title == "" {
		title = excerpt
	}
	if r := []rune(title); len(r) > 24 {
		title = string(r[:24]) + "…"
	}
	sourceID := s.SelectedSourceID
	subject := ""
	if src, ok := s.SelectedSource(); ok {
		subject = src.Subject
	}
	sid := ""
	if s.ActiveSession != nil {
		sid = s.ActiveSession.ID
	}
	opEpoch := s.tutorEpoch
	s.launchOp("正在收进盲区…", func(h *engine.Harness, ctx context.Context) {
		sessionID := sid
		if sessionID == "" && sourceID != "" {
			var ok bool
			sessionID, ok = s.ensureSessionInWorker(h, "", sourceID, "自由追问", legacyOpContext{SourceID: sourceID, Epoch: opEpoch})
			if !ok {
				return
			}
		}
		res, err := h.SaveFreeAskWeakness(ctx, pedagogy.SaveFreeAskWeaknessRequest{
			SessionID: sessionID,
			SourceID:  sourceID,
			Subject:   subject,
			Title:     title,
			Excerpt:   excerpt,
			Note:      question,
		})
		if err != nil {
			s.postFail("收进盲区失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			s.Messages = append(s.Messages, s.newMessage("system", "已收进盲区",
				fmt.Sprintf("已将「%s」收进盲区。", res.Weakness.Title), "盲区"))
			s.Traces = traces
			s.reloadKPsForSourceInternal(sourceID)
			s.refreshWeaknessesInternal()
			s.FreeAskQuestion = ""
			s.FreeAskExcerpt = ""
			s.StatusBanner = "已收进盲区：" + res.Weakness.Title
		})
	})
}

// ToggleKPEnabled 启用或停用指定知识点。
func (s *AppState) ToggleKPEnabled(kpID string, enabled bool) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	kpID = strings.TrimSpace(kpID)
	if kpID == "" {
		kpID = s.SelectedKPID
	}
	if kpID == "" {
		s.ErrorBanner = "知识点 ID 不能为空"
		return
	}
	if err := s.harness.ToggleKnowledgePointEnabled(kpID, enabled); err != nil {
		s.ErrorBanner = "切换考点启用状态失败：" + err.Error()
		return
	}
	s.reloadKPsForSourceInternal(s.SelectedSourceID)
	s.ErrorBanner = ""
	if enabled {
		s.StatusBanner = "已启用该考点。"
	} else {
		s.StatusBanner = "已停用该考点。"
	}
}

// AddManualKP 在当前资料下手动新增一个考点。
func (s *AppState) AddManualKP(title, summary, locator string) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	src, ok := s.SelectedSource()
	if !ok {
		s.ErrorBanner = "请先导入并选择一份资料"
		return
	}
	kp, err := s.harness.AddManualKnowledgePoint(src.ID, src.Subject, title, summary, locator)
	if err != nil {
		s.ErrorBanner = "新增考点失败：" + err.Error()
		return
	}
	s.reloadKPsForSourceInternal(src.ID)
	s.SelectedKPID = kp.ID
	if strings.TrimSpace(s.ActiveLegacyKPID) == "" {
		s.CurrentHintLevel = 0
	}
	s.ShowAddKP = false
	s.NewKPTitle = ""
	s.NewKPSummary = ""
	s.NewKPLocator = ""
	s.ErrorBanner = ""
	s.StatusBanner = "已新增考点：" + kp.Title
}

// ManualOverrideKP 人工改判考点掌握状态并留痕。
func (s *AppState) ManualOverrideKP(kpID string, status memory.MasteryStatus, reason string) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	kpID = strings.TrimSpace(kpID)
	if kpID == "" {
		kpID = s.SelectedKPID
	}
	if kpID == "" {
		s.ErrorBanner = "知识点 ID 不能为空"
		return
	}
	if err := s.harness.ManualSetStatus(s.ctx, kpID, status, reason); err != nil {
		s.ErrorBanner = "人工改判失败：" + err.Error()
		return
	}
	s.reloadKPsForSourceInternal(s.SelectedSourceID)
	s.refreshWeaknessesInternal()
	s.refreshTracesInternal()
	s.ShowManualModal = false
	s.ManualReason = ""
	s.ErrorBanner = ""
	s.StatusBanner = "已人工改判为：" + s.StatusLabel(status)
}

// ToggleDarkMode 翻转深/浅色主题并立即落盘，保证重启后保留用户选择。
func (s *AppState) ToggleDarkMode() {
	s.Cfg.DarkMode = !s.Cfg.DarkMode
	s.saveConfig()
}

// closePDFWebViewSafely 销毁当前内嵌 PDF WebView（若存在），并吞掉平台销毁异常。
func (s *AppState) closePDFWebViewSafely() {
	if s.PDFWebView == nil {
		return
	}
	wv := s.PDFWebView
	s.PDFWebView = nil
	func() {
		defer func() { _ = recover() }()
		if !wv.IsDestroyed() {
			wv.Destroy()
		}
	}()
}

// DeleteSource 删除指定资料并清理工作台、会话缓存与列表状态。
func (s *AppState) DeleteSource(sourceID string) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		s.ErrorBanner = "资料 ID 不能为空"
		return
	}
	wasSelected := sourceID == s.SelectedSourceID
	if wasSelected {
		s.closePDFWebViewSafely()
		s.PDFFileAvailable = false
	}
	// 清理该资料下所有学习会话的内存消息缓存。
	sessionIDs := map[string]bool{}
	for _, sess := range s.SourceSessions {
		if sess.SourceID == sourceID {
			sessionIDs[sess.ID] = true
		}
	}
	if all, err := s.harness.ListSessions(""); err == nil {
		for _, sess := range all {
			if sess.SourceID == sourceID {
				sessionIDs[sess.ID] = true
			}
		}
	}
	delete(s.sourceImages, sourceID)
	delete(s.sourceImageInfos, sourceID)

	if err := s.harness.DeleteSource(sourceID); err != nil {
		s.ErrorBanner = "删除资料失败：" + err.Error()
		return
	}
	if sources, err := s.harness.ListSources(""); err == nil {
		s.Sources = sources
	} else {
		s.ErrorBanner = "读取资料列表失败：" + err.Error()
	}
	if wasSelected {
		if len(s.Sources) > 0 {
			s.selectSourceInternal(s.Sources[0].ID, true)
		} else {
			s.SelectedSourceID = ""
			s.SelectedKPID = ""
			s.Chunks = nil
			s.KnowledgePoints = nil
			s.Messages = nil
			s.ActiveCheckItems = nil
			s.ActiveLegacyKPID = ""
			s.SourceSessions = nil
			s.ActiveSession = nil
			s.PDFFileAvailable = false
			s.PDFWebView = nil
			s.PDFPage = 1
			s.SourceImage = nil
			s.SourceImageInfo = ""
			s.CurrentHintLevel = 0
			s.PendingRetry = false
			s.RetryPassedSeqs = nil
			s.StreamingText = ""
			s.AnswerInput = ""
			s.FreeAskExcerpt = ""
			s.FreeAskQuestion = ""
			s.chunkLines = map[string]int{}
			s.SourceEditor = &editor.State{Buffer: editor.NewBuffer(""), ReadOnly: true, SoftWrap: true}
		}
	}
	// 切换资料后再次清理已删除资料的会话缓存，避免被 saveCurrentSessionMessages 回写。
	for id := range sessionIDs {
		delete(s.sessionMessages, id)
	}
	s.refreshWeaknessesInternal()
	s.searchQuickRefInternal()
	s.ErrorBanner = ""
	s.StatusBanner = "已删除资料"
	s.rebuildCourseMemory()
	if s.ActiveTab == tabLibrary || s.ActiveTab == tabReview {
		s.loadDesk()
	}
}

// DeleteKnowledgePoint 删除指定考点并刷新当前资料的考点列表与相关状态。
func (s *AppState) DeleteKnowledgePoint(kpID string) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	kpID = strings.TrimSpace(kpID)
	if kpID == "" {
		s.ErrorBanner = "知识点 ID 不能为空"
		return
	}
	wasSelected := kpID == s.SelectedKPID
	if err := s.harness.DeleteKnowledgePoint(kpID); err != nil {
		s.ErrorBanner = "删除考点失败：" + err.Error()
		return
	}
	if wasSelected {
		s.SelectedKPID = ""
	}
	s.reloadKPsForSourceInternal(s.SelectedSourceID)
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	if kp, ok := findKP(s.KnowledgePoints, s.SelectedKPID); ok {
		s.scrollToChunk(kp.ChunkID)
	}
	s.refreshWeaknessesInternal()
	s.searchQuickRefInternal()
	s.ErrorBanner = ""
	s.StatusBanner = "已删除考点"
}

// ---------- 盲区中心 ----------

// RefreshWeaknesses 按当前学科与是否显示已解决过滤刷新盲区列表。
func (s *AppState) RefreshWeaknesses() {
	s.refreshWeaknessesInternal()
}

// StartWeaknessRetestAsync 为指定盲区单开专项复测并自动出题。
func (s *AppState) StartWeaknessRetestAsync(weaknessID string) {
	s.startWeaknessRetestAsync(weaknessID)
}

// ---------- 速查中心 ----------

// SearchQuickRef 按关键词与学科检索速查卡。
func (s *AppState) SearchQuickRef() {
	s.searchQuickRefInternal()
}

// ExportSelectedQuickRef 将选中的速查卡导出为 Markdown 到本地笔记目录。
func (s *AppState) ExportSelectedQuickRef() {
	card, ok := s.SelectedCard()
	if !ok {
		s.ErrorBanner = "请先选择一张速查卡"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	notesDir := strings.TrimSpace(s.Cfg.NotesDir)
	if notesDir == "" {
		s.ErrorBanner = "未配置本地笔记目录"
		return
	}
	path, err := s.harness.Store().ExportQuickRefDoc(notesDir, card)
	if err != nil {
		s.ErrorBanner = "导出速查卡失败：" + err.Error()
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已导出速查卡：" + path
}

// ---------- 插件与自定义规则包 ----------

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func uniquePackID(base string, existing map[string]bool) string {
	if strings.TrimSpace(base) == "" {
		base = "custom"
	}
	id := base
	for i := 2; existing[id]; i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	return id
}

// SelectRulePack 切换当前生效规则包并重建 Harness。
func (s *AppState) SelectRulePack(packID string) {
	packID = strings.TrimSpace(packID)
	var found plugin.RulePack
	ok := false
	for _, p := range s.AllPacks {
		if p.ID == packID {
			found, ok = p, true
			break
		}
	}
	if !ok {
		if p, exists := plugin.FindBuiltinPack(packID); exists {
			found, ok = p, true
		}
	}
	if !ok {
		s.ErrorBanner = "未找到规则包：" + packID
		return
	}
	s.Cfg.ActivePackID = found.ID
	s.Cfg.EnableSemanticCheck = found.EnableSemanticCheck
	s.Cfg.GuardPresetOverride = ""
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已切换规则包：" + found.Name
}

// SetLayer2Semantic 开关第二层语义防剧透复查。
func (s *AppState) SetLayer2Semantic(enabled bool) {
	s.Cfg.EnableSemanticCheck = enabled
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	if enabled {
		s.StatusBanner = "已开启第二层语义防剧透复查。"
	} else {
		s.StatusBanner = "已关闭第二层语义防剧透复查。"
	}
}

// SetGuardPresetOverride 覆盖护栏松紧档位（空字符串表示恢复规则包默认）。
func (s *AppState) SetGuardPresetOverride(preset string) {
	preset = strings.TrimSpace(preset)
	if !validPresetOverride(preset) {
		s.ErrorBanner = "护栏档位仅支持 strict/balanced/relaxed 或留空"
		return
	}
	s.Cfg.GuardPresetOverride = preset
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	if preset == "" {
		s.StatusBanner = "已恢复规则包默认护栏档位。"
	} else {
		s.StatusBanner = "已应用护栏档位覆盖：" + preset
	}
}

// SaveCustomRulePack 将表单中的自定义规则包保存到配置并启用。
func (s *AppState) SaveCustomRulePack() {
	name := strings.TrimSpace(s.CustomPackName)
	desc := strings.TrimSpace(s.CustomPackDesc)
	presetRaw := strings.TrimSpace(s.CustomPackPreset)
	directives := strings.TrimSpace(s.CustomPackDirectives)
	weakTmpl := strings.TrimSpace(s.CustomPackWeaknessTemplate)
	if name == "" {
		s.ErrorBanner = "请填写规则包名称"
		return
	}
	if directives == "" {
		s.ErrorBanner = "请填写教学风格指令"
		return
	}
	if weakTmpl != "" {
		if err := memory.ValidateWeaknessTemplate(weakTmpl); err != nil {
			s.ErrorBanner = "盲区笔记模板无效：" + err.Error()
			return
		}
	}
	preset := plugin.PresetBalanced
	if presetRaw != "" {
		switch plugin.GuardPreset(presetRaw) {
		case plugin.PresetStrict, plugin.PresetBalanced, plugin.PresetRelaxed:
			preset = plugin.GuardPreset(presetRaw)
		default:
			s.ErrorBanner = "护栏档位仅支持 strict/balanced/relaxed"
			return
		}
	}
	existing := map[string]bool{}
	for _, p := range plugin.BuiltinRulePacks() {
		existing[p.ID] = true
	}
	for _, p := range s.Cfg.CustomPacks {
		existing[p.ID] = true
	}
	id := uniquePackID("custom-"+shortHash(name+"\x00"+directives), existing)
	pack := plugin.RulePack{
		ID:                   id,
		Name:                 name,
		Description:          desc,
		Author:               "用户",
		Builtin:              false,
		StyleDirectives:      directives,
		WeaknessNoteTemplate: weakTmpl,
		GuardPreset:          preset,
		EnableSemanticCheck:  s.Cfg.EnableSemanticCheck,
	}
	oldPackID := s.Cfg.ActivePackID
	oldOverride := s.Cfg.GuardPresetOverride
	s.Cfg.CustomPacks = append(s.Cfg.CustomPacks, pack)
	s.Cfg.ActivePackID = id
	s.Cfg.GuardPresetOverride = ""
	if !s.saveConfig() {
		s.Cfg.CustomPacks = s.Cfg.CustomPacks[:len(s.Cfg.CustomPacks)-1]
		s.Cfg.ActivePackID = oldPackID
		s.Cfg.GuardPresetOverride = oldOverride
		return
	}
	s.reloadAllPacks()
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.CustomPackName = ""
	s.CustomPackDesc = ""
	s.CustomPackPreset = ""
	s.CustomPackDirectives = ""
	s.CustomPackWeaknessTemplate = ""
	s.ErrorBanner = ""
	s.StatusBanner = "已保存并启用自定义规则包：" + pack.Name
}

// ImportRulePackDialog 弹出文件选择框导入 JSON/YAML 规则包。
func (s *AppState) ImportRulePackDialog() {
	paths, err := openDialogSafe(mygo.OpenDialogOptions{
		Parent: s.window,
		Title:  "导入规则包",
		Filters: []mygo.FileFilter{{
			Name:       "规则包",
			Extensions: []string{"yaml", "yml", "json"},
		}},
	})
	if err != nil {
		s.ErrorBanner = "打开文件选择框失败：" + err.Error()
		return
	}
	if len(paths) == 0 {
		return
	}
	pack, err := plugin.LoadRulePackFile(paths[0])
	if err != nil {
		s.ErrorBanner = "导入规则包失败：" + err.Error()
		return
	}
	existing := map[string]bool{}
	for _, p := range plugin.BuiltinRulePacks() {
		existing[p.ID] = true
	}
	for _, p := range s.Cfg.CustomPacks {
		existing[p.ID] = true
	}
	pack.Builtin = false
	if strings.TrimSpace(pack.ID) == "" || existing[pack.ID] {
		pack.ID = uniquePackID("custom-"+shortHash(pack.Name+"\x00"+pack.StyleDirectives), existing)
	}
	s.Cfg.CustomPacks = append(s.Cfg.CustomPacks, pack)
	s.Cfg.ActivePackID = pack.ID
	s.Cfg.GuardPresetOverride = ""
	if !s.saveConfig() {
		return
	}
	s.reloadAllPacks()
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已导入并启用规则包：" + pack.Name
}

// ExportRulePackDialog 弹出保存对话框导出指定规则包。
func (s *AppState) ExportRulePackDialog(pack plugin.RulePack) {
	defaultName := strings.TrimSpace(pack.ID)
	if defaultName == "" {
		defaultName = "rulepack"
	}
	path, err := saveDialogSafe(mygo.SaveDialogOptions{
		Parent:      s.window,
		Title:       "导出规则包",
		DefaultPath: defaultName + ".yaml",
		Filters: []mygo.FileFilter{
			{Name: "YAML 规则包", Extensions: []string{"yaml", "yml"}},
			{Name: "JSON 规则包", Extensions: []string{"json"}},
		},
	})
	if err != nil {
		s.ErrorBanner = "打开保存对话框失败：" + err.Error()
		return
	}
	if strings.TrimSpace(path) == "" {
		return
	}
	if err := plugin.SaveRulePackFile(path, pack); err != nil {
		s.ErrorBanner = "导出规则包失败：" + err.Error()
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已导出规则包：" + path
}

// ---------- 外部能力插件 ----------

func findCapabilityPlugin(plugins []plugin.InstalledPlugin, pluginID string) (plugin.InstalledPlugin, bool) {
	for _, p := range plugins {
		if p.Manifest.ID == pluginID {
			return p, true
		}
	}
	return plugin.InstalledPlugin{}, false
}

// RefreshCapabilityPlugins 扫描配置目录、可执行文件同级/上级与工作目录的 plugins 子目录，
// 合并持久化信任/启用状态并刷新官方插件目录。
func (s *AppState) RefreshCapabilityPlugins() {
	dirs := []string{filepath.Join(s.configDir, "plugins")}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		exeDir := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(exeDir, "plugins"), filepath.Join(filepath.Dir(exeDir), "plugins"))
	}
	if wd, err := os.Getwd(); err == nil && strings.TrimSpace(wd) != "" {
		dirs = append(dirs, filepath.Join(wd, "plugins"))
	}
	manifests, _ := plugin.DiscoverCapabilityPlugins(dirs...)
	installed := make([]plugin.InstalledPlugin, 0, len(manifests))
	for _, m := range manifests {
		trusted := s.Cfg.TrustedPlugins[m.ID]
		enabled := s.Cfg.EnabledPlugins[m.ID]
		if !trusted {
			enabled = false
		}
		installed = append(installed, plugin.InstalledPlugin{
			Manifest: m,
			Trusted:  trusted,
			Enabled:  enabled,
		})
	}
	s.CapabilityPlugins = installed
	s.PluginCatalog = plugin.BuiltinCatalog()
}

// SetPluginTrustAndEnable 更新插件信任与启用状态并持久化；未信任时强制不启用。
func (s *AppState) SetPluginTrustAndEnable(pluginID string, trusted, enabled bool) {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		s.ErrorBanner = "插件 ID 不能为空"
		return
	}
	if !trusted {
		enabled = false
	}
	if s.Cfg.TrustedPlugins == nil {
		s.Cfg.TrustedPlugins = map[string]bool{}
	}
	if s.Cfg.EnabledPlugins == nil {
		s.Cfg.EnabledPlugins = map[string]bool{}
	}
	s.Cfg.TrustedPlugins[pluginID] = trusted
	s.Cfg.EnabledPlugins[pluginID] = enabled
	if !s.saveConfig() {
		return
	}
	isSearcher := false
	for i := range s.CapabilityPlugins {
		if s.CapabilityPlugins[i].Manifest.ID == pluginID {
			s.CapabilityPlugins[i].Trusted = trusted
			s.CapabilityPlugins[i].Enabled = enabled
			if s.CapabilityPlugins[i].Manifest.Kind == plugin.KindSearcher {
				isSearcher = true
			}
		}
	}
	if isSearcher && s.harness != nil {
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.ErrorBanner = ""
	switch {
	case trusted && enabled:
		s.StatusBanner = "已信任并启用插件：" + pluginID
	case trusted:
		s.StatusBanner = "已信任插件但未启用：" + pluginID
	default:
		s.StatusBanner = "已取消插件信任：" + pluginID
	}
}

// PingCapabilityPluginAsync 在严格通过信任与启用门禁后探测插件连通性。
func (s *AppState) PingCapabilityPluginAsync(pluginID string) {
	pluginID = strings.TrimSpace(pluginID)
	p, ok := findCapabilityPlugin(s.CapabilityPlugins, pluginID)
	if !ok {
		s.ErrorBanner = "未找到能力插件：" + pluginID
		return
	}
	if !p.CanExecute() {
		s.ErrorBanner = "插件未经信任并启用，宿主拒绝执行：" + pluginID
		return
	}
	s.launchOp("正在探测插件连通性…", func(h *engine.Harness, ctx context.Context) {
		res, err := plugin.Ping(ctx, p.Manifest)
		if err != nil {
			s.postFail("插件连通性探测失败", err)
			return
		}
		s.postFinish(func() {
			if s.PluginStatuses == nil {
				s.PluginStatuses = map[string]string{}
			}
			s.PluginStatuses[pluginID] = fmt.Sprintf("已连通 · v%s（%d ms）", res.Version, res.LatencyMs)
			s.ErrorBanner = ""
			s.StatusBanner = "插件已连通：" + p.Manifest.Name
		})
	})
}

// RunCapabilityPluginAsync 在严格通过信任与启用门禁后按插件类型执行导出/记忆同步/连通探测。
func (s *AppState) RunCapabilityPluginAsync(pluginID string) {
	pluginID = strings.TrimSpace(pluginID)
	p, ok := findCapabilityPlugin(s.CapabilityPlugins, pluginID)
	if !ok {
		s.ErrorBanner = "未找到能力插件：" + pluginID
		return
	}
	if !p.CanExecute() {
		s.ErrorBanner = "插件未经信任并启用，宿主拒绝执行：" + pluginID
		return
	}
	notesDir := strings.TrimSpace(s.Cfg.NotesDir)
	s.launchOp("正在运行能力插件…", func(h *engine.Harness, ctx context.Context) {
		var summary string
		switch p.Manifest.Kind {
		case plugin.KindExporter:
			cards, err := h.SearchQuickRef("", "", "", 10000)
			if err != nil {
				s.postFail("读取速查卡失败", err)
				return
			}
			weaknesses, err := h.ListWeaknesses(memory.WeaknessFilter{Status: memory.WeaknessActive})
			if err != nil {
				s.postFail("读取活跃盲区失败", err)
				return
			}
			outPath := filepath.Join(notesDir, "exports", pluginID+".tsv")
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				s.postFail("创建导出目录失败", err)
				return
			}
			res, err := plugin.ExportCards(ctx, p.Manifest, plugin.ExportRequest{
				OutputPath:    outPath,
				QuickRefCards: cards,
				Weaknesses:    weaknesses,
			})
			if err != nil {
				s.postFail("运行导出插件失败", err)
				return
			}
			summary = strings.TrimSpace(res.Message)
			if summary == "" {
				summary = fmt.Sprintf("已导出 %d 张速查卡、%d 条盲区", len(cards), len(weaknesses))
			}
		case plugin.KindMemorySync:
			weaknesses, err := h.ListWeaknesses(memory.WeaknessFilter{Status: memory.WeaknessActive})
			if err != nil {
				s.postFail("读取活跃盲区失败", err)
				return
			}
			cards, err := h.SearchQuickRef("", "", "", 10000)
			if err != nil {
				s.postFail("读取速查卡失败", err)
				return
			}
			res, err := plugin.SyncMemory(ctx, p.Manifest, plugin.SyncMemoryRequest{
				Weaknesses:    weaknesses,
				QuickRefCards: cards,
				TargetDir:     filepath.Join(notesDir, "sync"),
			})
			if err != nil {
				s.postFail("运行记忆同步插件失败", err)
				return
			}
			summary = strings.TrimSpace(res.Message)
			if summary == "" {
				summary = fmt.Sprintf("已同步 %d 条盲区、%d 张速查卡", len(weaknesses), len(cards))
			}
		default:
			res, err := plugin.Ping(ctx, p.Manifest)
			if err != nil {
				s.postFail("插件连通性探测失败", err)
				return
			}
			summary = fmt.Sprintf("已连通 · v%s（%d ms）", res.Version, res.LatencyMs)
		}
		s.postFinish(func() {
			if s.PluginStatuses == nil {
				s.PluginStatuses = map[string]string{}
			}
			s.PluginStatuses[pluginID] = summary
			s.ErrorBanner = ""
			s.StatusBanner = "插件执行完成：" + p.Manifest.Name
		})
	})
}

// ---------- 设置与规范 ----------

// CurrentCapabilities 返回当前模型供应商的能力声明。
func (s *AppState) CurrentCapabilities() llm.Capabilities {
	if s.provider != nil {
		return s.provider.Capabilities()
	}
	return llm.Capabilities{}
}

// SaveSettings 保存设置与 API Key（仅写入系统凭据），并重建 Harness。
func (s *AppState) SaveSettings() {
	cfg := s.Cfg
	cfg.ProviderMode = strings.TrimSpace(cfg.ProviderMode)
	if cfg.ProviderMode == "" {
		cfg.ProviderMode = defaultProviderMode
	}
	switch cfg.ProviderMode {
	case "mock", "openai", "ollama":
	default:
		s.ErrorBanner = "不支持的模型供应商模式：" + cfg.ProviderMode
		return
	}
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	if cfg.ProviderMode == "ollama" && cfg.BaseURL == "" {
		cfg.BaseURL = defaultOllamaBaseURL
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultOpenAIBaseURL
	}
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Model == "" {
		cfg.Model = defaultModel
	}
	cfg.SupportsVision = strings.TrimSpace(cfg.SupportsVision)
	if cfg.SupportsVision == "" {
		cfg.SupportsVision = defaultVisionMode
	}
	switch cfg.SupportsVision {
	case "auto", "yes", "no":
	default:
		s.ErrorBanner = "SupportsVision 仅支持 auto/yes/no"
		return
	}
	cfg.NotesDir = strings.TrimSpace(cfg.NotesDir)
	if cfg.NotesDir == "" {
		cfg.NotesDir = filepath.Join(s.configDir, "notes")
	}
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(s.configDir, "aporis.db")
	}
	cfg.AgentSpecPath = strings.TrimSpace(cfg.AgentSpecPath)
	if cfg.AgentSpecPath == "" {
		cfg.AgentSpecPath = engine.ResolveAgentSpecPath("")
	}
	cfg.ActivePackID = strings.TrimSpace(cfg.ActivePackID)
	if cfg.ActivePackID == "" {
		cfg.ActivePackID = defaultPackID
	}
	cfg.GuardPresetOverride = strings.TrimSpace(cfg.GuardPresetOverride)
	if !validPresetOverride(cfg.GuardPresetOverride) {
		s.ErrorBanner = "护栏档位仅支持 strict/balanced/relaxed 或留空"
		return
	}
	cfg.WebSearchProvider = strings.ToLower(strings.TrimSpace(cfg.WebSearchProvider))
	switch cfg.WebSearchProvider {
	case "":
		cfg.WebSearchProvider = "auto"
	case "off":
		cfg.WebSearchProvider = "off"
		cfg.WebSearchEnabled = false
	case "auto", "wikipedia", "duckduckgo", "tavily", "bocha":
	default:
		cfg.WebSearchProvider = "auto"
	}
	if key := strings.TrimSpace(s.APIKeyInput); key != "" {
		if err := s.secrets.Set(apiKeySecretKey, key); err != nil {
			s.ErrorBanner = "保存 API Key 失败：" + err.Error()
			return
		}
		s.APIKeySaved = true
	}
	if key := strings.TrimSpace(s.WebSearchKeyInput); key != "" {
		if err := s.secrets.Set(webSearchSecretKey, key); err != nil {
			s.ErrorBanner = "保存联网搜索 API Key 失败：" + err.Error()
			return
		}
		s.WebSearchKeyInput = ""
		s.WebSearchKeySaved = true
	}
	s.Cfg = cfg
	s.EnableWebSearch = s.Cfg.WebSearchEnabled
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "设置已保存并生效。"
	s.RefreshAll()
	if s.Cfg.ProviderMode == "openai" || s.Cfg.ProviderMode == "ollama" {
		s.FetchModelsAsync()
	}
}

// ToggleWebSearch 开关联网查证并同步持久化配置，按需重建 Harness 以生效。
func (s *AppState) ToggleWebSearch() {
	s.EnableWebSearch = !s.EnableWebSearch
	s.Cfg.WebSearchEnabled = s.EnableWebSearch
	if s.EnableWebSearch && strings.TrimSpace(s.Cfg.WebSearchProvider) == "off" {
		s.Cfg.WebSearchProvider = "auto"
	}
	if !s.saveConfig() {
		return
	}
	if s.harness != nil {
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.ErrorBanner = ""
	if s.EnableWebSearch {
		s.StatusBanner = "已开启联网查证。"
	} else {
		s.StatusBanner = "已关闭联网查证。"
	}
}

// ClearWebSearchKey 清除系统凭据中保存的联网搜索 API Key 并重建 Harness。
func (s *AppState) ClearWebSearchKey() {
	if err := s.secrets.Delete(webSearchSecretKey); err != nil {
		s.ErrorBanner = "清除联网搜索 API Key 失败：" + err.Error()
		return
	}
	s.WebSearchKeyInput = ""
	s.WebSearchKeySaved = false
	if s.harness != nil {
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已清除保存的联网搜索 API Key。"
}

// ClearAPIKey 清除系统凭据中保存的 API Key。
func (s *AppState) ClearAPIKey() {
	if err := s.secrets.Delete(apiKeySecretKey); err != nil {
		s.ErrorBanner = "清除 API Key 失败：" + err.Error()
		return
	}
	s.APIKeyInput = ""
	s.APIKeySaved = false
	if s.harness != nil {
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已清除保存的 API Key。"
}

// PickNotesDirDialog 弹出目录选择框设置本地笔记目录。
func (s *AppState) PickNotesDirDialog() {
	paths, err := openDialogSafe(mygo.OpenDialogOptions{
		Parent:    s.window,
		Title:     "选择本地笔记目录",
		Directory: true,
	})
	if err != nil {
		s.ErrorBanner = "打开目录选择框失败：" + err.Error()
		return
	}
	if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
		return
	}
	s.Cfg.NotesDir = paths[0]
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "笔记目录已更新：" + paths[0]
}

// SaveAgentSpecDraft 将 Agent 规范草稿写回磁盘并重新加载 Harness。
func (s *AppState) SaveAgentSpecDraft() {
	path := strings.TrimSpace(s.Cfg.AgentSpecPath)
	if path == "" {
		path = engine.ResolveAgentSpecPath("")
		s.Cfg.AgentSpecPath = path
	}
	if err := engine.SaveAgentSpec(path, s.AgentSpecDraft); err != nil {
		s.ErrorBanner = "保存 Agent 规范失败：" + err.Error()
		return
	}
	s.AgentSpecStatus = fmt.Sprintf("已保存（%d 字）", utf8.RuneCountInString(s.AgentSpecDraft))
	if !s.saveConfig() {
		return
	}
	if err := s.ReloadHarness(); err != nil {
		return
	}
	s.ErrorBanner = ""
	s.StatusBanner = "Agent 规范已保存并生效。"
}

// ReloadAgentSpecDraft 从磁盘重新读取 Agent 规范到草稿并生效。
func (s *AppState) ReloadAgentSpecDraft() {
	path := strings.TrimSpace(s.Cfg.AgentSpecPath)
	if path == "" {
		path = engine.ResolveAgentSpecPath("")
	}
	spec, err := engine.LoadAgentSpec(path)
	if err != nil {
		s.AgentSpecStatus = "未加载：" + err.Error()
		s.ErrorBanner = "读取 Agent 规范失败：" + err.Error()
		return
	}
	s.AgentSpecDraft = spec
	s.AgentSpecStatus = fmt.Sprintf("已加载（%d 字）", utf8.RuneCountInString(spec))
	if s.harness != nil {
		if err := s.ReloadHarness(); err != nil {
			return
		}
	}
	s.ErrorBanner = ""
	s.StatusBanner = "已重新载入 Agent 规范。"
}

// ---------- 视图辅助 ----------

// KPProgress 统计当前资料下已掌握、盲区、未测试与总数。
// PDF 资料会自动过滤封面页与目录页，避免污染默认掌握分母。
func (s *AppState) KPProgress() (mastered, weakness, untested, total int) {
	var frontChunks map[string]bool
	src, hasSrc := s.SelectedSource()
	if hasSrc && src.SourceType == "pdf" {
		frontChunks = s.pdfFrontMatterChunkIDs(src.ID)
	}
	for _, kp := range s.KnowledgePoints {
		if hasSrc && s.isPDFFrontMatterKP(src, kp, frontChunks) {
			continue
		}
		total++
		switch kp.Status {
		case memory.StatusMastered, memory.StatusManualMastered:
			mastered++
		case memory.StatusWeakness, memory.StatusManualWeakness:
			weakness++
		default:
			untested++
		}
	}
	return
}

// StatusLabel 返回掌握状态的中文标签。
func (s *AppState) StatusLabel(status memory.MasteryStatus) string {
	return s.statusLabelInternal(status)
}

// SelectedKP 返回当前选中的知识点。
func (s *AppState) SelectedKP() (memory.KnowledgePoint, bool) {
	return findKP(s.KnowledgePoints, s.SelectedKPID)
}

// SelectedSource 返回当前选中的资料。
func (s *AppState) SelectedSource() (memory.Source, bool) {
	return findSource(s.Sources, s.SelectedSourceID)
}

// SelectedCard 返回当前选中的速查卡。
func (s *AppState) SelectedCard() (memory.QuickRefCard, bool) {
	for _, card := range s.QuickRefCards {
		if card.ID == s.SelectedCardID {
			return card, true
		}
	}
	return memory.QuickRefCard{}, false
}

// LatestTraceText 返回最近一条「Harness 透视」的中文格式化文本。
func (s *AppState) LatestTraceText() string {
	if len(s.Traces) == 0 {
		return ""
	}
	return engine.FormatTrace(s.Traces[len(s.Traces)-1])
}

// SelectedEditorText 返回原文编辑器当前选中的片段。
func (s *AppState) SelectedEditorText() string {
	if s.SourceEditor == nil {
		return ""
	}
	return s.SourceEditor.SelectedText()
}
