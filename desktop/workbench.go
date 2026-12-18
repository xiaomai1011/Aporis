package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/xiaomai1011/pedagogy-harness/core/engine"
	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// 工作台自有的视图状态：它们只属于界面，不进入 AppState（controller.go 不允许改动）。
var (
	// wbChatScroll 是对话流的滚动位置：用户没有上翻时始终跟随最新消息。
	wbChatScroll ui.ScrollState
	// wbSplitPct 是对话舞台占工作台宽度的百分比（可拖拽分隔条）。
	wbSplitPct float32 = 54
	// wbRightOpen 是右侧原课件/透视面板是否展开。
	wbRightOpen bool = true
	// wbRightTab 是右侧面板当前页签："source" 原课件 | "text" 提取文本 | "trace" Harness 透视。
	wbRightTab string = "source"
	// wbComposerMode 是底部输入坞的模式："answer" 作答 | "freeask" 自由追问。
	wbComposerMode string = "answer"
)

// wbDarkTheme 与 wbLightTheme 缓存工作台使用的两套主题，
// 避免每帧重建主题对象。
var (
	wbDarkTheme  *ui.Theme
	wbLightTheme *ui.Theme
)

func wbTheme(dark bool) *ui.Theme {
	if dark {
		if wbDarkTheme == nil {
			wbDarkTheme = aporisTheme(true)
		}
		return wbDarkTheme
	}
	if wbLightTheme == nil {
		wbLightTheme = aporisTheme(false)
	}
	return wbLightTheme
}

// viewWorkbench 渲染「学习工作台」：正中对话舞台 + 右侧可折叠可拖拽的原课件/透视面板。
// 资料与考点清单已并入左侧栏（见 main.go），这里不再有第三栏。
func (s *AppState) viewWorkbench(c *ui.Context) {
	// 兜底：即使外壳没有设置主题，工作台也使用 Aporis 主题（修复深色主按钮对比度）。
	c.SetTheme(wbTheme(s.Cfg.DarkMode))
	t := c.Theme()

	root := ui.Box(c).Fill().Background(t.Background)
	if files := root.DroppedFiles(); len(files) > 0 && !s.Busy {
		s.ImportFileAsync(files[0])
	}
	root.Children(func() {
		center := func() { s.wbCenterPane(c, t) }
		if wbRightOpen {
			ui.SplitPercent(c, &wbSplitPct, center, func() { s.wbRightPane(c, t) }).Fill()
			return
		}
		// 收起右栏后对话舞台独占整幅宽度：内容仍居中限宽，四周不留多余空白。
		ui.Column(c).Fill().AlignItems(ui.Center).Children(center)
	})
}

// ---------- 极简视觉辅助（仅本文件使用） ----------

// wbDot 是一个纯色圆点，用于状态指示。
func wbDot(c *ui.Context, color ui.Color, size float32) ui.Element {
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(color).Shrink(0)
}

// wbPill 是带语义色底的胶囊标签。
func wbPill(c *ui.Context, text string, color ui.Color) ui.Element {
	return ui.Badge(c, text).Background(color.Alpha(0.14)).TextColor(color)
}

// wbPulseDot 是一个呼吸闪烁的圆点，表示后台任务进行中。
func wbPulseDot(c *ui.Context, color ui.Color, size float32) ui.Element {
	dot := wbDot(c, color, size)
	dot.Opacity(0.4 + 0.6*dot.Loop("pulse", 900*time.Millisecond, ui.Bounce(ui.EaseInOut)))
	return dot
}

// wbTimeLabel 从 "2006-01-02 15:04:05" 中取出时分秒。
func wbTimeLabel(ts string) string {
	if len(ts) >= 8 {
		return ts[len(ts)-8:]
	}
	return ts
}

// wbSelectionCount 返回原文编辑器当前选区的字数（未选中时为 0）。
func (s *AppState) wbSelectionCount() int {
	return utf8.RuneCountInString(strings.TrimSpace(s.SelectedEditorText()))
}

// ---------- 正中：对话舞台 ----------

// wbCenterPane 渲染对话舞台：顶栏、内联改判条、居中对话流与底部悬浮输入坞。
func (s *AppState) wbCenterPane(c *ui.Context, t *ui.Theme) {
	kp, hasKP := s.SelectedKP()

	ui.Column(c).Fill().Background(t.Background).Children(func() {
		s.wbStageHeader(c, t, kp, hasKP)
		if hasKP && s.ShowManualModal {
			s.wbManualBar(c, t, kp)
		}
		s.wbChatStream(c, t)
		s.wbComposer(c, t)
	})
}

// wbStageHeader 渲染对话舞台顶栏：当前考点、状态胶囊与出题/改判/原课件动作。
func (s *AppState) wbStageHeader(c *ui.Context, t *ui.Theme, kp memory.KnowledgePoint, hasKP bool) {
	locked := s.Busy || s.SelectedKPID == ""

	ui.Column(c).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Height(44).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case s.Busy:
				wbPulseDot(c, t.Accent, 6)
			case hasKP:
				wbDot(c, statusBadgeColor(t, kp.Status), 6)
			default:
				wbDot(c, t.TextMuted, 6)
			}

			title := "未选择考点"
			if hasKP {
				title = kp.Title
			}
			ui.Text(c, title).Bold().FontSize(14).Grow(1).SingleLine()

			switch {
			case s.Busy:
				ui.Text(c, s.BusyLabel).FontSize(11).TextColor(t.Accent).Shrink(0).SingleLine()
			case !hasKP:
				ui.Text(c, "请在左侧选择一个考点").FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
			case s.PendingRetry:
				if len(s.RetryPassedSeqs) > 0 {
					wbPill(c, fmt.Sprintf("补答机会 · 已保留 %d 项 ✅", len(s.RetryPassedSeqs)), t.Warning)
				} else {
					wbPill(c, "补答机会（1 次）", t.Warning)
				}
			case s.CurrentHintLevel > 0:
				wbPill(c, fmt.Sprintf("已用 L%d 提示", s.CurrentHintLevel), t.Warning)
			default:
				wbPill(c, "独立作答", t.Success)
			}

			if s.textButton(c, t, "新对话", "为当前资料开启一条新对话（历史记录会保留）", false).
				Disabled(s.Busy || s.SelectedSourceID == "").Clicked() {
				s.StartNewSourceSession(s.SelectedSourceID)
			}
			if s.textButton(c, t, "出题", "生成或更换一道考察题", false).Disabled(locked).Clicked() {
				s.AskQuestionAsync()
			}
			if s.textButton(c, t, "改判", "人工改判掌握状态", s.ShowManualModal).
				Disabled(!hasKP).Clicked() {
				s.ShowManualModal = !s.ShowManualModal
			}
			if s.textButton(c, t, "原课件", "展开或收起右侧原课件面板", wbRightOpen).Clicked() {
				wbRightOpen = !wbRightOpen
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
	})
}

// wbManualBar 是顶栏下方的单带人工改判表单。
func (s *AppState) wbManualBar(c *ui.Context, t *ui.Theme, kp memory.KnowledgePoint) {
	ui.Column(c).FillWidth().Shrink(0).Background(t.Surface).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &s.ManualReason).Placeholder("改判理由（如：已在线下推导验证）").Grow(1)
			if ui.Button(c, "标为手动掌握").Disabled(s.Busy).Clicked() {
				s.ManualOverrideKP(kp.ID, memory.StatusManualMastered, s.ManualReason)
			}
			if ui.Button(c, "标为手动盲区").Disabled(s.Busy).Clicked() {
				s.ManualOverrideKP(kp.ID, memory.StatusManualWeakness, s.ManualReason)
			}
			if s.textButton(c, t, "取消", "收起改判", false).Clicked() {
				s.ShowManualModal = false
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
	})
}

// wbChatStream 渲染居中的编辑风对话流：消息平铺在画布上，不套卡片外框。
func (s *AppState) wbChatStream(c *ui.Context, t *ui.Theme) {
	hasMessages := false
	for i := range s.Messages {
		msg := &s.Messages[i]
		if strings.TrimSpace(msg.Body) != "" || strings.TrimSpace(msg.Title) != "" {
			hasMessages = true
			break
		}
	}
	if !hasMessages && s.StreamingText == "" {
		s.wbChatEmpty(c, t)
		return
	}

	// 用户没有上翻时始终贴住最新消息。
	if wbChatScroll.Y >= wbChatScroll.MaxY {
		wbChatScroll.Y = math.MaxFloat32
	}
	ui.Scroll(c).Grow(1).FillWidth().TrackScroll(&wbChatScroll).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(780).Padding(20, 28).Gap(18).AlignSelf(ui.Center).Children(func() {
			for i := range s.Messages {
				msg := &s.Messages[i]
				// 跳过空消息：后台任务会先入队占位，真正写入正文前不占版面。
				if strings.TrimSpace(msg.Body) == "" && strings.TrimSpace(msg.Title) == "" {
					continue
				}
				key := fmt.Sprintf("msg:%d:%s:%s", i, msg.Timestamp, msg.Role)
				switch msg.Role {
				case "user":
					s.wbUserTurn(c, t, key, msg)
				case "tutor":
					s.wbTutorTurn(c, t, key, msg)
				default:
					s.wbNoteTurn(c, t, key, msg)
				}
			}
			if s.StreamingText != "" {
				s.wbStreamingTurn(c, t)
			}
		})
	})
}

// wbUserTurn 渲染一条右对齐的柔和圆角气泡。
func (s *AppState) wbUserTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	ui.Column(c).Key(key).FillWidth().Gap(4).AlignItems(ui.End).Children(func() {
		ui.Text(c, wbTimeLabel(msg.Timestamp)+"  "+aporisRoleLabel(msg.Role)).
			FontSize(11).TextColor(t.TextMuted).SingleLine()
		ui.Column(c).MaxWidth(540).Padding(10, 14).Radius(14).Background(t.SurfaceHover).Children(func() {
			if strings.TrimSpace(msg.Title) != "" {
				ui.Text(c, msg.Title).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}
			ui.Text(c, msg.Body).FontSize(14)
		})
	})
}

// wbTutorTurn 渲染导师消息：无外框，直接把 Markdown 平铺在画布上。
func (s *AppState) wbTutorTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	ui.Column(c).Key(key).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, engine.BrandName+" · "+msg.Title).FontSize(11).
				TextColor(t.TextMuted).Grow(1).SingleLine()
			if msg.Badge != "" {
				ui.Badge(c, msg.Badge).Background(t.Accent.Alpha(0.14)).TextColor(t.Accent)
			}
			ui.Text(c, wbTimeLabel(msg.Timestamp)).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
		})
		markdown.View(c, wbSafeMarkdown(msg.Body), &msg.MD)
	})
}

// wbNoteTurn 渲染提示、判定、错误与系统消息：左侧 3px 语义色细条 + 极淡底色，无四边硬框。
func (s *AppState) wbNoteTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	accent := aporisRoleColor(t, msg.Role)
	// 未通过的裁决（盲区 / 已放弃 / 人工盲区）用琥珀警示色，通过的保持绿色。
	if msg.Role == "verdict" {
		switch msg.Badge {
		case "盲区", "已放弃", "人工盲区":
			accent = t.Warning
		default:
			accent = t.Success
		}
	}
	ui.Row(c).Key(key).FillWidth().Radius(6).Clip().Background(accent.Alpha(0.06)).Children(func() {
		ui.Box(c).Width(3).FillHeight().Background(accent).Shrink(0)
		ui.Column(c).Grow(1).Padding(10, 14).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, aporisRoleLabel(msg.Role)).FontSize(11).Bold().TextColor(accent).Shrink(0)
				ui.Text(c, msg.Title).FontSize(12).Bold().Grow(1).SingleLine()
				if msg.Badge != "" {
					ui.Badge(c, msg.Badge).Background(accent.Alpha(0.14)).TextColor(accent)
				}
				ui.Text(c, wbTimeLabel(msg.Timestamp)).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
			})
			markdown.View(c, wbSafeMarkdown(msg.Body), &msg.MD)
		})
	})
}

// ---------- Markdown 填空下划线保护（仅本文件使用） ----------

// wbSafeMarkdown 在送入 Markdown 渲染前保护填空下划线：
// 跳过围栏代码块（``` / ~~~）与行内反引号，把正文里可能被解析成强调的
// 连续 ASCII 下划线换成等长全角下划线（＿），避免
// "____（人物）提出了著名的____" 里的填空被当成加粗而消失。
// 替换规则：连续下划线长度 >= 3 时一律替换；长度为 2 且两侧都不是
// ASCII 字母数字时替换（保留 a__b、__init__ 这类写法）。
func wbSafeMarkdown(src string) string {
	if !strings.Contains(src, "_") {
		return src
	}
	lines := strings.Split(src, "\n")
	fenceChar, fenceLen := byte(0), 0
	for i, line := range lines {
		if fenceChar != 0 {
			// 围栏内部原样保留；遇到同字符且不短于开栏的围栏则闭合。
			if ch, n := wbFenceRun(line); ch == fenceChar && n >= fenceLen {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := wbFenceRun(line); ch != 0 {
			fenceChar, fenceLen = ch, n
			continue
		}
		lines[i] = wbSafeMarkdownLine(line)
	}
	return strings.Join(lines, "\n")
}

// wbFenceRun 返回该行行首（忽略缩进）的围栏字符与连续长度；不是围栏时返回 0, 0。
func wbFenceRun(line string) (byte, int) {
	s := strings.TrimLeft(line, " \t")
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return 0, 0
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return s[0], n
}

// wbSafeMarkdownLine 处理一行正文：行内反引号区间原样保留，其余位置的下划线串按规则替换。
func wbSafeMarkdownLine(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	i := 0
	for i < len(line) {
		switch line[i] {
		case '`':
			j := i
			for j < len(line) && line[j] == '`' {
				j++
			}
			n := j - i
			// 寻找等长的闭合反引号串；找不到时把该行剩余部分按代码原样保留。
			end := -1
			for k := j; k < len(line); k++ {
				if line[k] != '`' {
					continue
				}
				m := k
				for m < len(line) && line[m] == '`' {
					m++
				}
				if m-k == n {
					end = m
					break
				}
				k = m - 1
			}
			if end < 0 {
				b.WriteString(line[i:])
				return b.String()
			}
			b.WriteString(line[i:end])
			i = end
		case '_':
			j := i
			for j < len(line) && line[j] == '_' {
				j++
			}
			n := j - i
			var before, after byte
			if i > 0 {
				before = line[i-1]
			}
			if j < len(line) {
				after = line[j]
			}
			if n >= 3 || (n >= 2 && !wbIsASCIIAlnum(before) && !wbIsASCIIAlnum(after)) {
				b.WriteString(strings.Repeat("＿", n))
			} else {
				b.WriteString(line[i:j])
			}
			i = j
		default:
			b.WriteByte(line[i])
			i++
		}
	}
	return b.String()
}

// wbIsASCIIAlnum 判断一个字节是否为 ASCII 字母或数字（0 视为边界）。
func wbIsASCIIAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// wbStreamingTurn 渲染流式生成中的导师回复：无外框，带呼吸点提示。
func (s *AppState) wbStreamingTurn(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Key("msg:streaming").FillWidth().Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			wbPulseDot(c, t.Accent, 6)
			ui.Text(c, "思考与生成中…").FontSize(11).TextColor(t.TextMuted).SingleLine()
		})
		markdown.Stream(c, wbSafeMarkdown(s.StreamingText), &s.StreamingMD)
	})
}

// wbChatEmpty 是对话流的空态：没有资料时引导导入，有考点时引导出题。
func (s *AppState) wbChatEmpty(c *ui.Context, t *ui.Theme) {
	_, hasKP := s.SelectedKP()

	ui.Column(c).Grow(1).FillWidth().Padding(28).Gap(12).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(40, 40).Radius(12).Background(t.Accent.Alpha(0.14)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "A").FontSize(18).Bold().TextColor(t.Accent)
		})
		switch {
		case len(s.Sources) == 0:
			ui.Text(c, "把学习资料拖进来，开始闯关").Bold().FontSize(16)
			ui.Text(c, "支持 Markdown / TXT / PDF / Word (.docx) / 代码与截图；导入后自动抽取考点、评分细则与速查卡。").
				FontSize(13).TextColor(t.TextMuted)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.PrimaryButton(c, "导入本地文件").Disabled(s.Busy).Clicked() {
					s.OpenImportFileDialog()
				}
				if ui.Button(c, "载入示例").Disabled(s.Busy).Clicked() {
					s.LoadSampleMaterialAsync()
				}
			})
		case !hasKP:
			ui.Text(c, "在左侧选择一份资料下的考点").Bold().FontSize(16)
			ui.Text(c, "选中考点后即可出题；也可以在左侧「+考点」里手动新增。").
				FontSize(13).TextColor(t.TextMuted)
		default:
			ui.Text(c, "准备好了吗？").Bold().FontSize(16)
			ui.Text(c, "先独立作答，再按需使用 L1/L2/L3 渐进提示；系统按隐藏 Rubric 客观判定掌握度。").
				FontSize(13).TextColor(t.TextMuted)
			if ui.PrimaryButton(c, "开始出题").Disabled(s.Busy).Clicked() {
				s.AskQuestionAsync()
			}
		}
	})
}

// wbExcerptPreview 截取引用片段的前 n 个字符（按字符而非字节），用于胶囊行预览。
func wbExcerptPreview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// wbComposer 渲染底部 Lody 一体化悬浮输入坞：元信息条 + 圆角输入坞。
func (s *AppState) wbComposer(c *ui.Context, t *ui.Theme) {
	locked := s.Busy || s.SelectedKPID == ""
	freeAsk := wbComposerMode == "freeask"

	ui.Column(c).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(0, 24, 16, 24).Gap(6).Children(func() {
		// 上层单行元信息条：绝不折行。作答/闯关模式显示模型与 L1–L3 提示；
		// 自由追问模式隐藏出题专属动作，改为联网核实开关与「收进盲区」。
		ui.Row(c).FillWidth().MaxWidth(780).Gap(8).AlignItems(ui.Center).Children(func() {
			if freeAsk {
				ui.Text(c, "自由追问 · 理论与代码精讲（已关闭出题防剧透）").
					FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()

				webLabel := "联网核实：关"
				if s.EnableWebSearch {
					webLabel = "联网核实：开"
				}
				if s.textButton(c, t, webLabel, "开启后自由追问会联网核实事实，降低幻觉", s.EnableWebSearch).Clicked() {
					s.ToggleWebSearch()
				}
				if s.textButton(c, t, "收进盲区", "把当前自由追问的内容收进盲区", false).
					Disabled(s.Busy).Clicked() {
					s.SaveFreeAskWeaknessAsync()
				}
				return
			}

			meta := providerLabel(s.Cfg.ProviderMode) + " · " + s.Cfg.Model + " · " + s.ActiveRulePack().Name
			ui.Text(c, meta).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()

			hints := []struct {
				level int
				label string
			}{
				{1, "L1 定位"},
				{2, "L2 思路"},
				{3, "L3 关键"},
			}
			for _, h := range hints {
				if s.textButton(c, t, h.label, fmt.Sprintf("请求 L%d 渐进提示", h.level), s.CurrentHintLevel >= h.level).
					Disabled(locked).Clicked() {
					s.RequestHintAsync(h.level)
				}
			}
			giveUp := ui.ButtonBase(c).Label("放弃").Tooltip("放弃作答，直接看参考解析并记入盲区").
				Padding(3, 6).Radius(5).Disabled(locked)
			switch {
			case giveUp.Pressed():
				giveUp.Background(t.Danger.Alpha(0.18))
			case giveUp.Hovered():
				giveUp.Background(t.Danger.Alpha(0.10))
			}
			giveUp.Children(func() {
				ui.Text(c, "放弃").FontSize(11).TextColor(t.Danger).SingleLine()
			})
			if giveUp.Clicked() {
				s.GiveUpAsync()
			}
		})

		// 圆角输入坞
		ui.Column(c).FillWidth().MaxWidth(780).Background(t.Surface).Border(1, t.Border).
			Radius(14).Padding(10, 14).Gap(8).Children(func() {
			// 模式切换行
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				if s.textButton(c, t, "作答模式", "按隐藏 Rubric 提交作答", !freeAsk).Clicked() {
					wbComposerMode = "answer"
				}
				if s.textButton(c, t, "自由追问", "对原文片段自由提问", freeAsk).Clicked() {
					wbComposerMode = "freeask"
				}
				ui.Spacer(c)
				if n := s.wbSelectionCount(); n > 0 {
					if s.textButton(c, t, fmt.Sprintf("已选 %d 字 · 引用追问", n),
						"把选中的原文片段填入追问", false).Clicked() {
						s.FreeAskExcerpt = strings.TrimSpace(s.SelectedEditorText())
						wbComposerMode = "freeask"
					}
				}
			})

			// 自由追问不设常驻的「追问片段」输入框：仅在确有引用片段时显示一条极简胶囊行。
			if freeAsk {
				if excerpt := strings.TrimSpace(s.FreeAskExcerpt); excerpt != "" {
					ui.Row(c).FillWidth().Height(26).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "引用片段："+wbExcerptPreview(excerpt, 32)+"…").
							FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()
						if s.textButton(c, t, "×", "清除引用片段，改为无片段自由追问", false).Clicked() {
							s.FreeAskExcerpt = ""
						}
					})
				}
			}

			// 输入区：作答模式绑定答案，自由追问模式绑定问题。
			if freeAsk {
				question := ui.TextArea(c, &s.FreeAskQuestion).
					Placeholder("围绕当前资料自由追问（原理、代码函数、易混点皆可反复深挖）…").Height(68).FillWidth()
				question.OnShortcut(ui.Ctrl, ui.KeyEnter, func() {
					if !s.Busy && strings.TrimSpace(s.FreeAskQuestion) != "" {
						s.FreeAskAsync()
					}
				})
			} else {
				answerPlaceholder := "输入你的理解与推导过程，系统将按隐藏 Rubric 客观判定…"
				if s.PendingRetry {
					answerPlaceholder = "直接针对上方 ❌ 项补答即可（已 ✅ 项自动保留，无需重打）…"
				}
				answer := ui.TextArea(c, &s.AnswerInput).
					Placeholder(answerPlaceholder).
					Height(68).FillWidth()
				answer.OnShortcut(ui.Ctrl, ui.KeyEnter, func() {
					if !locked && strings.TrimSpace(s.AnswerInput) != "" {
						s.SubmitAnswerAsync()
					}
				})
			}

			// 底部动作行
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				if s.textButton(c, t, "+ 导入", "导入本地学习资料", false).Disabled(s.Busy).Clicked() {
					s.OpenImportFileDialog()
				}
				if s.textButton(c, t, "截图", "从剪贴板导入截图", false).Disabled(s.Busy).Clicked() {
					s.PasteClipboardImageAsync()
				}
				if s.textButton(c, t, "透视", "在右侧面板查看 Harness 透视",
					wbRightOpen && wbRightTab == "trace").Clicked() {
					wbRightOpen = true
					wbRightTab = "trace"
					s.ShowTrace = true
				}
				ui.Spacer(c)

				submitLabel := "提交 ↑"
				if freeAsk {
					submitLabel = "发送 ↑"
				} else if s.PendingRetry {
					submitLabel = "提交补答 ↑"
				}
				canSubmit := !locked && strings.TrimSpace(s.AnswerInput) != ""
				if freeAsk {
					canSubmit = !s.Busy && strings.TrimSpace(s.FreeAskQuestion) != ""
				}
				if ui.PrimaryButton(c, submitLabel).Disabled(!canSubmit).Clicked() {
					if freeAsk {
						s.FreeAskAsync()
					} else {
						s.SubmitAnswerAsync()
					}
				}
			})
		})
	})
}

// ---------- 右侧：可折叠满幅原课件 / 透视面板 ----------

// wbRightPane 渲染右侧面板：标签顶栏 + 零内边距的满幅主体。
func (s *AppState) wbRightPane(c *ui.Context, t *ui.Theme) {
	src, hasSrc := s.SelectedSource()
	isPDF := hasSrc && src.SourceType == ingest.TypePDF

	ui.Column(c).Fill().Background(t.Surface).Children(func() {
		// 标签顶栏
		ui.Column(c).FillWidth().Shrink(0).Children(func() {
			ui.Row(c).FillWidth().Height(44).Padding(0, 12).Gap(4).AlignItems(ui.Center).Children(func() {
				if s.textButton(c, t, "原课件", "原课件预览（PDF / 图片 / 原文）", wbRightTab == "source").Clicked() {
					wbRightTab = "source"
					if isPDF {
						s.SetPDFViewMode("pdf")
					}
				}
				if s.textButton(c, t, "提取文本", "查看抽取出的原文文本", wbRightTab == "text").Clicked() {
					wbRightTab = "text"
					if isPDF {
						s.SetPDFViewMode("text")
					}
				}
				if s.textButton(c, t, "Harness 透视", "查看上下文分区 Token、Rubric 命中与护栏轨迹", wbRightTab == "trace").Clicked() {
					wbRightTab = "trace"
					s.ShowTrace = true
				}
				ui.Spacer(c)
				if wbRightTab == "source" && s.PDFFileAvailable && s.PDFViewMode != "text" {
					if s.textButton(c, t, "‹", "上一页", false).Disabled(s.PDFPage <= 1).Clicked() {
						s.JumpPDFPage(s.PDFPage - 1)
					}
					ui.Textf(c, "%d", s.PDFPage).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
					if s.textButton(c, t, "›", "下一页", false).Clicked() {
						s.JumpPDFPage(s.PDFPage + 1)
					}
				}
				if s.textButton(c, t, "×", "收起右侧面板", false).Clicked() {
					wbRightOpen = false
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
		})

		// 满幅主体
		ui.Box(c).Grow(1).Fill().Children(func() {
			switch wbRightTab {
			case "text":
				s.wbTextBody(c, t)
			case "trace":
				s.wbTraceBody(c, t)
			default:
				s.wbSourceBody(c, t)
			}
		})
	})
}

// wbSourceBody 渲染「原课件」页签主体：PDF 内嵌视图 / 图片 / 原文编辑器。
func (s *AppState) wbSourceBody(c *ui.Context, t *ui.Theme) {
	hasText := s.SourceEditor != nil && s.SourceEditor.Buffer != nil && s.SourceEditor.Buffer.Len() > 0

	switch {
	case s.PDFFileAvailable && s.PDFViewMode != "text" && s.PDFWebView != nil:
		// 原生内嵌 PDF：不构建该元素时 MyGo 会自动隐藏 WebView
		// （切到别的板块或切到「提取文本」）。
		ui.WebView(c, s.PDFWebView).Fill()
	case s.SourceImage != nil:
		ui.Image(c, s.SourceImage).Fit(ui.Contain).Fill()
	case hasText:
		editor.View(c, s.SourceEditor).Fill()
	default:
		s.wbRightEmpty(c, t)
	}
}

// wbTextBody 渲染「提取文本」页签主体：满幅原文编辑器 + 选区操作浮条。
func (s *AppState) wbTextBody(c *ui.Context, t *ui.Theme) {
	hasText := s.SourceEditor != nil && s.SourceEditor.Buffer != nil && s.SourceEditor.Buffer.Len() > 0
	if !hasText {
		s.wbRightEmpty(c, t)
		return
	}

	ui.Column(c).Fill().Children(func() {
		editor.View(c, s.SourceEditor).Grow(1).FillWidth()
		if n := s.wbSelectionCount(); n > 0 {
			ui.Column(c).FillWidth().Shrink(0).Background(t.Surface).Children(func() {
				ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
				ui.Row(c).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "已选 %d 字", n).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()
					if s.textButton(c, t, "引用追问", "把选中的原文片段填入输入坞的追问", false).Clicked() {
						s.FreeAskExcerpt = strings.TrimSpace(s.SelectedEditorText())
						wbComposerMode = "freeask"
					}
					if s.textButton(c, t, "收进盲区", "把选中的原文片段收进盲区", false).Disabled(s.Busy).Clicked() {
						s.SaveFreeAskWeaknessAsync()
					}
				})
			})
		}
	})
}

// wbTraceBody 渲染「Harness 透视」页签主体：始终深色等宽。
func (s *AppState) wbTraceBody(c *ui.Context, t *ui.Theme) {
	bg, fg := wbTraceColors(t)
	ui.Scroll(c).Fill().Padding(14, 16).Background(bg).Children(func() {
		trace := s.LatestTraceText()
		if strings.TrimSpace(trace) == "" {
			ui.Text(c, "暂无透视记录：出题、提示或作答后，这里会显示上下文分区 Token、Rubric 命中与护栏重写轨迹。").
				FontSize(12).TextColor(fg)
			return
		}
		ui.Text(c, trace).Font("monospace").FontSize(12).TextColor(fg)
	})
}

// wbRightEmpty 是右侧面板没有可预览内容时的简洁引导。
func (s *AppState) wbRightEmpty(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Fill().Padding(24).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		if len(s.Sources) == 0 {
			ui.Text(c, "还没有资料").Bold().FontSize(14)
			ui.Text(c, "导入后这里会满幅显示原课件：PDF 直接内嵌预览，图片与文本同样原样呈现。").
				FontSize(12).TextColor(t.TextMuted)
			return
		}
		ui.Text(c, "当前资料没有可预览的原文").Bold().FontSize(14)
		ui.Text(c, "换一份资料，或切到「提取文本」查看抽取结果。").FontSize(12).TextColor(t.TextMuted)
	})
}

// wbTraceColors 返回「Harness 透视」面板的底色与文字色：始终是深色等宽风格。
func wbTraceColors(t *ui.Theme) (bg, fg ui.Color) {
	if t.Dark {
		return ui.Hex("#0B0C0F"), ui.Hex("#C9CED8")
	}
	return ui.Hex("#15171C"), ui.Hex("#D5D9E2")
}
