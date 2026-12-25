// Aporis 桌面端（MyGo Native UI）主壳：单一可折叠左栏 + 右侧内容区。
package main

import (
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const (
	// sidebarWidth 是展开态左栏的固定宽度（DIP）。
	sidebarWidth = 248
	// sidebarRailWidth 是收起态窄图标栏的固定宽度（DIP）。
	sidebarRailWidth = 48
)

// sidebarCollapsed 是左栏的收起状态：true 时只渲染 48 DIP 窄图标栏。
// 它是视图自有的 UI 状态，不进入 AppState（controller.go 不允许改动）。
var sidebarCollapsed bool

// collapsedSources 记录左栏里被用户手动收起的资料 ID：true 表示收起（只留单行标题），
// 未记录或 false 表示展开。默认展开，点击资料行首的 ▾/▸ 切换。
var collapsedSources = map[string]bool{}

// maxSidebarSessions 是选中资料下方会话切换条最多展示的最近会话数。
const maxSidebarSessions = 4

// confirmDeleteSourceID / confirmDeleteKPID 是删除资料/考点的二次确认态：
// 首次点击只记下待删 ID 并把按钮换成警示红「确认?」，再点一次才真正删除。
// 切换资料、切换考点或新建对话时顺手清空，避免确认态跨行残留造成误触。
var confirmDeleteSourceID string
var confirmDeleteKPID string

// navItem 是侧栏的一个板块入口。
type navItem struct {
	tab   string
	label string
	// short 是收起态窄栏里显示的单字。
	short string
	// count 大于 0 时在右侧显示数字徽标；warn 用警示色显示。
	count int
	warn  bool
}

func main() {
	if experiment.Worker() {
		return
	}
	// 单实例锁：锁按应用名区分，所以必须先设名字再申请锁。
	// 抢不到锁说明已有实例在运行（命令行已转交给它），本进程直接退出。
	mygo.App.SetName(engine.BrandName)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	mygo.App.WhenReady(func() {
		// AppState 必须在 App.Run() 就绪后创建：它会读取系统凭据服务。
		st, err := NewAppState(StateOptions{})
		if err != nil {
			log.Printf("%s 启动失败：%v", engine.BrandName, err)
			mygo.Dialog.Error(engine.BrandName+" 启动失败", "初始化本地学习 Harness 失败：\n"+err.Error())
			mygo.App.Quit()
			return
		}

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     fmt.Sprintf("%s — %s", engine.BrandName, engine.AppTagline),
			Width:     1440,
			Height:    880,
			MinWidth:  1100,
			MinHeight: 700,
			Content:   ui.View(st.view),
		})
		// 回填窗口引用（供文件对话框与后台任务的界面刷新使用），并绑定关闭事件释放资源。
		st.window = win
		if err := win.SetIcon(brandPNG); err != nil {
			log.Printf("加载窗口图标失败：%v", err)
		}
		win.OnClose(func(_ *mygo.CloseEvent) { _ = st.Close() })

		// 再次启动时不新开实例，而是把已有窗口唤到前台。
		mygo.App.OnSecondInstance(func(_ []string, _ string) {
			win.Restore()
			win.Show()
			win.Focus()
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// view 是窗口根视图：每帧先接上刷新回调、消费后台任务入队的界面更新，再统一应用主题。
func (s *AppState) view(c *ui.Context) {
	s.SetInvalidate(c.Invalidate)
	s.DrainPending()
	c.SetTheme(wbTheme(s.Cfg.DarkMode))
	t := c.Theme()

	root := ui.Row(c).Fill().Background(t.Background)
	// 非工作台页没有自己的拖放目标：在这里接管文件拖入，导入后切回工作台。
	if files := root.DroppedFiles(); len(files) > 0 && !s.Busy {
		s.ActiveTab = TabWorkbench
		s.ImportFileAsync(files[0])
	}
	root.Children(func() {
		if sidebarCollapsed {
			s.viewSidebarRail(c, t)
		} else {
			s.viewSidebar(c, t)
		}
		// 左栏与内容区之间只留一条 1px 竖线，不套任何卡片边框。
		ui.Box(c).Width(1).FillHeight().Background(t.Border).Shrink(0)
		s.viewContent(c, t)
	})
}

// sidebarNavItems 返回四个板块入口及其轻徽标计数。
func (s *AppState) sidebarNavItems() []navItem {
	activeWeaknesses := 0
	for _, w := range s.Weaknesses {
		if w.Status == memory.WeaknessActive {
			activeWeaknesses++
		}
	}
	return []navItem{
		{tab: TabWorkbench, label: "继续学习", short: "学"},
		{tab: tabLibrary, label: "知识库", short: "知"},
		{tab: tabReview, label: "复习", short: "习", count: activeWeaknesses, warn: true},
	}
}

// viewSidebarRail 渲染收起态的 48 DIP 窄图标栏：展开、导入、三个单字页签、主题与设置。
func (s *AppState) viewSidebarRail(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Width(sidebarRailWidth).Shrink(0).FillHeight().Padding(8, 0).Gap(4).
		AlignItems(ui.Center).Background(t.Surface).Children(func() {
		ui.Box(c).Height(6).Shrink(0)
		if s.ghostButton(c, t, "»", "展开侧栏", 32, false).Clicked() {
			sidebarCollapsed = false
		}
		if s.ghostButton(c, t, "+", "导入资料", 32, false).Disabled(s.Busy).Clicked() {
			s.OpenImportFileDialog()
		}
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)

		for _, it := range s.sidebarNavItems() {
			if s.ghostButton(c, t, it.short, it.label, 32, s.ActiveTab == it.tab).Clicked() {
				s.switchTab(it.tab)
			}
		}

		ui.Spacer(c)

		modeLabel := "浅"
		if s.Cfg.DarkMode {
			modeLabel = "深"
		}
		if s.ghostButton(c, t, modeLabel, "切换明暗主题", 32, false).Clicked() {
			s.ToggleDarkMode()
		}
		if s.ghostButton(c, t, "设", "设置", 32, s.ActiveTab == TabSettings).Clicked() {
			s.switchTab(TabSettings)
		}
	})
}

// viewSidebar 渲染展开态左栏：品牌顶栏、板块导航、资料与考点树、极简底栏。
func (s *AppState) viewSidebar(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Width(sidebarWidth).Shrink(0).FillHeight().
		Background(t.Surface).Children(func() {
		// 1. 品牌顶栏
		ui.Row(c).FillWidth().Height(54).Padding(0, 12).Gap(9).Shrink(0).
			AlignItems(ui.Center).Children(func() {
			brandMark(c, 26)
			ui.Text(c, engine.BrandName).Bold().FontSize(15).TextColor(t.Text).Grow(1).SingleLine()
			ui.Row(c).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
				if s.ghostButton(c, t, "+", "导入资料", 26, false).Disabled(s.Busy).Clicked() {
					s.OpenImportFileDialog()
				}
				if s.ghostButton(c, t, "«", "收起侧栏", 26, false).Clicked() {
					sidebarCollapsed = true
				}
			})
		})

		// 2. 顶部主导航
		ui.Column(c).FillWidth().Padding(6, 10).Gap(3).Shrink(0).Children(func() {
			for _, it := range s.sidebarNavItems() {
				s.sidebarNavRow(c, t, it)
			}
		})

		// 3. 缩进细分隔线
		ui.Column(c).FillWidth().Padding(4, 12).Shrink(0).Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(t.Border)
		})

		// 4. 资料与考点树
		s.sidebarMaterialTree(c, t)

		// 5. 底部极简底栏
		s.sidebarFooter(c, t)
	})
}

// sidebarNavRow 渲染一条轻量导航项：左侧强调竖条 + 柔和选中底 + 计数胶囊。
func (s *AppState) sidebarNavRow(c *ui.Context, t *ui.Theme, it navItem) {
	active := s.ActiveTab == it.tab
	row := ui.Row(c).Key("nav:"+it.tab).FillWidth().Height(34).Padding(0, 10).Gap(8).
		AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer).
		OnClick(func() { s.switchTab(it.tab) })
	hovered := row.Hovered()
	switch {
	case active:
		row.Background(t.Accent.Alpha(0.12))
	case hovered:
		row.Background(t.SurfaceHover)
	}
	row.Children(func() {
		indicator := ui.Box(c).Size(3, 16).Radius(1.5).Shrink(0)
		if active {
			indicator.Background(t.Accent)
		}
		label := ui.Text(c, it.label).FontSize(13).Grow(1).SingleLine()
		switch {
		case active:
			label.Bold().TextColor(t.Text)
		case hovered:
			label.TextColor(t.Text)
		default:
			label.TextColor(t.TextMuted)
		}
		if it.count > 0 {
			badgeBg := t.SurfaceHover
			badgeText := t.TextMuted
			switch {
			case it.warn:
				badgeBg = t.Warning.Alpha(0.14)
				badgeText = t.Warning
			case active:
				badgeBg = t.Accent.Alpha(0.16)
				badgeText = t.Text
			case hovered:
				badgeBg = t.SurfacePressed
			}
			ui.Row(c).Padding(2, 7).Radius(9).Background(badgeBg).Shrink(0).
				AlignItems(ui.Center).Children(func() {
				badge := ui.Text(c, strconv.Itoa(it.count)).FontSize(11).TextColor(badgeText).SingleLine()
				if active || it.warn {
					badge.Bold()
				}
			})
		}
	})
}

// sidebarMaterialTree 渲染「学习资料」区块：区块头动作、资料单行、选中资料下的考点清单。
func (s *AppState) sidebarMaterialTree(c *ui.Context, t *ui.Theme) {
	hasSource := s.SelectedSourceID != ""

	ui.Scroll(c).Grow(1).FillWidth().Padding(10, 8).Gap(2).Children(func() {
		// 区块头
		ui.Row(c).FillWidth().Height(24).Gap(2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "我的课程").FontSize(12).Bold().TextColor(t.TextMuted).Grow(1).SingleLine()
			if s.textButton(c, t, "截图", "从剪贴板导入截图", false).Disabled(s.Busy).Clicked() {
				s.PasteClipboardImageAsync()
			}
			if s.textButton(c, t, "示例", "载入内置示例资料", false).Disabled(s.Busy).Clicked() {
				s.LoadSampleMaterialAsync()
			}
			if s.textButton(c, t, "+考点", "手动新增考点", s.ShowAddKP).Disabled(!hasSource).Clicked() {
				s.ShowAddKP = !s.ShowAddKP
			}
		})

		if len(s.Sources) == 0 {
			ui.Text(c, "还没有资料。点左上角 + 导入，或载入示例。").
				FontSize(12).TextColor(t.TextMuted).Padding(8, 6)
		}

		s.courseTree(c, t)
		if s.ShowAddKP {
			s.sidebarAddKPForm(c, t)
		}
	})
}

// sidebarSourceRow 渲染一条紧凑资料单行：行首折叠箭头 + 类型小标 + 标题，选中时行尾带「+新」。
// 仅当该资料处于选中且展开态时，才在正下方缩进渲染会话切换条与考点清单。
func (s *AppState) sidebarSourceRow(c *ui.Context, t *ui.Theme, src memory.Source) {
	selected := src.ID == s.SelectedSourceID
	collapsed := collapsedSources[src.ID]
	row := ui.Row(c).Key("src:"+src.ID).FillWidth().Height(28).Padding(0, 4).Gap(4).
		AlignItems(ui.Center).Radius(7).Cursor(ui.CursorPointer).
		OnClick(func() {
			confirmDeleteSourceID = ""
			confirmDeleteKPID = ""
			s.openSidebarSource(src.ID)
			s.ActiveTab = TabWorkbench
		})
	switch {
	case selected:
		row.Background(t.SurfacePressed)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	row.Children(func() {
		// 行首折叠/展开箭头：选中资料切换收起与展开；未选中资料点击则先选中并展开。
		arrow, tip := "▸", "展开资料"
		if selected && !collapsed {
			arrow, tip = "▾", "收起资料"
		}
		if s.ghostButton(c, t, arrow, tip, 20, false).Clicked() {
			if selected {
				collapsedSources[src.ID] = !collapsed
			} else {
				confirmDeleteSourceID = ""
				confirmDeleteKPID = ""
				s.openSidebarSource(src.ID)
				s.ActiveTab = TabWorkbench
				collapsedSources[src.ID] = false
			}
		}
		ui.Text(c, aporisSourceTypeLabel(src.SourceType)).FontSize(10).
			TextColor(t.TextMuted).Shrink(0).SingleLine()
		label := src.Title
		// Keep the distinguishing volume number visible beside the row actions.
		if inferCourseName(src) != "" {
			label = courseLeadingSeries.ReplaceAllString(label, "")
		}
		title := ui.Text(c, label).Tooltip(src.Title).FontSize(13).Grow(1).SingleLine()
		if selected {
			title.Bold()
			if s.textButton(c, t, "+新", "为当前资料开启新对话", false).Clicked() {
				confirmDeleteSourceID = ""
				confirmDeleteKPID = ""
				s.StartNewSourceSession(src.ID)
			}
			if s.deleteConfirmButton(c, t, confirmDeleteSourceID == src.ID, "删除该资料（需再点一次确认）").Clicked() {
				if confirmDeleteSourceID == src.ID {
					confirmDeleteSourceID = ""
					s.DeleteSource(src.ID)
				} else {
					confirmDeleteSourceID = src.ID
				}
			}
		}
	})

	if !selected || collapsed {
		return
	}
	ui.Column(c).FillWidth().Padding(2, 0, 6, 10).Gap(1).Children(func() {
		s.sidebarSessionStrip(c, t)
		s.sidebarTargetList(c, t, src)
		if len(s.KnowledgePoints) == 0 {
			ui.Text(c, "这份资料还没有考点。").FontSize(11).TextColor(t.TextMuted).Padding(4, 8)
		}
		if src.SourceType == "pdf" && len(s.Targets) > 0 && s.Targets[0].KPID != "" {
			if s.textButton(c, t, "管理考点", "展开或收起考点的启用、停用和删除操作", s.showPointTools).Clicked() {
				s.showPointTools = !s.showPointTools
			}
			if !s.showPointTools {
				return
			}
		}
		for _, kp := range s.KnowledgePoints {
			s.sidebarKPRow(c, t, kp)
		}
	})
}

// sidebarTargetList 在展开区顶部渲染「学习目标」小节：每条显示标题与来源小标，
// 仍待展开的章节行尾给一个「展开」入口，点击目标行则切到工作台精读该目标。
func (s *AppState) sidebarTargetList(c *ui.Context, t *ui.Theme, src memory.Source) {
	targets := make([]memory.LearningTarget, 0, len(s.Targets))
	for _, target := range s.Targets {
		if target.SourceID != src.ID {
			continue
		}
		targets = append(targets, target)
	}
	if len(targets) == 0 {
		return
	}

	namedPDF := src.SourceType == "pdf" && targets[0].KPID != ""
	frontChunks := s.pdfFrontMatterChunkIDs(src.ID)
	hasFrontMatter := false
	for _, target := range targets {
		if s.isPDFFrontMatterTarget(src, target, frontChunks) {
			hasFrontMatter = true
			break
		}
	}
	ui.Column(c).FillWidth().Gap(2).Padding(4, 4, 4, 4).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "学习目标").FontSize(11).Bold().TextColor(t.TextMuted).Grow(1).SingleLine()
			if namedPDF || hasFrontMatter {
				label := "全部页与原题"
				if s.showPageTargets {
					label = "只看知识点"
				}
				if s.textButton(c, t, label, "切换知识点与完整大纲", s.showPageTargets).Clicked() {
					s.showPageTargets = !s.showPageTargets
				}
			}
		})
		for _, target := range targets {
			if !s.showPageTargets && target.ID != s.SelectedTargetID {
				if (namedPDF && target.KPID == "") || s.isPDFFrontMatterTarget(src, target, frontChunks) {
					continue
				}
			}
			s.sidebarTargetRow(c, t, src, target)
		}
	})
}

// sidebarTargetRow 渲染一条学习目标：标题 + 来源小标 + 可选的「展开」入口。
func (s *AppState) sidebarTargetRow(c *ui.Context, t *ui.Theme, src memory.Source, target memory.LearningTarget) {
	selected := target.ID == s.SelectedTargetID
	item := ui.Row(c).Key("target:"+target.ID).FillWidth().Radius(6).Padding(4, 6).Gap(4).
		Cursor(ui.CursorPointer).OnClick(func() {
		confirmDeleteSourceID = ""
		confirmDeleteKPID = ""
		s.SelectTarget(target.ID)
		s.ActiveTab = TabWorkbench
	})
	switch {
	case selected:
		item.Background(t.SurfacePressed)
	case item.Hovered():
		item.Background(t.SurfaceHover)
	}
	item.Children(func() {
		title := strings.TrimSpace(target.Title)
		if title == "" {
			title = "未命名目标"
		}
		if src.SourceType == "pdf" && target.KPID != "" {
			if kp, ok := findKP(s.KnowledgePoints, target.KPID); ok {
				ui.Textf(c, "%02d", s.pdfPageForKP(kp)).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
			}
		}
		text := ui.Text(c, title).FontSize(12).Grow(1).MaxLines(2)
		if selected {
			text.Bold()
		}
		if tag := sidebarTargetTag(target); tag != "" {
			ui.Text(c, tag).FontSize(10).TextColor(t.TextMuted).Shrink(0).SingleLine()
		}
		if target.ExpansionState == memory.ExpansionCoarse {
			chapter := target.Chapter
			if s.textButton(c, t, "展开", "展开该章节下的学习目标", false).Clicked() {
				s.ExpandChapterTargetsAsync(src.ID, chapter)
			}
		}
	})
}

// sidebarTargetTag 把目标来源与展开状态翻译成一枚简短小标。
func sidebarTargetTag(target memory.LearningTarget) string {
	switch target.OriginTag {
	case memory.OriginTagSourceQuestion:
		return "原题"
	case memory.OriginTagTeacherEmphasis:
		return "重点"
	}
	switch target.ExpansionState {
	case memory.ExpansionCoarse:
		return "待展开"
	case memory.ExpansionUnreliable:
		return "有缺口"
	}
	return ""
}

// sidebarSessionStrip 渲染选中资料下的紧凑会话切换条：只有多于一个会话时才出现，
// 最多列出最近 maxSidebarSessions 个，当前活跃会话高亮。
func (s *AppState) sidebarSessionStrip(c *ui.Context, t *ui.Theme) {
	if len(s.SourceSessions) <= 1 {
		return
	}
	ui.Row(c).FillWidth().Gap(4).Wrap().Padding(2, 4, 4, 4).AlignItems(ui.Center).Children(func() {
		for i, sess := range s.SourceSessions {
			if i >= maxSidebarSessions {
				break
			}
			active := s.ActiveSession != nil && s.ActiveSession.ID == sess.ID
			label := "对话 " + strconv.Itoa(i+1)
			at := sess.UpdatedAt
			if at.IsZero() {
				at = sess.CreatedAt
			}
			if !at.IsZero() {
				label = at.Local().Format("15:04")
			}
			tip := "切换到该历史对话"
			if title := strings.TrimSpace(sess.Title); title != "" {
				tip = title
			}
			id := sess.ID
			if s.textButton(c, t, label, tip, active).Clicked() {
				s.SelectSession(id)
			}
		}
	})
}

// sidebarKPRow 渲染一条无外框考点：状态圆点 + 标题、定位 + 状态短字 + 停用/启用。
func (s *AppState) sidebarKPRow(c *ui.Context, t *ui.Theme, kp memory.KnowledgePoint) {
	selected := kp.ID == s.SelectedKPID
	statusColor := statusBadgeColor(t, kp.Status)

	item := ui.Row(c).Key("kp:" + kp.ID).FillWidth().Radius(6).
		Cursor(ui.CursorPointer).OnClick(func() {
		confirmDeleteSourceID = ""
		confirmDeleteKPID = ""
		s.SelectKP(kp.ID)
		s.ActiveTab = TabWorkbench
	})
	switch {
	case selected:
		item.Background(t.SurfacePressed)
	case item.Hovered():
		item.Background(t.SurfaceHover)
	}
	item.Children(func() {
		// 选中态左侧 2px 强调色细条；未选中时用透明色占位，避免文字左右跳动。
		bar := ui.Box(c).Width(2).FillHeight().Shrink(0)
		if selected {
			bar.Background(t.Accent)
		}
		ui.Column(c).Grow(1).FillWidth().Padding(6, 8).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Box(c).Height(18).Shrink(0).Justify(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(statusColor).Shrink(0)
				})
				title := ui.Text(c, kp.Title).FontSize(13).Grow(1).MaxLines(2)
				if selected {
					title.Bold()
				}
				if !kp.Enabled {
					title.TextColor(t.TextMuted)
				}
			})
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				locator := strings.TrimSpace(kp.SourceLocator)
				if locator == "" {
					locator = "未标注出处"
				}
				ui.Text(c, locator).FontSize(11).TextColor(t.TextMuted).
					Grow(1).SingleLine()
				ui.Text(c, s.StatusLabel(kp.Status)).FontSize(11).
					TextColor(statusColor).Shrink(0).SingleLine()
				toggleLabel := "停用"
				if !kp.Enabled {
					toggleLabel = "启用"
				}
				if s.textButton(c, t, toggleLabel, "切换该考点是否参与出题", false).Clicked() {
					s.ToggleKPEnabled(kp.ID, !kp.Enabled)
				}
				if selected && s.deleteConfirmButton(c, t, confirmDeleteKPID == kp.ID, "删除该考点（需再点一次确认）").Clicked() {
					if confirmDeleteKPID == kp.ID {
						confirmDeleteKPID = ""
						s.DeleteKnowledgePoint(kp.ID)
					} else {
						confirmDeleteKPID = kp.ID
					}
				}
			})
		})
	})
}

// sidebarAddKPForm 渲染树底部的紧凑内联新增考点输入区。
func (s *AppState) sidebarAddKPForm(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Padding(8, 6).Gap(6).Children(func() {
		ui.Text(c, "新增考点").FontSize(11).Bold().TextColor(t.TextMuted)
		ui.TextInput(c, &s.NewKPTitle).Placeholder("考点标题（必填）").FillWidth()
		ui.TextInput(c, &s.NewKPSummary).Placeholder("一句话摘要（可选）").FillWidth()
		ui.TextInput(c, &s.NewKPLocator).Placeholder("出处定位（如 第 3 节）").FillWidth()
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			canAdd := !s.Busy && strings.TrimSpace(s.NewKPTitle) != ""
			if ui.PrimaryButton(c, "确认").Grow(1).Disabled(!canAdd).Clicked() {
				s.AddManualKP(s.NewKPTitle, s.NewKPSummary, s.NewKPLocator)
			}
			if ui.Button(c, "取消").Grow(1).Clicked() {
				s.ShowAddKP = false
			}
		})
	})
}

// sidebarFooter 渲染底部极简底栏：掌握摘要 + 明暗切换 + 设置入口。
func (s *AppState) sidebarFooter(c *ui.Context, t *ui.Theme) {
	mastered, _, _, total := s.KPProgress()
	summary := "Aporis"
	if total > 0 {
		summary = fmt.Sprintf("掌握 %d/%d", mastered, total)
	}
	modeLabel := "浅色"
	if s.Cfg.DarkMode {
		modeLabel = "深色"
	}

	ui.Column(c).FillWidth().Shrink(0).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
		ui.Row(c).FillWidth().Height(44).Padding(0, 10).Gap(2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, summary).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()
			if s.textButton(c, t, "扩展", "插件与自定义", s.ActiveTab == TabPlugins).Clicked() {
				s.switchTab(TabPlugins)
			}
			if s.textButton(c, t, modeLabel, "切换明暗主题", false).Clicked() {
				s.ToggleDarkMode()
			}
			if s.textButton(c, t, "设置", "设置与 agent.md", s.ActiveTab == TabSettings).Clicked() {
				s.switchTab(TabSettings)
			}
		})
	})
}

// ghostButton 是一个无框紧凑图标按钮：默认透明底，悬停浅底，按下/激活深底。
// active 为 true 时常亮按下底并把字色提到正文色（用于当前页签）。
func (s *AppState) ghostButton(c *ui.Context, t *ui.Theme, label, tooltip string, size float32, active bool) ui.Element {
	btn := ui.ButtonBase(c).Label(label).Tooltip(tooltip).Size(size, size).Radius(6)
	fg := t.TextMuted
	switch {
	case active, btn.Pressed():
		btn.Background(t.SurfacePressed)
		fg = t.Text
	case btn.Hovered():
		btn.Background(t.SurfaceHover)
		fg = t.Text
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(fg).SingleLine()
	})
	return btn
}

// textButton 是一个紧凑无框的文字按钮：只占文字宽度，悬停浅底。
func (s *AppState) textButton(c *ui.Context, t *ui.Theme, label, tooltip string, active bool) ui.Element {
	btn := ui.ButtonBase(c).Label(label).Tooltip(tooltip).Padding(3, 6).Radius(5)
	fg := t.TextMuted
	switch {
	case active, btn.Pressed():
		btn.Background(t.SurfacePressed)
		fg = t.Text
	case btn.Hovered():
		btn.Background(t.SurfaceHover)
		fg = t.Text
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(fg).SingleLine()
	})
	return btn
}

// deleteConfirmButton 是删除专用的紧凑文字按钮：默认显示「删」，
// pending 为 true 时换成警示红的「确认?」，提示再点一次才会真正删除。
func (s *AppState) deleteConfirmButton(c *ui.Context, t *ui.Theme, pending bool, tooltip string) ui.Element {
	label, fg := "删", t.TextMuted
	if pending {
		label, fg = "确认?", t.Danger
	}
	btn := ui.ButtonBase(c).Label(label).Tooltip(tooltip).Padding(3, 6).Radius(5)
	switch {
	case btn.Pressed():
		btn.Background(t.SurfacePressed)
	case btn.Hovered():
		btn.Background(t.SurfaceHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(fg).SingleLine()
	})
	return btn
}

// switchTab 切换板块；切入盲区中心与知识点速查时顺手刷新各自的数据。
func (s *AppState) switchTab(tab string) {
	if s.ActiveTab == tab {
		return
	}
	s.ActiveTab = tab
	// 状态提示属于上一个板块的操作结果，切走后不再保留。
	s.StatusBanner = ""
	switch tab {
	case tabLibrary, tabReview:
		s.loadDesk()
	case TabWeakness:
		s.RefreshWeaknesses()
	case TabQuickRef:
		s.SearchQuickRef()
	}
}

// providerLabel 返回当前模型供应商模式的中文标签。
func providerLabel(mode string) string {
	switch mode {
	case "openai":
		return "OpenAI API"
	case "ollama":
		return "本地 Ollama"
	default:
		return "Mock 离线"
	}
}

// viewContent 渲染右侧主内容区：可关闭通知条 + 当前板块页面。
func (s *AppState) viewContent(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Grow(1).FillHeight().Children(func() {
		if s.ErrorBanner != "" {
			s.viewBanner(c, t, s.ErrorBanner, t.Danger, func() { s.ErrorBanner = "" })
		}
		if s.StatusBanner != "" {
			s.viewBanner(c, t, s.StatusBanner, t.Accent, func() { s.StatusBanner = "" })
		}

		// A banner may disappear on the same frame as the next text event.
		// Keep the active page and its focused editor mounted across the change.
		ui.Box(c.Key("page-content")).Grow(1).FillWidth().Children(func() {
			switch s.ActiveTab {
			case tabLibrary, tabReview:
				s.viewLearningDesk(c, t)
			case TabWeakness:
				s.viewWeakness(c)
			case TabQuickRef:
				s.viewQuickRef(c)
			case TabPlugins:
				s.viewPlugins(c)
			case TabSettings:
				s.viewSettings(c)
			default:
				s.viewWorkbench(c)
			}
		})
	})
}

// viewBanner 渲染一条可关闭的通知条；没有通知时不创建任何元素，不占高度。
func (s *AppState) viewBanner(c *ui.Context, t *ui.Theme, text string, color ui.Color, dismiss func()) {
	ui.Column(c).FillWidth().Shrink(0).Background(color.Alpha(0.10)).Children(func() {
		ui.Row(c).FillWidth().Padding(5, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(color).Shrink(0)
			ui.Text(c, text).FontSize(12).Grow(1)
			if s.textButton(c, t, "×", "关闭提示", false).Clicked() {
				dismiss()
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(color.Alpha(0.28))
	})
}
