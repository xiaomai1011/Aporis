// Package studio provides the single persistent right-hand WebView panel
// (embedded PDF.js + KaTeX Dynamic Handout + controlled interactive widgets)
// connected to Go via MyGo's native mygo.Bind & mygo.Event[T].EmitPage bridge.
package studio

import (
	"sync"

	"github.com/egoist/mygo"
)

// SpineTick marks a page position on the 4px right-edge optical spine scrubber.
type SpineTick struct {
	Page  int    `json:"page"`
	Kind  string `json:"kind"` // "asked" | "pitfall" | "current"
	Label string `json:"label,omitempty"`
}

// LoadPDFPayload tells the Studio WebView to load or switch to a managed PDF.
type LoadPDFPayload struct {
	SessionID     string      `json:"sessionId"`
	FileID        string      `json:"fileId"`
	URL           string      `json:"url"`
	Title         string      `json:"title"`
	Page          int         `json:"page"`
	TotalPages    int         `json:"totalPages"`
	ExtractedText string      `json:"extractedText,omitempty"`
	SpineTicks    []SpineTick `json:"spineTicks,omitempty"`
}

// HighlightCitationPayload smoothly jumps to a page (preserving zoom) and flashes the snippet.
type HighlightCitationPayload struct {
	SessionID string `json:"sessionId"`
	Page      int    `json:"page"`
	Snippet   string `json:"snippet,omitempty"`
	Flash     bool   `json:"flash"`
}

// HoverSightlinePayload illuminates the 2px cobalt sightline beside a referenced paragraph.
type HoverSightlinePayload struct {
	SessionID string `json:"sessionId"`
	Page      int    `json:"page"`
	Snippet   string `json:"snippet,omitempty"`
	Active    bool   `json:"active"`
}

// SetCurtainPayload lowers or lifts the Frosted Glass Curtain during quiz mode.
type SetCurtainPayload struct {
	Active        bool   `json:"active"`
	Message       string `json:"message,omitempty"`
	RevealPage    int    `json:"revealPage,omitempty"`
	RevealSnippet string `json:"revealSnippet,omitempty"`
}

// HandoutStep is one step on the 3-5 step zero-material learning roadmap.
type HandoutStep struct {
	Title   string `json:"title"`
	Status  string `json:"status"` // "done" | "current" | "pending"
	Summary string `json:"summary,omitempty"`
}

// HandoutSection is a structured markdown/KaTeX prose block in the Dynamic Handout.
type HandoutSection struct {
	Heading    string `json:"heading"`
	Body       string `json:"body"`
	Formula    string `json:"formula,omitempty"`
	SourceNote string `json:"sourceNote,omitempty"`
}

// HandoutWidget is a declarative, safe interactive widget (no arbitrary JS eval).
// Supported kinds: "stepper", "compare_table", "param_slider".
type HandoutWidget struct {
	Kind  string         `json:"kind"`
	Title string         `json:"title"`
	Data  map[string]any `json:"data"`
}

// HandoutCitation is a quiet source verification footnote.
type HandoutCitation struct {
	Label    string `json:"label"`
	URL      string `json:"url,omitempty"`
	Verified bool   `json:"verified"`
}

// RenderHandoutPayload updates the Dynamic Handout panel in the single WebView.
type RenderHandoutPayload struct {
	SessionID string            `json:"sessionId"`
	Title     string            `json:"title"`
	HasPDF    bool              `json:"hasPdf"`
	Steps     []HandoutStep     `json:"steps,omitempty"`
	Sections  []HandoutSection  `json:"sections,omitempty"`
	Widgets   []HandoutWidget   `json:"widgets,omitempty"`
	Citations []HandoutCitation `json:"citations,omitempty"`
}

// SyncThemePayload synchronizes Silver Frost / Space Black tokens with the WebView.
type SyncThemePayload struct {
	Dark bool `json:"dark"`
}

// SetViewModePayload switches between "pdf", "handout", and "text" (under overflow menu).
type SetViewModePayload struct {
	Mode string `json:"mode"` // "pdf" | "handout" | "text"
}

// ToggleCropModePayload toggles the Precision Loupe formula crop overlay.
type ToggleCropModePayload struct {
	Active bool `json:"active"`
}

// UpdateSpinePayload refreshes the 4px optical spine marks without reloading the PDF.
type UpdateSpinePayload struct {
	SessionID   string      `json:"sessionId"`
	CurrentPage int         `json:"currentPage"`
	Ticks       []SpineTick `json:"ticks"`
}

// SetZoomPayload adjusts PDF zoom from the unified native Studio header.
type SetZoomPayload struct {
	Action string `json:"action"` // "in" | "out" | "reset"
}

// Typed Go -> JS events emitted via EmitPage on the single persistent Studio WebView.
var (
	EventLoadPDF           = mygo.NewEvent[LoadPDFPayload]("studio:load_pdf")
	EventHighlightCitation = mygo.NewEvent[HighlightCitationPayload]("studio:highlight_citation")
	EventHoverSightline    = mygo.NewEvent[HoverSightlinePayload]("studio:hover_sightline")
	EventSetCurtain        = mygo.NewEvent[SetCurtainPayload]("studio:set_curtain")
	EventRenderHandout     = mygo.NewEvent[RenderHandoutPayload]("studio:render_handout")
	EventSyncTheme         = mygo.NewEvent[SyncThemePayload]("studio:sync_theme")
	EventSetViewMode       = mygo.NewEvent[SetViewModePayload]("studio:set_view_mode")
	EventToggleCropMode    = mygo.NewEvent[ToggleCropModePayload]("studio:toggle_crop_mode")
	EventUpdateSpine       = mygo.NewEvent[UpdateSpinePayload]("studio:update_spine")
	EventSetZoom           = mygo.NewEvent[SetZoomPayload]("studio:set_zoom")
)

// Handlers receives callbacks invoked by the Studio WebView over mygo.Bind.
type Handlers struct {
	OnPageChanged   func(sessionID string, page, total int)
	OnTextSelected  func(sessionID string, page int, text, action string)
	OnRegionCropped func(sessionID string, page int, pngBase64 string)
	OnSpineJump     func(sessionID string, page int)
	OnStudioReady   func(sessionID string)
	OnModeChanged   func(sessionID string, mode string)
	OnZoomChanged   func(sessionID string, zoom float64)
}

// StudioBridge is the bound MyGo service receiving JS -> Go calls.
// Because mygo.Bind panics if registered twice, GlobalBridge() binds once
// and lets the active desktop AppState swap its Handlers safely.
type StudioBridge struct {
	mu       sync.RWMutex
	handlers Handlers
}

var (
	bridgeOnce   sync.Once
	globalBridge = &StudioBridge{}
)

// GlobalBridge returns the singleton StudioBridge and binds it to MyGo once.
// Only JSON-encodable JS -> Go methods are exported on StudioBridge so mygo.Bind succeeds.
func GlobalBridge() *StudioBridge {
	bridgeOnce.Do(func() {
		mygo.Bind(globalBridge)
	})
	return globalBridge
}

// SetBridgeHandlers installs callbacks on the bound StudioBridge.
func SetBridgeHandlers(h Handlers) {
	b := GlobalBridge()
	b.mu.Lock()
	b.handlers = h
	b.mu.Unlock()
}

// ClearBridgeHandlers unregisters callbacks on shutdown.
func ClearBridgeHandlers() {
	globalBridge.mu.Lock()
	globalBridge.handlers = Handlers{}
	globalBridge.mu.Unlock()
}

// OnPageChanged is invoked from JS as the user scrolls or jumps pages in PDF.js.
func (b *StudioBridge) OnPageChanged(sessionID string, page, total int) {
	b.mu.RLock()
	fn := b.handlers.OnPageChanged
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, page, total)
	}
}

// OnTextSelected is invoked from JS when the user picks "问这句" or "记入易错点".
func (b *StudioBridge) OnTextSelected(sessionID string, page int, text, action string) {
	b.mu.RLock()
	fn := b.handlers.OnTextSelected
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, page, text, action)
	}
}

// OnRegionCropped is invoked from JS after the Precision Loupe crops a formula/diagram PNG.
func (b *StudioBridge) OnRegionCropped(sessionID string, page int, pngBase64 string) {
	b.mu.RLock()
	fn := b.handlers.OnRegionCropped
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, page, pngBase64)
	}
}

// OnSpineJump is invoked from JS when the user clicks a tick on the 4px optical spine.
func (b *StudioBridge) OnSpineJump(sessionID string, page int) {
	b.mu.RLock()
	fn := b.handlers.OnSpineJump
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, page)
	}
}

// OnStudioReady is invoked from JS once the embedded Studio page finishes bootstrapping.
func (b *StudioBridge) OnStudioReady(sessionID string) {
	b.mu.RLock()
	fn := b.handlers.OnStudioReady
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID)
	}
}

// OnModeChanged is invoked from JS when the user toggles 原课件 / 动态讲义 / 提取文本.
func (b *StudioBridge) OnModeChanged(sessionID string, mode string) {
	b.mu.RLock()
	fn := b.handlers.OnModeChanged
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, mode)
	}
}

// OnZoomChanged is invoked from JS when PDF zoom changes.
func (b *StudioBridge) OnZoomChanged(sessionID string, zoom float64) {
	b.mu.RLock()
	fn := b.handlers.OnZoomChanged
	b.mu.RUnlock()
	if fn != nil {
		fn(sessionID, zoom)
	}
}

// Emit helpers safely guard against nil or destroyed WebView instances.
func EmitLoadPDF(wv *mygo.WebView, payload LoadPDFPayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventLoadPDF.EmitPage(wv.Page(), payload)
}

func EmitHighlightCitation(wv *mygo.WebView, payload HighlightCitationPayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventHighlightCitation.EmitPage(wv.Page(), payload)
}

func EmitHoverSightline(wv *mygo.WebView, payload HoverSightlinePayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventHoverSightline.EmitPage(wv.Page(), payload)
}

func EmitSetCurtain(wv *mygo.WebView, payload SetCurtainPayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventSetCurtain.EmitPage(wv.Page(), payload)
}

func EmitRenderHandout(wv *mygo.WebView, payload RenderHandoutPayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventRenderHandout.EmitPage(wv.Page(), payload)
}

func EmitSyncTheme(wv *mygo.WebView, dark bool) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventSyncTheme.EmitPage(wv.Page(), SyncThemePayload{Dark: dark})
}

func EmitSetViewMode(wv *mygo.WebView, mode string) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventSetViewMode.EmitPage(wv.Page(), SetViewModePayload{Mode: mode})
}

func EmitToggleCropMode(wv *mygo.WebView, active bool) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventToggleCropMode.EmitPage(wv.Page(), ToggleCropModePayload{Active: active})
}

func EmitUpdateSpine(wv *mygo.WebView, payload UpdateSpinePayload) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventUpdateSpine.EmitPage(wv.Page(), payload)
}

func EmitSetZoom(wv *mygo.WebView, action string) error {
	if wv == nil || wv.IsDestroyed() {
		return nil
	}
	return EventSetZoom.EmitPage(wv.Page(), SetZoomPayload{Action: action})
}
