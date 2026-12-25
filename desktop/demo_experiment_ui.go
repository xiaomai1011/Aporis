package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
)

// demoNoticeUIState 记录当前 AppState 实例是否已跳过首次演示提示，避免跨实例污染。
var demoNoticeUIState struct {
	owner     *AppState
	dismissed bool
}

// wbPlusMenuUIState 记录当前 AppState 实例的输入框加号菜单展开状态。
var wbPlusMenuUIState struct {
	owner *AppState
	open  bool
}

// isDemoProviderActive 返回当前已生效的供应商是否为本地离线演示（mock）模式。
// 优先以已生效的 s.provider 为准；未初始化时回退读取配置。
func (s *AppState) isDemoProviderActive() bool {
	if s == nil {
		return false
	}
	if s.provider != nil {
		if _, ok := s.provider.(*interactiveMockProvider); ok {
			return true
		}
		return strings.EqualFold(strings.TrimSpace(s.provider.Name()), "interactive-mock")
	}
	mode := strings.TrimSpace(s.Cfg.ProviderMode)
	return mode == "" || mode == "mock"
}

func (s *AppState) isDemoNoticeDismissed() bool {
	if demoNoticeUIState.owner != s {
		return false
	}
	return demoNoticeUIState.dismissed
}

func (s *AppState) dismissDemoNotice() {
	demoNoticeUIState.owner = s
	demoNoticeUIState.dismissed = true
}

func (s *AppState) isPlusMenuOpen() bool {
	if wbPlusMenuUIState.owner != s {
		return false
	}
	return wbPlusMenuUIState.open
}

func (s *AppState) setPlusMenuOpen(open bool) {
	wbPlusMenuUIState.owner = s
	wbPlusMenuUIState.open = open
}

func (s *AppState) togglePlusMenu() {
	s.setPlusMenuOpen(!s.isPlusMenuOpen())
}

// wbDemoHeaderBadge 在工作台顶栏渲染轻量演示身份标识；切换到真实模型后不显示。
func (s *AppState) wbDemoHeaderBadge(c *ui.Context, t *ui.Theme) {
	if !s.isDemoProviderActive() {
		return
	}
	badge := ui.ButtonBase(c).Label("本地演示").
		Tooltip("当前为本地离线演示模式，回复为示例且外部搜索已停用；点击前往配置真实授课模型").
		Padding(2, 7).Radius(9).Shrink(0).Background(t.Warning.Alpha(0.16))
	if badge.Hovered() {
		badge.Background(t.Warning.Alpha(0.24))
	}
	badge.Children(func() {
		ui.Text(c, "本地演示").FontSize(11).Bold().TextColor(t.Warning).SingleLine()
	})
	if badge.Clicked() {
		s.switchTab(TabSettings)
	}
	if s.isDemoNoticeDismissed() && (!wbRightOpen || s.SelectedSourceID == "") {
		if s.textButton(c, t, "连接授课模型", "前往设置接入 OpenAI 兼容 API 或本地 Ollama", false).Clicked() {
			s.switchTab(TabSettings)
		}
	}
}

// wbDemoEmptyNotice 在空白首屏展示清晰的本地演示说明、连接入口与跳过操作。
func (s *AppState) wbDemoEmptyNotice(c *ui.Context, t *ui.Theme) {
	if !s.isDemoProviderActive() || s.isDemoNoticeDismissed() {
		return
	}
	ui.Column(c).Key("demo-empty-notice").Width(440).Padding(14, 18).Gap(10).Radius(14).
		Background(t.Warning.Alpha(0.08)).Border(1, t.Warning.Alpha(0.32)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			wbPill(c, "本地演示", t.Warning)
			ui.Text(c, "当前未连接授课模型").FontSize(13).Bold().TextColor(t.Text).Grow(1).SingleLine()
		})
		ui.Text(c, "当前为离线演示模式，对话回复均为固定示例，外部搜索已停用。你可直接体验导入与本地实验，或立即连接真实授课模型。").
			FontSize(12).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, "连接授课模型").Clicked() {
				s.switchTab(TabSettings)
			}
			if s.textButton(c, t, "跳过，继续体验", "收起此提示，保留顶部本地演示标识", false).Clicked() {
				s.dismissDemoNotice()
			}
		})
	})
}

// wbDemoStageBanner 在打开资料后的聊天区顶部展示本地演示提示条；跳过或切真实模型后自动隐藏。
func (s *AppState) wbDemoStageBanner(c *ui.Context, t *ui.Theme) {
	if !s.isDemoProviderActive() || s.isDemoNoticeDismissed() || len(s.Sources) == 0 {
		return
	}
	s.wbBarFrame(c, t, t.Warning, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			wbPill(c, "本地演示", t.Warning).Shrink(0)
			ui.Text(c, "当前为本地演示模式，以下回复为固定示例，外部搜索已停用。").
				FontSize(12).TextColor(t.Text).Grow(1).MaxLines(2)
			if ui.Button(c, "连接授课模型").Clicked() {
				s.switchTab(TabSettings)
			}
			if s.textButton(c, t, "跳过", "收起此提示，保留顶部本地演示标识", false).Clicked() {
				s.dismissDemoNotice()
			}
		})
	})
}

// wbTutorDisplayTitle 返回导师消息在聊天流中展示的身份署名。
// 本地演示模式下避免用「私人老师」冒充已接入的真实授课模型。
func (s *AppState) wbTutorDisplayTitle(msg *ChatMessage) string {
	title := strings.TrimSpace(msg.Title)
	if !s.isDemoProviderActive() {
		return msg.Title
	}
	if strings.HasPrefix(strings.TrimSpace(msg.Body), "本机实验已完成") ||
		strings.HasPrefix(strings.TrimSpace(msg.Body), "这段代码未能运行") {
		return "本地实验"
	}
	switch title {
	case "", "私人老师", "导师":
		return "本地演示 · 示例回复"
	case "课程导览":
		return "课程导览 · 本地演示"
	default:
		return title + " · 本地演示"
	}
}

// wbComposerPlusMenu 渲染输入框「+」展开菜单：整合资料导入、截图与已有本地实验样例。
// 样例只填入可编辑草稿，绝不覆盖已有草稿，也绝不自动发送。
func (s *AppState) wbComposerPlusMenu(c *ui.Context, t *ui.Theme, onDraftFilled func()) {
	accent := learningAccent(t, s.Cfg.DarkMode)
	hasDraft := s.FreeAskQuestion != ""
	expDisabled := s.Busy || !s.studying() || hasDraft || s.deskBlocked()

	note := "本地实验点选后仅填入可编辑草稿，不会自动发送；无需安装 Python。"
	noteColor := t.TextMuted
	if !s.studying() {
		note = "请先打开一份学习资料，再将本地实验样例填入输入框。"
		noteColor = accent
	} else if hasDraft {
		note = "输入框已有草稿，为避免覆盖请先发送或清空后再填入实验样例。"
		noteColor = accent
	} else if s.Busy {
		note = "当前正在处理中，请稍候再填入实验样例。"
	}

	ui.Column(c).Key("composer-plus-menu").FillWidth().Padding(10, 12).Gap(7).Radius(10).
		Background(t.Background).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "资料").FontSize(11).Bold().TextColor(t.TextMuted).Shrink(0).SingleLine()
			if ui.Button(c, "导入本地文件").Disabled(s.Busy).Clicked() {
				s.setPlusMenuOpen(false)
				s.OpenImportFileDialog()
			}
			if ui.Button(c, "粘贴截图").Disabled(s.Busy).Clicked() {
				s.setPlusMenuOpen(false)
				s.PasteClipboardImageAsync()
			}
			ui.Spacer(c)
			if s.textButton(c, t, "×", "收起菜单", false).Clicked() {
				s.setPlusMenuOpen(false)
			}
		})
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "本地实验").FontSize(11).Bold().TextColor(accent).Shrink(0).SingleLine()
			if ui.Button(c, "Wine 分类对比").Disabled(expDisabled).Clicked() {
				s.setPlusMenuOpen(false)
				s.draftExperiment(false)
				if onDraftFilled != nil {
					onDraftFilled()
				}
			}
			if ui.Button(c, "试几行代码").Disabled(expDisabled).Clicked() {
				s.setPlusMenuOpen(false)
				s.draftExperiment(true)
				if onDraftFilled != nil {
					onDraftFilled()
				}
			}
		})
		ui.Text(c, note).FontSize(11).TextColor(noteColor).MaxLines(2)
	})
}

// ---------- 已保存实验输出的结构化摘要与易读展示 ----------

type experimentSummary struct {
	ran        bool
	skipped    bool
	dataset    string
	kValue     string
	seedValue  string
	splitValue string
	skipReason string
	highlights []string
	lines      []experimentDetailLine
}

type experimentDetailLine struct {
	label string
	value string
}

var (
	expKValueRe        = regexp.MustCompile(`(?i)\bk\s*=\s*(\d+)`)
	expSeedValueRe     = regexp.MustCompile(`(?i)(?:随机种子|seed)\s*(?:=|:|：)?\s*(-?\d+)`)
	expTrainTestPctRe  = regexp.MustCompile(`训练集[（(]\s*(\d+%)\s*[）)][^。\n]*测试集[（(]\s*(\d+%)\s*[）)]`)
	expTrainTestCntRe  = regexp.MustCompile(`训练\s*(\d+)\s*个[，,]\s*测试\s*(\d+)\s*个`)
	expSplitRatioRe    = regexp.MustCompile(`(\d+%\s*/\s*\d+%)`)
	expFixedSampleRe   = regexp.MustCompile(`固定\s*(\d+)\s*个训练样本`)
	expSkipReasonColon = regexp.MustCompile(`^(?:未运行|本地工具未完成|本地统计未完成)[：:。]\s*(.+)$`)
)

// parseExperimentSummary 严格仅从已保存的 msg.Study.Experiment 原文提取状态、
// 实际参数、种子、划分与未运行原因，绝不从学生提问猜测或补全默认值。
func parseExperimentSummary(raw string) experimentSummary {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return experimentSummary{}
	}
	var sum experimentSummary
	switch {
	case strings.HasPrefix(trimmed, "未运行"),
		strings.HasPrefix(trimmed, "本地工具未完成"),
		strings.HasPrefix(trimmed, "本地统计未完成"):
		sum.skipped = true
	case strings.HasPrefix(trimmed, "已本地"):
		sum.ran = true
	}

	rawLines := strings.Split(trimmed, "\n")
	sum.lines = make([]experimentDetailLine, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if idx := strings.Index(line, "："); idx > 0 && idx <= 24 {
			sum.lines = append(sum.lines, experimentDetailLine{
				label: strings.TrimSpace(line[:idx]),
				value: strings.TrimSpace(line[idx+len("："):]),
			})
		} else {
			sum.lines = append(sum.lines, experimentDetailLine{value: line})
		}
	}

	if sum.skipped {
		sum.skipReason = extractExperimentSkipReason(trimmed)
		return sum
	}

	// 仅在实验已运行（非未运行）时，从保存的实测输出里提取实际执行参数。
	switch {
	case strings.Contains(trimmed, "UCI Wine") || strings.Contains(trimmed, "Wine 数据集"):
		sum.dataset = "UCI Wine"
	case strings.Contains(trimmed, "固定 4 个训练样本"):
		sum.dataset = "固定 4 样本"
	case strings.HasPrefix(trimmed, "已本地计算欧氏距离"):
		sum.dataset = "欧氏距离"
	case strings.HasPrefix(trimmed, "已本地统计"):
		sum.dataset = "总体统计"
	case strings.HasPrefix(trimmed, "已本地验算"):
		sum.dataset = "算式验算"
	}

	if m := expKValueRe.FindStringSubmatch(trimmed); len(m) == 2 {
		sum.kValue = "k=" + m[1]
	}
	if m := expSeedValueRe.FindStringSubmatch(trimmed); len(m) == 2 {
		sum.seedValue = m[1]
	}
	sum.splitValue = extractExperimentSplit(trimmed)

	for _, dl := range sum.lines {
		switch dl.label {
		case "未标准化", "标准化后", "对比":
			sum.highlights = append(sum.highlights, dl.label+"："+dl.value)
		}
	}
	if len(sum.highlights) == 0 && (strings.HasPrefix(trimmed, "已本地验算") ||
		strings.HasPrefix(trimmed, "已本地计算欧氏距离") || strings.HasPrefix(trimmed, "已本地统计")) {
		if first, _, ok := strings.Cut(trimmed, "。"); ok && strings.TrimSpace(first) != "" {
			sum.highlights = append(sum.highlights, strings.TrimSpace(first)+"。")
		}
	}
	return sum
}

func extractExperimentSkipReason(trimmed string) string {
	firstLine := trimmed
	if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
		firstLine = strings.TrimSpace(firstLine[:nl])
	}
	if idx := strings.Index(firstLine, "原因："); idx >= 0 {
		rest := strings.TrimSpace(firstLine[idx+len("原因："):])
		if dot := strings.Index(rest, "。"); dot > 0 {
			return strings.TrimSpace(rest[:dot])
		}
		return rest
	}
	if m := expSkipReasonColon.FindStringSubmatch(firstLine); len(m) == 2 {
		rest := strings.TrimSpace(m[1])
		if dot := strings.Index(rest, "。"); dot > 0 {
			return strings.TrimSpace(rest[:dot])
		}
		return rest
	}
	if dot := strings.Index(firstLine, "。"); dot > 0 {
		return strings.TrimSpace(firstLine[:dot])
	}
	return firstLine
}

func extractExperimentSplit(trimmed string) string {
	var pct, cnt string
	if m := expTrainTestPctRe.FindStringSubmatch(trimmed); len(m) == 3 {
		pct = m[1] + "/" + m[2]
	} else if m := expSplitRatioRe.FindStringSubmatch(trimmed); len(m) == 2 {
		pct = strings.ReplaceAll(m[1], " ", "")
	}
	if m := expTrainTestCntRe.FindStringSubmatch(trimmed); len(m) == 3 {
		cnt = fmt.Sprintf("训练 %s / 测试 %s", m[1], m[2])
	}
	switch {
	case pct != "" && cnt != "":
		return pct + "（" + cnt + "）"
	case pct != "":
		return pct
	case cnt != "":
		return cnt
	}
	if m := expFixedSampleRe.FindStringSubmatch(trimmed); len(m) == 2 {
		return "固定 " + m[1] + " 个训练样本"
	}
	return ""
}

// wbExperimentCard 渲染保存在消息里的本地实验实测摘要与可展开原始记录。
func (s *AppState) wbExperimentCard(c *ui.Context, t *ui.Theme, msg *ChatMessage) {
	if msg == nil || msg.Study == nil || strings.TrimSpace(msg.Study.Experiment) == "" {
		return
	}
	sum := parseExperimentSummary(msg.Study.Experiment)
	borderColor := t.Border
	if sum.skipped {
		borderColor = t.Warning.Alpha(0.45)
	} else if sum.ran {
		borderColor = t.Success.Alpha(0.35)
	}

	ui.Column(c).FillWidth().Background(t.Surface).Border(1, borderColor).
		Radius(10).Padding(10, 14).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			switch {
			case sum.skipped:
				wbPill(c, "实验未运行", t.Warning)
			case sum.ran:
				wbPill(c, "已本地运行", t.Success)
			default:
				wbPill(c, "实验记录", t.TextMuted)
			}
			if sum.dataset != "" {
				wbPill(c, "数据 "+sum.dataset, t.TextMuted)
			}
			if sum.kValue != "" {
				wbPill(c, "参数 "+sum.kValue, learningAccent(t, s.Cfg.DarkMode))
			}
			if sum.seedValue != "" {
				wbPill(c, "种子 "+sum.seedValue, learningAccent(t, s.Cfg.DarkMode))
			}
			if sum.splitValue != "" {
				wbPill(c, "划分 "+sum.splitValue, t.TextMuted)
			}
			ui.Spacer(c)
			label := "查看实验记录"
			if msg.experimentOpen {
				label = "收起实验记录"
			}
			if ui.Button(c, label).Clicked() {
				msg.experimentOpen = !msg.experimentOpen
			}
		})

		if sum.skipped && sum.skipReason != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Text(c, "未运行原因：").FontSize(12).Bold().TextColor(t.Warning).Shrink(0).SingleLine()
				ui.Text(c, sum.skipReason).FontSize(12).TextColor(t.Text).Grow(1)
			})
		} else if len(sum.highlights) > 0 && !msg.experimentOpen {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for _, h := range sum.highlights {
					ui.Text(c, h).FontSize(12).TextColor(t.TextMuted)
				}
			})
		}

		if msg.experimentOpen {
			ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				for _, dl := range sum.lines {
					if dl.label != "" {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
							ui.Text(c, dl.label+"：").FontSize(12).Bold().TextColor(t.TextMuted).Shrink(0).SingleLine()
							ui.Text(c, dl.value).FontSize(12).TextColor(t.Text).Grow(1)
						})
					} else {
						ui.Text(c, dl.value).FontSize(12).TextColor(t.Text)
					}
				}
			})
		}
	})
}

// settingsWebSearchProviderLabel 返回搜索源值的中文名称，用于在演示模式下清晰展示保留的真实配置。
func settingsWebSearchProviderLabel(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "auto":
		return "自动 auto"
	case "wikipedia":
		return "维基百科"
	case "duckduckgo":
		return "DuckDuckGo"
	case "tavily":
		return "Tavily"
	case "bocha":
		return "博查"
	case "off":
		return "关闭"
	default:
		return strings.TrimSpace(provider)
	}
}
