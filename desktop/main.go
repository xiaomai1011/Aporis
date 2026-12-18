// Aporis 桌面端（MyGo Native UI）主壳：左侧导航 + 五大板块。
package main

import (
	"fmt"
	"log"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/pedagogy-harness/core/engine"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// sidebarWidth 是左侧导航栏的固定宽度（DIP）。
const sidebarWidth = 212

// navItem 是侧栏的一个板块入口。
type navItem struct {
	tab   string
	label string
	// count 大于 0 时在右侧显示数字徽标；warn 用警示色显示。
	count int
	warn  bool
}

func main() {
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
			Width:     1360,
			Height:    840,
			MinWidth:  1080,
			MinHeight: 680,
			Content:   ui.View(st.view),
		})
		// 回填窗口引用（供文件对话框与后台任务的界面刷新使用），并绑定关闭事件释放资源。
		st.window = win
		win.OnClose(func(_ *mygo.CloseEvent) { _ = st.Close() })

		// 再次启动时不新开实例，而是把已有窗口唤到前台。
		mygo.App.OnSecondInstance(func(_ []string, _ string) {
			win.Restore()
			win.Show()
			win.Focus()
		})

		// 启动时若上次选中的资料就是 PDF，立即建好内嵌预览，
		// 让用户打开软件的第一帧就能直接看到原课件。
		if st.PDFFileAvailable && st.PDFViewMode != "text" {
			st.SetPDFViewMode("pdf")
		}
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
		s.viewSidebar(c, t)
		ui.Box(c).Width(1).FillHeight().Background(t.Border).Shrink(0)
		s.viewContent(c, t)
	})
}

// viewSidebar 渲染左侧导航栏：品牌区、五大板块入口与底部状态卡。
func (s *AppState) viewSidebar(c *ui.Context, t *ui.Theme) {
	activeWeaknesses := 0
	for _, w := range s.Weaknesses {
		if w.Status == memory.WeaknessActive {
			activeWeaknesses++
		}
	}
	items := []navItem{
		{tab: TabWorkbench, label: "学习工作台"},
		{tab: TabWeakness, label: "盲区中心", count: activeWeaknesses, warn: true},
		{tab: TabQuickRef, label: "知识点速查", count: len(s.QuickRefCards)},
		{tab: TabPlugins, label: "插件与自定义"},
		{tab: TabSettings, label: "设置与 agent.md"},
	}

	ui.Column(c).Width(sidebarWidth).Shrink(0).FillHeight().Padding(14, 12).Gap(4).
		Background(t.Surface).Children(func() {
		// 品牌区
		ui.Column(c).FillWidth().Gap(2).Padding(4, 6, 12, 6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(10, 10).Radius(5).Background(t.Accent).Shrink(0)
				ui.Text(c, engine.BrandName).Bold().FontSize(20)
			})
			ui.Text(c, engine.AppTagline).FontSize(11).TextColor(t.TextMuted)
			ui.Text(c, "v"+engine.AppVersion).FontSize(11).TextColor(t.TextMuted)
		})

		// 五大板块
		for _, it := range items {
			active := s.ActiveTab == it.tab
			row := ui.Row(c).Key("nav:"+it.tab).FillWidth().Height(36).Padding(0, 8).Gap(8).
				AlignItems(ui.Center).Radius(6).Cursor(ui.CursorPointer).
				OnClick(func() { s.switchTab(it.tab) })
			switch {
			case active:
				row.Background(t.Accent.Alpha(0.14))
			case row.Hovered():
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				bar := ui.Box(c).Width(3).Height(18).Radius(1.5).Shrink(0)
				if active {
					bar.Background(t.Accent)
				}
				label := ui.Text(c, it.label).FontSize(13).Grow(1).SingleLine()
				if active {
					label.Bold()
				}
				if it.count > 0 {
					color := t.TextMuted
					if it.warn {
						color = t.Warning
					}
					ui.Badge(c, strconv.Itoa(it.count)).Background(color.Alpha(0.16)).TextColor(color)
				}
			})
		}

		ui.Spacer(c)

		// 底部状态卡
		ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(t.Radius).
			Background(t.Background).Border(1, t.Border).Children(func() {
			ui.Text(c, providerLabel(s.Cfg.ProviderMode)).FontSize(12).Bold().SingleLine()
			ui.Text(c, "教学风格："+s.ActiveRulePack().Name).FontSize(11).TextColor(t.TextMuted).SingleLine()
			modeLabel := "切换到深色"
			if s.Cfg.DarkMode {
				modeLabel = "切换到浅色"
			}
			if ui.Button(c, modeLabel).FillWidth().Clicked() {
				s.Cfg.DarkMode = !s.Cfg.DarkMode
			}
		})
	})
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

		ui.Box(c).Grow(1).FillWidth().Children(func() {
			switch s.ActiveTab {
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
		ui.Row(c).FillWidth().Padding(8, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(color).Shrink(0)
			ui.Text(c, text).FontSize(13).Grow(1)
			if ui.Button(c, "关闭").Clicked() {
				dismiss()
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(color.Alpha(0.28))
	})
}
