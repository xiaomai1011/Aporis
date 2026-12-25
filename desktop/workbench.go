package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

// 工作台自有的视图状态：它们只属于界面，不进入 AppState（controller.go 不允许改动）。
var (
	// wbChatScroll 是对话流的滚动位置。
	wbChatScroll ui.ScrollState
	// wbChatFollowEnd 记录用户当前是否贴在对话流底部；只有显式跳转或内容/高度增长时才自动贴底，
	// 绝不在空闲帧覆写 wbChatScroll.Y，以免中断 MyGo 鼠标滚轮平滑滚动动画。
	wbChatFollowEnd  bool = true
	wbChatJumpBottom bool = true
	wbChatLastMaxY   float32
	wbChatLastSig    wbChatScrollSig
	wbChatSigReady   bool
	// wbSplitPct 是对话舞台占工作台宽度的百分比（可拖拽分隔条）。
	wbSplitPct float32 = 54
	// wbRightOpen 是右侧原课件/透视面板是否展开。
	wbRightOpen bool
	// wbRightTab 是右侧面板当前页签：原课件、提取文本、笔记、透视或学习档案。
	wbRightTab string = "source"
	// wbComposerMode 只在练习中临时切换提问和作答。
	wbComposerMode string = "auto"
	// wbShowDebriefItems 是讲评页是否展开逐题明细：默认关闭，首屏先看成绩、瓶颈与 1 个主动作。
	wbShowDebriefItems bool
	// wbFollowupNoteDraft 是当前题「待追问小记」的单行草稿。
	wbFollowupNoteDraft string
	// wbShowHypothesisInput 是是否展开「我来纠正错因」的单行输入框。
	wbShowHypothesisInput bool
	// wbAppealOpenItemID 是哪道讲评题展开了「我觉得判错了」申诉输入框。
	wbAppealOpenItemID string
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
		s.wbDemoStageBanner(c, t)
		if hasKP && s.ShowManualModal && s.studying() {
			s.wbManualBar(c, t, kp)
		}
		s.wbTaskBars(c, t)
		pinCard := s.wbHasActiveQuestionCard() && s.wbTutorLiveActivity()
		if pinCard {
			ui.Column(c).FillWidth().Shrink(0).Padding(10, 28, 0, 28).AlignItems(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(780).Children(func() {
					s.wbActiveQuestionCard(c, t)
				})
			})
		}
		s.wbChatStream(c, t)
		s.wbComposer(c, t)
	})
}

// ---------- 轻量任务条：恢复 / 推荐 / 活动导航 / 求助边界 / 讲评 ----------

// wbActiveTutorActivity 返回是否存在「进行中」的私人老师活动（可作答、可求助）。
func (s *AppState) wbActiveTutorActivity() bool {
	return s.ActiveActivity != nil && s.ActiveActivity.Lifecycle == memory.LifecycleActive
}

// wbTutorLiveActivity 返回是否存在进行中或已交卷待批改的私人老师活动。
func (s *AppState) wbTutorLiveActivity() bool {
	if s.ActiveActivity == nil {
		return false
	}
	switch s.ActiveActivity.Lifecycle {
	case memory.LifecycleActive, memory.LifecycleSubmitted:
		return true
	default:
		return false
	}
}

// wbItemOriginLabel 把题目来源翻译成学生能懂的小标。
func wbItemOriginLabel(origin memory.ItemOrigin) string {
	switch origin {
	case memory.OriginSourceOriginal:
		return "资料原题"
	case memory.OriginAIVariant:
		return "针对性变题"
	case memory.OriginAINew:
		return "自编新题"
	default:
		return ""
	}
}

// wbVerificationLabel 把联网核实级别翻译成中文标签。
func wbVerificationLabel(level memory.VerificationLevel) string {
	switch level {
	case memory.VerifySourceFound:
		return "搜到相关来源"
	case memory.VerifyBodyVerified:
		return "正文直接支持"
	case memory.VerifyMaterialDerived:
		return "资料推导"
	case memory.VerifyInsufficientOrConflict:
		return "证据不足或存在冲突"
	default:
		return "未核实"
	}
}

// wbIndependenceLabel 把能力证据的独立性翻译成中文标签。
func wbIndependenceLabel(ev memory.TargetEvidence) string {
	switch ev.Independence {
	case memory.IndepIndependent:
		return "独立通过"
	case memory.IndepAssisted:
		return "求助通过"
	case memory.IndepGuessUnverified:
		return "猜对待验证"
	case memory.IndepRetry:
		return "补答通过"
	default:
		if ev.Passed {
			return "已通过"
		}
		return "未通过"
	}
}

// wbHypothesisLabel 把错因假设状态翻译成中文标签。
func wbHypothesisLabel(status memory.HypothesisStatus) string {
	switch status {
	case memory.HypothesisProposed:
		return "待你确认"
	case memory.HypothesisConfirmed:
		return "已确认"
	case memory.HypothesisRefuted:
		return "你已纠正"
	default:
		return "已归档"
	}
}

// wbTaskBars 按需渲染紧贴顶栏下方的轻量任务条；没有任何任务条时零占用。
func (s *AppState) wbTaskBars(c *ui.Context, t *ui.Theme) {
	if s.studying() {
		s.wbStudyBar(c, t)
		return
	}
	if s.TutorResumeAvailable && (s.ActiveActivity == nil || s.ActiveActivity.Lifecycle != memory.LifecycleGraded) {
		s.wbResumeBar(c, t)
	}
	if s.wbTutorLiveActivity() {
		s.wbActivityBar(c, t)
	} else if s.LatestExamDebrief == nil && (s.ActiveActivity == nil || s.ActiveActivity.Lifecycle != memory.LifecycleGraded) {
		if s.LatestRecommendation != nil {
			s.wbRecommendBar(c, t)
		} else if s.SelectedTargetID != "" {
			s.wbTargetQuickBar(c, t)
		}
	}
	if s.PendingHelpConfirm {
		s.wbHelpBoundaryBar(c, t)
	}
	if strings.TrimSpace(s.PendingClarification) != "" {
		s.wbClarifyBar(c, t)
	}
	s.wbHypothesisBar(c, t)
	if s.LatestExamDebrief != nil {
		s.wbDebriefCard(c, t)
	}
}

// wbTargetQuickBar 是选中学习目标后的极简兜底入口条：确保导入资料或选中目标后始终能找到教学/变题动作。
func (s *AppState) wbTargetQuickBar(c *ui.Context, t *ui.Theme) {
	s.wbBarFrame(c, t, t.Accent, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "下一步：先学后练、直接摸底、换道变题，或出一份整卷").FontSize(12).Grow(1).SingleLine()
			if ui.Button(c, "先学后练").Disabled(s.Busy).Clicked() {
				s.ExplainSelectedTargetAsync(false)
			}
			if ui.Button(c, "直接摸底").Disabled(s.Busy).Clicked() {
				s.StartSingleDiagnosticAsync(true)
			}
			if ui.Button(c, "换道变题").Disabled(s.Busy).Clicked() {
				s.StartSinglePracticeAsync(true)
			}
			if ui.Button(c, "出卷").Disabled(s.Busy).Clicked() {
				s.ActiveTab = TabQuickRef
			}
		})
	})
}

// wbBarFrame 是任务条的统一外框：极淡语义色底 + 1px 分隔线，无硬边框。
func (s *AppState) wbBarFrame(c *ui.Context, t *ui.Theme, color ui.Color, body func()) {
	ui.Column(c).FillWidth().Shrink(0).Background(color.Alpha(0.06)).Children(func() {
		ui.Column(c).FillWidth().Padding(8, 16).Gap(6).Children(body)
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
	})
}

// wbResumeBar 渲染「继续上次」恢复条。
func (s *AppState) wbResumeBar(c *ui.Context, t *ui.Theme) {
	s.wbBarFrame(c, t, t.Accent, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "继续上次："+s.TutorResumeSummary).FontSize(12).Grow(1)
			if ui.Button(c, "继续上次").Disabled(s.Busy).Clicked() {
				s.ResumeLastActivityAsync()
			}
		})
	})
}

// wbRecommendBar 渲染「为什么现在学它」推荐条：1 句人话 + 1 个主动作 + 轻量自主切换。
func (s *AppState) wbRecommendBar(c *ui.Context, t *ui.Theme) {
	rec := s.LatestRecommendation
	s.wbBarFrame(c, t, t.Accent, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rec.WhyNow).FontSize(12).Grow(1)
			if ui.PrimaryButton(c, "先学后练").Disabled(s.Busy).Clicked() {
				s.ExplainSelectedTargetAsync(false)
			}
		})
		if strings.TrimSpace(rec.LastPerformanceSummary) != "" {
			ui.Text(c, "上次表现："+rec.LastPerformanceSummary).FontSize(11).TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			if s.textButton(c, t, "直接摸底", "跳过讲解，直接用资料原题摸清底子", false).
				Disabled(s.Busy).Clicked() {
				s.StartSingleDiagnosticAsync(true)
			}
			if s.textButton(c, t, "换道变题", "换一道针对性变题再练一次", false).
				Disabled(s.Busy).Clicked() {
				s.StartSinglePracticeAsync(true)
			}
			if s.textButton(c, t, "跳过", "先不学这个目标", false).Disabled(s.Busy).Clicked() {
				s.SwitchTeachingModeAsync("跳过")
			}
			if s.textButton(c, t, "今天不练了", "今天到此为止", false).Disabled(s.Busy).Clicked() {
				s.SwitchTeachingModeAsync("今天不练了")
			}
			ui.Spacer(c)
			if s.textButton(c, t, "出卷", "去知识点库出一份整卷", false).Clicked() {
				s.ActiveTab = TabQuickRef
			}
		})
	})
}

// wbActivityBar 渲染活动 / 整卷答题导航条：题号切换 + 来源小标 + 紧凑待追问小条。
func (s *AppState) wbActivityBar(c *ui.Context, t *ui.Theme) {
	activity := s.ActiveActivity
	submitted := activity.Lifecycle == memory.LifecycleSubmitted
	exam := isExamActivity(*activity)
	multi := len(s.ActiveItems) > 1

	s.wbBarFrame(c, t, t.Accent, func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, activity.Title).FontSize(12).Bold().Shrink(0).SingleLine()
			for i := range s.ActiveItems {
				item := &s.ActiveItems[i]
				mark := ""
				switch {
				case item.ItemStatus == memory.ItemSkipped:
					mark = "跳过"
				case item.ItemStatus == memory.ItemAnswered:
					mark = "✓已答"
				case item.FlaggedUnsure:
					mark = "?没把握"
				}
				label := fmt.Sprintf("%d", item.Seq)
				if mark != "" {
					label = fmt.Sprintf("%d %s", item.Seq, mark)
				}
				if s.textButton(c, t, label, "切到第 "+label+" 题", i == s.CurrentItemIndex).
					Disabled(s.Busy).Clicked() {
					s.SelectExamItem(i)
				}
			}
			if label := wbItemOriginLabel(s.wbCurrentItemOrigin()); label != "" {
				wbPill(c, label, t.TextMuted)
			}
			ui.Spacer(c)
			if s.textButton(c, t, "没把握", "标记这道题没把握，交卷后再讲", false).
				Disabled(s.Busy || submitted).Clicked() {
				s.ToggleActiveItemUnsure()
			}
			if s.textButton(c, t, "跳过", "跳过这道题", false).
				Disabled(s.Busy || submitted).Clicked() {
				s.SkipActiveItem()
			}
			if submitted {
				if ui.Button(c, "恢复批改").Disabled(s.Busy).Clicked() {
					s.ResumeActiveExamGradingAsync()
				}
			} else if multi || exam {
				if ui.PrimaryButton(c, "交卷讲评").Disabled(s.Busy).Clicked() {
					s.SubmitActiveExamAsync()
				}
			}
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &wbFollowupNoteDraft).Placeholder("记个问题，交卷后再问…").Grow(1)
			if ui.Button(c, "记下").Disabled(s.Busy).Clicked() {
				s.SaveActiveItemFollowupNote(wbFollowupNoteDraft)
				wbFollowupNoteDraft = ""
			}
		})
	})
}

// wbCurrentItemOrigin 返回当前题的题目来源（优先冻结快照，其次题位记录）。
func (s *AppState) wbCurrentItemOrigin() memory.ItemOrigin {
	if s.ActiveSnapshot != nil && s.ActiveSnapshot.ItemOrigin != "" {
		return s.ActiveSnapshot.ItemOrigin
	}
	if s.CurrentItemIndex >= 0 && s.CurrentItemIndex < len(s.ActiveItems) {
		return s.ActiveItems[s.CurrentItemIndex].ItemOrigin
	}
	return ""
}

// wbHelpBoundaryBar 渲染求助边界确认条：看提示 / 先记下交卷再讲 / 取消。
func (s *AppState) wbHelpBoundaryBar(c *ui.Context, t *ui.Theme) {
	s.wbBarFrame(c, t, t.Warning, func() {
		ui.Text(c, s.PendingHelpPrompt).FontSize(12)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			confirmLabel := "现在看提示"
			if s.PendingHelpKind == "source_reveal" {
				confirmLabel = "确认查看原课件"
			}
			if ui.PrimaryButton(c, confirmLabel).Disabled(s.Busy).Clicked() {
				s.ConfirmPendingHelpAsync()
			}
			if ui.Button(c, "先记下，交卷再讲").Disabled(s.Busy).Clicked() {
				s.DeferPendingHelpAsync()
			}
			if s.textButton(c, t, "取消", "这次不求助", false).Disabled(s.Busy).Clicked() {
				s.CancelPendingHelp()
			}
		})
	})
}

// wbClarifyBar 渲染改口澄清条：只显示一句澄清，不加任何操作。
func (s *AppState) wbClarifyBar(c *ui.Context, t *ui.Theme) {
	s.wbBarFrame(c, t, t.Accent, func() {
		ui.Text(c, s.PendingClarification).FontSize(12)
	})
}

// wbLatestProposedHypothesis 返回最新一条待确认的错因推测。
func (s *AppState) wbLatestProposedHypothesis() (memory.ErrorHypothesis, bool) {
	for i := len(s.ActiveHypotheses) - 1; i >= 0; i-- {
		if s.ActiveHypotheses[i].Status == memory.HypothesisProposed {
			return s.ActiveHypotheses[i], true
		}
	}
	return memory.ErrorHypothesis{}, false
}

// wbHypothesisBar 渲染错因假设纠偏条：确认或由学生亲自纠正。
func (s *AppState) wbHypothesisBar(c *ui.Context, t *ui.Theme) {
	h, ok := s.wbLatestProposedHypothesis()
	if !ok {
		return
	}
	s.wbBarFrame(c, t, t.Warning, func() {
		ui.Text(c, "我猜你卡在这里："+h.Description).FontSize(12)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, "对，是这个原因").Disabled(s.Busy).Clicked() {
				wbShowHypothesisInput = false
				s.CorrectHypothesisAsync(h.ID, memory.HypothesisConfirmed, "")
			}
			if s.textButton(c, t, "不是，我来纠正", "展开输入框，亲自写下真实原因", wbShowHypothesisInput).
				Disabled(s.Busy).Clicked() {
				wbShowHypothesisInput = !wbShowHypothesisInput
			}
		})
		if wbShowHypothesisInput {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &s.HypothesisCorrection).Placeholder("写下你真实卡住的原因…").Grow(1)
				if ui.Button(c, "提交纠正").Disabled(s.Busy).Clicked() {
					s.CorrectHypothesisAsync(h.ID, memory.HypothesisRefuted, s.HypothesisCorrection)
					wbShowHypothesisInput = false
				}
			})
		}
	})
}

// wbDebriefCard 渲染交卷讲评卡片：首屏只看成绩、覆盖与 1 个主动作，逐题明细按需展开。
func (s *AppState) wbDebriefCard(c *ui.Context, t *ui.Theme) {
	d := s.LatestExamDebrief

	ui.Column(c).FillWidth().Shrink(0).Background(t.Surface).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 16).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "本卷成绩 %.1f / %.1f", d.ScoreEarned, d.ScoreTotal).
					FontSize(15).Bold().Shrink(0).SingleLine()
				if d.IndependentExam {
					wbPill(c, "独立完成", t.Success)
				} else if d.Helped {
					wbPill(c, "含帮助题", t.Warning)
				}
				ui.Spacer(c)
				if s.textButton(c, t, "收起讲评", "收起这份讲评", false).Clicked() {
					s.LatestExamDebrief = nil
					wbShowDebriefItems = false
					wbAppealOpenItemID = ""
				}
			})
			ui.Text(c, fmt.Sprintf("覆盖：计划 %d 题 · 实答 %d 题 · 跳过 %d 题 · 未测 %d 题",
				d.Coverage.PlannedCount, d.Coverage.AnsweredCount,
				d.Coverage.SkippedCount, d.Coverage.UntestedCount)).
				FontSize(11).TextColor(t.TextMuted)
			if strings.TrimSpace(d.DenominatorExplanation) != "" {
				ui.Text(c, d.DenominatorExplanation).FontSize(11).TextColor(t.TextMuted)
			}
			if strings.TrimSpace(d.HelpImpactSummary) != "" {
				ui.Text(c, d.HelpImpactSummary).FontSize(11).TextColor(t.TextMuted)
			}
			if strings.TrimSpace(d.TopBottleneck) != "" {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "最值得处理的问题："+d.TopBottleneck).FontSize(12).Grow(1)
					if ui.PrimaryButton(c, "针对失分出变题").Disabled(s.Busy).Clicked() {
						s.StartTargetedFollowUpFromExamAsync()
					}
				})
			}
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				if s.textButton(c, t, "导出空白卷", "导出不含答案的空白卷", false).
					Disabled(s.Busy).Clicked() {
					s.ExportActiveExamMarkdown(false)
				}
				if s.textButton(c, t, "导出解析卷", "导出含答案与解析的整卷", false).
					Disabled(s.Busy).Clicked() {
					s.ExportActiveExamMarkdown(true)
				}
				ui.Spacer(c)
				if s.textButton(c, t, "展开逐题明细", "展开查看每道题的原答、反馈与出处", wbShowDebriefItems).Clicked() {
					wbShowDebriefItems = !wbShowDebriefItems
				}
			})

			if wbShowDebriefItems {
				ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
				for i := range d.Items {
					s.wbDebriefItem(c, t, &d.Items[i])
				}
				if strings.TrimSpace(s.AppealStatusNote) != "" {
					ui.Text(c, s.AppealStatusNote).FontSize(11).TextColor(t.TextMuted)
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
	})
}

// wbDebriefItem 渲染讲评里的单题明细：得分、原答、反馈/解析/出处与极简申诉入口。
func (s *AppState) wbDebriefItem(c *ui.Context, t *ui.Theme, it *pedagogy.ExamDebriefItem) {
	ui.Column(c).FillWidth().Gap(4).Padding(6, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "第 %d 题", it.Seq).FontSize(12).Bold().Shrink(0).SingleLine()
			if strings.TrimSpace(it.TargetTitle) != "" {
				ui.Text(c, it.TargetTitle).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()
			}
			if label := wbItemOriginLabel(it.ItemOrigin); label != "" {
				wbPill(c, label, t.TextMuted)
			}
			if it.PendingReview {
				wbPill(c, "复核中", t.Warning)
			}
			if it.FlaggedUnsure {
				wbPill(c, "没把握", t.Warning)
			}
			ui.Textf(c, "%.1f / %.1f", it.EarnedScore, it.MaxScore).FontSize(11).Shrink(0).SingleLine()
		})
		if strings.TrimSpace(it.Question) != "" {
			ui.Text(c, it.Question).FontSize(12)
		}
		if strings.TrimSpace(it.RawAnswer) != "" {
			ui.Text(c, "你的作答："+it.RawAnswer).FontSize(11).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(it.Feedback) != "" {
			ui.Text(c, "反馈："+it.Feedback).FontSize(11)
		}
		if strings.TrimSpace(it.Analysis) != "" {
			ui.Text(c, "解析："+it.Analysis).FontSize(11).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(it.SourceCitation) != "" {
			ui.Text(c, "出处："+it.SourceCitation).FontSize(11).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(it.FollowupNote) != "" {
			ui.Text(c, "待追问笔记："+it.FollowupNote).FontSize(11).TextColor(t.Accent)
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if s.textButton(c, t, "我觉得判错了", "展开输入框，提交复核", wbAppealOpenItemID == it.ItemID).Clicked() {
				if wbAppealOpenItemID == it.ItemID {
					wbAppealOpenItemID = ""
				} else {
					wbAppealOpenItemID = it.ItemID
				}
			}
		})
		if wbAppealOpenItemID == it.ItemID {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &s.AppealReasonInput).Placeholder("哪里判错了？一句话说清理由…").Grow(1)
				if ui.Button(c, "提交复核").Disabled(s.Busy).Clicked() {
					s.FileAndResolveAppealAsync(it.ItemID, "", s.AppealReasonInput)
				}
			})
		}
	})
}

// wbStageHeader keeps reading and note-taking one click away.
func (s *AppState) wbStageHeader(c *ui.Context, t *ui.Theme, kp memory.KnowledgePoint, hasKP bool) {
	ui.Column(c).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Height(46).Padding(0, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			title := "开始学习"
			if source, ok := s.SelectedSource(); ok {
				title = source.Title
			}
			if target, ok := s.wbSelectedTarget(); ok && (s.studying() || s.ActiveActivity != nil) {
				title = target.Title
			} else if hasKP {
				title = kp.Title
			}
			if s.Busy {
				wbPulseDot(c, t.Accent, 6)
			}
			ui.Text(c, title).Bold().FontSize(14).Grow(1).SingleLine()
			if s.Busy {
				ui.Text(c, s.BusyLabel).FontSize(11).TextColor(t.Accent).SingleLine()
			} else if s.PendingRetry {
				wbPill(c, "补答机会", t.Warning)
			}
			s.wbDemoHeaderBadge(c, t)
			if s.SelectedSourceID == "" {
				return
			}
			if s.canReturnCourse() && s.textButton(c, t, "返回上份", "回到切换前的页码和对话", false).Disabled(s.Busy).Clicked() {
				s.returnCourseSource()
			}
			if s.textButton(c, t, "新对话", "开始一条新对话，保留原有记录", false).Disabled(s.Busy).Clicked() {
				s.StartNewSourceSession(s.SelectedSourceID)
			}
			if wbRightOpen && wbRightTab == "source" {
				if s.textButton(c, t, "收起", "收起课件", true).Clicked() {
					wbRightOpen = false
				}
			} else if s.textButton(c, t, "看课件", "查看当前位置的原文", false).Clicked() {
				s.wbShowSource()
			}
			if s.studying() {
				notes := wbRightOpen && wbRightTab == "notes"
				if s.textButton(c, t, "笔记", "我的思路、老师的解释和待办", notes).Clicked() {
					wbRightOpen, wbRightTab = !notes, "notes"
				}
			}
			if s.canFinishPractice() && s.textButton(c, t, "回到学习", "结束本次练习，保留已保存的作答", false).Disabled(s.Busy).Clicked() {
				s.finishPractice()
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

// wbHasActiveQuestionCard 返回是否需要常驻渲染「当前题卡片」。
func (s *AppState) wbHasActiveQuestionCard() bool {
	return s.ActiveActivity != nil && s.ActiveSnapshot != nil &&
		strings.TrimSpace(s.ActiveSnapshot.Question) != "" && s.LatestExamDebrief == nil
}

// wbActiveQuestionCard 常驻渲染「当前题卡片」：冻结题干、公开要求与已保存的待追问笔记。
// 题干直接用纯文本渲染（不走带状态缓存的 Markdown），保证切题与冷重启后立即可见、绝不串缓存。
func (s *AppState) wbActiveQuestionCard(c *ui.Context, t *ui.Theme) {
	if s.ActiveSnapshot == nil || strings.TrimSpace(s.ActiveSnapshot.Question) == "" {
		return
	}
	title := "当前题目"
	if len(s.ActiveItems) > 1 {
		title = fmt.Sprintf("第 %d / %d 题", s.CurrentItemIndex+1, len(s.ActiveItems))
	}

	ui.Column(c).FillWidth().Background(t.Surface).Border(1, t.Border).
		Radius(10).Padding(14, 16).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).Bold().FontSize(13)
			if label := wbItemOriginLabel(s.wbCurrentItemOrigin()); label != "" {
				wbPill(c, label, t.TextMuted)
			}
			if s.IsAfterSubmitExamActive() {
				wbPill(c, "交卷后统一判分", t.Accent)
			}
			if item, ok := s.CurrentTutorItem(); ok {
				if item.FlaggedUnsure {
					wbPill(c, "没把握", t.Warning)
				}
				if item.ItemStatus == memory.ItemSkipped {
					wbPill(c, "已跳过", t.TextMuted)
				}
				if item.ItemStatus == memory.ItemAnswered {
					wbPill(c, "已作答", t.Success)
				}
			}
			ui.Spacer(c)
		})
		ui.Text(c, s.ActiveSnapshot.Question).FontSize(14)
		if strings.TrimSpace(s.ActiveSnapshot.PublicRequirements) != "" {
			ui.Text(c, "作答要求："+s.ActiveSnapshot.PublicRequirements).
				FontSize(12).TextColor(t.TextMuted)
		}
		if strings.TrimSpace(s.ActiveSnapshot.PracticeAssumptions) != "" {
			ui.Text(c, "练习设定："+s.ActiveSnapshot.PracticeAssumptions).
				FontSize(11).TextColor(t.TextMuted)
		}
		if item, ok := s.CurrentTutorItem(); ok && strings.TrimSpace(item.FollowupNote) != "" {
			ui.Column(c).FillWidth().Background(t.Accent.Alpha(0.08)).Radius(6).Padding(8, 10).Children(func() {
				ui.Text(c, "待追问笔记："+item.FollowupNote).FontSize(12).TextColor(t.Accent)
			})
		}
	})
}

// wbChatScrollSig 用于轻量识别对话流内容是否发生变化，避免空闲帧覆写滚动位置。
type wbChatScrollSig struct {
	sessionID    string
	targetID     string
	msgCount     int
	totalTextLen int
	totalExpLen  int
	pendingLen   int
	streamLen    int
	hasCard      bool
	cardLen      int
}

// wbScrollChatToBottom 请求在下一帧把对话流滚动到最新底部，并恢复自动跟随。
func wbScrollChatToBottom() {
	wbChatFollowEnd = true
	wbChatJumpBottom = true
}

// wbResetChatScrollState 重置工作台对话流滚动跟踪状态（用于空状态与测试隔离）。
func wbResetChatScrollState() {
	wbChatScroll = ui.ScrollState{}
	wbChatFollowEnd = true
	wbChatJumpBottom = true
	wbChatLastMaxY = 0
	wbChatLastSig = wbChatScrollSig{}
	wbChatSigReady = false
}

// wbSyncChatScroll 仅在显式跳底、切换会话/目标，或用户本来贴在底部且内容/布局高度增长时，
// 才把 wbChatScroll.Y 设为 math.MaxFloat32；空闲帧与滚动过程中绝不覆写 wbChatScroll.Y，
// 防止 MyGo 的 adoptScroll 将覆写误判为应用接管而清空正在进行的滚轮平滑动画（st.wheel = nil）。
func (s *AppState) wbSyncChatScroll(sig wbChatScrollSig) {
	const bottomEpsilon = 2.0

	// 从知识库/复习点回历史某条记录时，把滚动控制权交给目标消息的 ScrollIntoView。
	if strings.TrimSpace(s.desk.jumpID) != "" {
		wbChatJumpBottom = false
		wbChatFollowEnd = false
		wbChatLastSig = sig
		wbChatSigReady = true
		wbChatLastMaxY = wbChatScroll.MaxY
		return
	}

	contextSwitched := !wbChatSigReady ||
		sig.sessionID != wbChatLastSig.sessionID ||
		sig.targetID != wbChatLastSig.targetID
	contentChanged := wbChatSigReady && sig != wbChatLastSig
	maxYGrew := wbChatSigReady && wbChatScroll.MaxY > wbChatLastMaxY+bottomEpsilon

	if wbChatJumpBottom || contextSwitched {
		wbChatJumpBottom = false
		wbChatFollowEnd = true
		wbChatScroll.Y = math.MaxFloat32
		wbChatLastSig = sig
		wbChatSigReady = true
		wbChatLastMaxY = wbChatScroll.MaxY
		return
	}

	refMaxY := wbChatScroll.MaxY
	if maxYGrew {
		refMaxY = wbChatLastMaxY
	}
	atBottom := wbChatScroll.Y >= refMaxY-bottomEpsilon

	switch {
	case contentChanged:
		if wbChatFollowEnd && atBottom {
			wbChatScroll.Y = math.MaxFloat32
		} else {
			wbChatFollowEnd = false
		}
	case maxYGrew && wbChatScroll.Y < wbChatScroll.MaxY-bottomEpsilon:
		if wbChatFollowEnd && atBottom {
			wbChatScroll.Y = math.MaxFloat32
		} else {
			wbChatFollowEnd = false
		}
	default:
		wbChatFollowEnd = wbChatScroll.Y >= wbChatScroll.MaxY-bottomEpsilon
	}

	wbChatLastSig = sig
	wbChatSigReady = true
	wbChatLastMaxY = wbChatScroll.MaxY
}

// wbChatStream 渲染居中的编辑风对话流：消息平铺在画布上，不套卡片外框。
func (s *AppState) wbChatStream(c *ui.Context, t *ui.Theme) {
	pinCard := s.wbHasActiveQuestionCard() && s.wbTutorLiveActivity()
	visibleCount := 0
	totalTextLen := 0
	totalExpLen := 0
	for i := range s.Messages {
		msg := &s.Messages[i]
		if !s.studyVisible(msg) {
			continue
		}
		if strings.TrimSpace(msg.Body) != "" || strings.TrimSpace(msg.Title) != "" {
			visibleCount++
			totalTextLen += len(msg.Body) + len(msg.Title) + len(msg.Badge)
			if msg.Study != nil {
				totalExpLen += len(msg.Study.Experiment)
			}
		}
	}
	hasMessages := visibleCount > 0
	pending := s.pendingStudyQuestion()
	if !hasMessages && pending == "" && s.StreamingText == "" {
		if pinCard {
			wbResetChatScrollState()
			ui.Box(c).Grow(1).FillWidth()
			return
		}
		if !s.wbHasActiveQuestionCard() {
			wbResetChatScrollState()
			s.wbChatEmpty(c, t)
			return
		}
	}

	sessionID := ""
	if s.ActiveSession != nil {
		sessionID = s.ActiveSession.ID
	}
	inlineCard := s.wbHasActiveQuestionCard() && !pinCard
	cardLen := 0
	if inlineCard && s.ActiveSnapshot != nil {
		cardLen = len(s.ActiveSnapshot.Question) + len(s.ActiveSnapshot.PublicRequirements)
	}
	sig := wbChatScrollSig{
		sessionID:    sessionID,
		targetID:     s.SelectedTargetID,
		msgCount:     visibleCount,
		totalTextLen: totalTextLen,
		totalExpLen:  totalExpLen,
		pendingLen:   len(pending),
		streamLen:    len(s.StreamingText),
		hasCard:      inlineCard,
		cardLen:      cardLen,
	}

	s.wbSyncChatScroll(sig)
	ui.Scroll(c.Key("workbench-chat-stream")).Grow(1).FillWidth().TrackScroll(&wbChatScroll).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(780).Padding(20, 28).Gap(18).AlignSelf(ui.Center).Children(func() {
			if s.wbHasActiveQuestionCard() && !pinCard {
				s.wbActiveQuestionCard(c, t)
			}
			for i := range s.Messages {
				msg := &s.Messages[i]
				if !s.studyVisible(msg) {
					continue
				}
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
			if pending != "" {
				// Show a sent question immediately. The completed pair is recorded together.
				s.wbUserTurn(c, t, "msg:pending", &ChatMessage{Role: "user", Body: pending})
			}
			if s.StreamingText != "" {
				s.wbStreamingTurn(c, t)
			}
		})
	})
}

// wbUserTurn 渲染一条右对齐的柔和圆角气泡。
func (s *AppState) wbUserTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	col := ui.Column(c).Key(key).FillWidth().Gap(4).AlignItems(ui.End)
	if msg.StudyID != "" && msg.StudyID == s.desk.jumpID {
		col.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
		s.desk.jumpID = ""
	}
	col.Children(func() {
		label := strings.TrimSpace(wbTimeLabel(msg.Timestamp) + "  " + aporisRoleLabel(msg.Role))
		if msg.Badge == "已打断" {
			label += " · 已打断"
		}
		ui.Text(c, label).
			FontSize(11).TextColor(t.TextMuted).SingleLine()
		ui.Column(c).MaxWidth(540).Padding(10, 14).Radius(14).Background(t.SurfaceHover).Children(func() {
			if strings.TrimSpace(msg.Title) != "" && msg.Study == nil {
				ui.Text(c, msg.Title).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}
			ui.Text(c, msg.Body).FontSize(14)
		})
	})
}

// wbTutorTurn 渲染导师消息：无外框，直接把 Markdown 平铺在画布上。
func (s *AppState) wbTutorTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	col := ui.Column(c).Key(key).FillWidth().Gap(8)
	if msg.StudyID != "" && msg.StudyID == s.desk.jumpID {
		col.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
		s.desk.jumpID = ""
	}
	if msg.Badge == "课程导览" {
		col.Background(t.Surface).Radius(14).Padding(18, 20)
	}
	col.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			brandMark(c, 17)
			ui.Text(c, s.wbTutorDisplayTitle(msg)).FontSize(12).
				TextColor(t.TextMuted).Grow(1).SingleLine()
			if msg.Badge != "" && msg.Badge != "连续追问" {
				ui.Badge(c, msg.Badge).Background(t.Accent.Alpha(0.14)).TextColor(learningAccent(t, s.Cfg.DarkMode))
			}
			ui.Text(c, wbTimeLabel(msg.Timestamp)).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
		})
		markdown.View(c, wbSafeMarkdown(msg.Body), &msg.MD)
		if msg.Study != nil && msg.Study.Experiment != "" {
			s.wbExperimentCard(c, t, msg)
		}
		if msg.Badge == "课程导览" && s.studying() && len(s.Messages) == 1 {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.PrimaryButton(c, "从这里开始").Disabled(s.Busy || s.FreeAskQuestion != "").Clicked() {
					s.startGuideDraft()
				}
				if ui.Button(c, "对照课件").Disabled(s.Busy).Clicked() {
					s.wbShowSource()
				}
			})
		}
	})
}

// wbNoteTurn 渲染提示、判定、错误与系统消息：左侧 3px 语义色细条 + 极淡底色，无四边硬框。
func (s *AppState) wbNoteTurn(c *ui.Context, t *ui.Theme, key string, msg *ChatMessage) {
	accent := aporisRoleColor(t, msg.Role)
	// 未通过的裁决（盲区 / 已放弃 / 人工盲区）用琥珀警示色，通过的保持绿色。
	if msg.Role == "verdict" {
		switch msg.Badge {
		case "盲区", "已放弃", "人工盲区", "未通过":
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
	label := "思考与生成中…"
	if s.isDemoProviderActive() {
		label = "本地演示生成中…"
	}
	ui.Column(c).Key("msg:streaming").FillWidth().Gap(6).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			wbPulseDot(c, t.Accent, 6)
			ui.Text(c, label).FontSize(11).TextColor(t.TextMuted).SingleLine()
		})
		markdown.Stream(c, wbSafeMarkdown(s.StreamingText), &s.StreamingMD)
	})
}

// wbChatEmpty 引导导入资料或直接提问。
func (s *AppState) wbChatEmpty(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Grow(1).FillWidth().Padding(24).Gap(14).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		switch {
		case len(s.Sources) == 0:
			ui.Column(c).Width(440).Padding(26, 30).Gap(15).Radius(16).
				Background(t.Surface).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(52, 52).Radius(16).Background(t.Accent.Alpha(0.11)).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					brandMark(c, 44)
				})
				ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "拖入一份课件，开始学习").Bold().FontSize(18).TextColor(t.Text)
					ui.Text(c, "导入课件、讲义、笔记或截图，挑一个知识点边读边问。").
						FontSize(13).TextColor(t.TextMuted)
				})
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					if ui.PrimaryButton(c, "导入本地文件").Disabled(s.Busy).Clicked() {
						s.OpenImportFileDialog()
					}
					if ui.Button(c, "载入示例").Disabled(s.Busy).Clicked() {
						s.LoadSampleMaterialAsync()
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
				ui.Text(c, "暂无手头课件？载入示例即可体验导览、提问与练习。").
					FontSize(12).TextColor(t.TextMuted)
			})
			s.wbDemoEmptyNotice(c, t)
		case s.studying():
			target, _ := s.wbSelectedTarget()
			ui.Column(c).FillWidth().Padding(24, 28).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(46, 46).Radius(14).Background(t.Accent.Alpha(0.11)).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					brandMark(c, 26)
				})
				ui.Text(c, target.Title).Bold().FontSize(17).TextColor(t.Text)
				if target.ActionGoal != "" {
					ui.Text(c, target.ActionGoal).FontSize(14).TextColor(t.TextMuted).MaxLines(4)
				}
				hint := "可以直接提问，也可以选中课件里没读懂的一段。"
				if s.isDemoProviderActive() {
					hint = "当前为本地演示模式，回复为固定示例；可连接授课模型获得针对课件的真实讲解。"
				}
				ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted)
			})
		default:
			ui.Column(c).FillWidth().Padding(24, 28).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(46, 46).Radius(14).Background(t.Accent.Alpha(0.11)).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					brandMark(c, 26)
				})
				ui.Text(c, "这次想学什么？").Bold().FontSize(16).TextColor(t.Text)
				hint := "直接告诉老师你的问题，也可以选中课件中的一段话。"
				if s.isDemoProviderActive() {
					hint = "当前为本地演示模式，回复为固定示例；可连接授课模型获得针对课件的真实讲解。"
				}
				ui.Text(c, hint).FontSize(13).TextColor(t.TextMuted)
			})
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

// Handle Enter before TextArea inserts a newline. The editor can be ahead of
// the frame's bound string when typing and sending in quick succession.
func (s *AppState) bindChatKeys(question ui.Element) {
	composing, repeat := question.Composing(), false
	question.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputCompose:
			composing = ev.Text != ""
		case ui.InputText:
			composing = false
		case ui.InputKeyDown:
			repeat = ev.Repeat
		}
	})
	question.OnTextKey(func(k ui.TextKey) bool {
		if k.Key != ui.KeyEnter || (k.Mods != 0 && k.Mods != ui.Ctrl) {
			return false // Shift+Enter remains a normal line break.
		}
		if composing || repeat {
			return true
		}
		draft := k.Text()
		s.FreeAskQuestion = draft
		s.setPlusMenuOpen(false)
		s.submitChat(k.Mods == ui.Ctrl)
		if s.FreeAskQuestion != draft {
			k.SetText(s.FreeAskQuestion)
		}
		return true
	})
}

// wbComposer uses a single input outside an active exercise.
func (s *AppState) wbComposer(c *ui.Context, t *ui.Theme) {
	locked := s.Busy || (s.SelectedKPID == "" && s.ActiveActivity == nil)
	afterSubmitExam := s.IsAfterSubmitExamActive()
	tutorActive := s.ActiveActivity != nil && (s.ActiveActivity.Lifecycle == memory.LifecycleActive ||
		(!isExamActivity(*s.ActiveActivity) && s.ActiveActivity.Lifecycle == memory.LifecycleGraded))
	legacy := s.ActiveLegacyKPID != "" || len(s.ActiveCheckItems) > 0 || s.PendingRetry
	answering := tutorActive || legacy
	freeAsk := !answering || wbComposerMode == "freeask" && !afterSubmitExam
	if (answering || s.ActiveActivity != nil) && s.isPlusMenuOpen() {
		s.setPlusMenuOpen(false)
	}

	// The reminder bar can appear in the same frame as the next keystroke.
	// Give the whole composer a stable identity, including its text editor.
	ui.Column(c.Key("workbench-composer")).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(0, 24, 16, 24).Gap(6).Children(func() {
		if !freeAsk && !afterSubmitExam {
			ui.Row(c).FillWidth().MaxWidth(780).Gap(8).AlignItems(ui.Center).Children(func() {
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
						if tutorActive {
							s.RequestActiveItemHelpAsync(h.level)
						} else {
							s.RequestHintAsync(h.level)
						}
					}
				}
				if !tutorActive {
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
				}
			})

		}
		// 圆角输入坞
		ui.Column(c).FillWidth().MaxWidth(780).Background(t.Surface).Border(1, t.Border).
			Radius(14).Padding(10, 14).Gap(8).Children(func() {
			if n := s.wbSelectionCount(); n > 0 && wbRightOpen && !s.SourceShieldedForActiveItem() && !afterSubmitExam {
				if s.textButton(c, t, fmt.Sprintf("已选 %d 字 · 引用追问", n),
					"把选中的原文片段填入追问", false).Clicked() {
					s.FreeAskExcerpt = strings.TrimSpace(s.SelectedEditorText())
					s.focusChatDraft = true
					wbComposerMode = "freeask"
				}
			}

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
			var question ui.Element
			interruptible := freeAsk && s.canInterruptChat()
			if freeAsk {
				// Keep the caret through rendering, isolate undo history across sessions.
				key := "chat-question"
				if s.ActiveSession != nil {
					key += ":" + s.ActiveSession.ID
				}
				question = ui.TextArea(c.Key(key), &s.FreeAskQuestion).
					Placeholder("有什么想问老师的？").Height(68).FillWidth().AutoFocus()
				if s.focusChatDraft {
					end := utf8.RuneCountInString(s.FreeAskQuestion)
					question.Focus().SetTextSelection(end, end)
					s.focusChatDraft = false
				}
				s.bindChatKeys(question)
			} else {
				answerPlaceholder := "写下你的答案和思路…"
				if tutorActive && s.ActiveActivity.Lifecycle == memory.LifecycleGraded {
					answerPlaceholder = "可以修改答案再提交，也可以回到学习。"
				}
				if s.PendingRetry {
					answerPlaceholder = "直接针对上方 ❌ 项补答即可（已 ✅ 项自动保留，无需重打）…"
				}
				if afterSubmitExam {
					answerPlaceholder = "输入你的理解与作答草稿（可随时修改；点击「交卷讲评」后统一判分）…"
				}
				answer := ui.TextArea(c, &s.AnswerInput).
					Placeholder(answerPlaceholder).
					Height(68).FillWidth()
				if answer.Changed() {
					s.SaveActiveItemDraft(s.AnswerInput)
				}
				answer.OnShortcut(ui.Ctrl, ui.KeyEnter, func() {
					if afterSubmitExam {
						if !locked {
							s.SaveActiveExamDraftExplicit(s.AnswerInput)
						}
						return
					}
					if !locked && strings.TrimSpace(s.AnswerInput) != "" {
						if tutorActive {
							s.SubmitActiveItemAttemptAsync(s.AnswerInput)
						} else {
							s.SubmitAnswerAsync()
						}
					}
				})
			}

			if !answering && s.ActiveActivity == nil && s.isPlusMenuOpen() {
				s.wbComposerPlusMenu(c, t, func() {
					if freeAsk {
						question.Focus()
					}
				})
			}

			// 底部动作行
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if answering {
					if tutorActive && s.ActiveActivity.Lifecycle == memory.LifecycleGraded && s.textButton(c, t, "换道变题", "继续练习这个知识点", false).Disabled(s.Busy).Clicked() {
						s.StartSinglePracticeAsync(true)
					}
					if !afterSubmitExam {
						label := "问老师"
						if freeAsk {
							label = "继续作答"
						}
						if s.textButton(c, t, label, "保留作答草稿", false).Disabled(s.Busy).Clicked() {
							if freeAsk {
								wbComposerMode = "auto"
							} else {
								wbComposerMode = "freeask"
							}
						}
					}
				} else if s.ActiveActivity == nil {
					plusOpen := s.isPlusMenuOpen()
					plusBtn := ui.ButtonBase(c).Label("+").
						Tooltip("导入资料、粘贴截图与填入本地实验样例").
						Size(28, 26).Radius(7).Shrink(0).
						Justify(ui.Center).AlignItems(ui.Center).Disabled(s.Busy)
					plusFg := t.TextMuted
					switch {
					case plusOpen:
						plusBtn.Background(t.Accent.Alpha(0.16)).Border(1, t.Accent.Alpha(0.45))
						plusFg = learningAccent(t, s.Cfg.DarkMode)
					case plusBtn.Pressed():
						plusBtn.Background(t.SurfacePressed).Border(1, t.Border)
						plusFg = t.Text
					case plusBtn.Hovered():
						plusBtn.Background(t.SurfaceHover).Border(1, t.Border)
						plusFg = t.Text
					default:
						plusBtn.Border(1, t.Border)
					}
					plusBtn.Children(func() {
						ui.Text(c, "+").FontSize(15).Bold().TextColor(plusFg).SingleLine()
					})
					if plusBtn.Clicked() {
						s.togglePlusMenu()
					}
					if ui.Button(c, "出题").Disabled(s.Busy || !s.studying()).Clicked() {
						s.setPlusMenuOpen(false)
						s.practiceOpen = !s.practiceOpen
					}
				}
				ui.Spacer(c)

				submitLabel := "提交 ↑"
				if freeAsk {
					submitLabel = "发送 ↑"
					hint := "Enter 发送　Shift+Enter 换行"
					if interruptible {
						submitLabel = "插话 ↑"
						hint = "Ctrl+Enter 插话"
					} else if s.Busy {
						hint = ""
					}
					if hint != "" && (question.Bounds().W >= 480 || interruptible && question.Bounds().W >= 350) {
						ui.Text(c, hint).FontSize(11).TextColor(t.TextMuted).SingleLine()
						ui.Box(c).Width(6)
					}
				} else if afterSubmitExam {
					submitLabel = "保存草稿"
				} else if tutorActive && s.ActiveActivity.Lifecycle == memory.LifecycleGraded {
					submitLabel = "提交订正 ↑"
				} else if s.PendingRetry {
					submitLabel = "提交补答 ↑"
				}
				canSubmit := !locked && strings.TrimSpace(s.AnswerInput) != ""
				if freeAsk {
					canSubmit = (!s.Busy || interruptible) && strings.TrimSpace(s.FreeAskQuestion) != "" && !question.Composing()
				} else if afterSubmitExam {
					canSubmit = !locked
				}
				submit := ui.PrimaryButton(c, submitLabel).Disabled(!canSubmit)
				if freeAsk {
					submit.KeepFocus()
					if interruptible {
						submit.Tooltip("停止当前回答，立即发送新问题（Ctrl+Enter）")
					} else {
						submit.Tooltip("Enter 发送，Shift+Enter 换行")
					}
				}
				if submit.Clicked() {
					if freeAsk {
						s.setPlusMenuOpen(false)
						s.submitChat(interruptible)
						question.Focus()
					} else if afterSubmitExam {
						s.SaveActiveExamDraftExplicit(s.AnswerInput)
					} else if tutorActive {
						s.SubmitActiveItemAttemptAsync(s.AnswerInput)
					} else {
						s.SubmitAnswerAsync()
					}
				}
			})
		})
	})
}

// ---------- 右侧：可折叠满幅原课件 / 透视面板 ----------

// Both entry points must switch away from notes or text, even when
// the right panel is already visible.
func (s *AppState) wbShowSource() {
	wbRightOpen, wbRightTab = true, "source"
	if src, ok := s.SelectedSource(); ok && src.SourceType == ingest.TypePDF {
		s.SetPDFViewMode("pdf")
	}
}

// wbRightPane 渲染右侧面板：标签顶栏 + 零内边距的满幅主体。
func (s *AppState) wbRightPane(c *ui.Context, t *ui.Theme) {
	src, hasSrc := s.SelectedSource()
	isPDF := hasSrc && src.SourceType == ingest.TypePDF
	shielded := s.SourceShieldedForActiveItem()

	ui.Column(c).Fill().Background(t.Surface).Children(func() {
		// 标签顶栏
		ui.Column(c).FillWidth().Shrink(0).Children(func() {
			ui.Row(c).FillWidth().Height(44).Padding(0, 12).Gap(4).AlignItems(ui.Center).Children(func() {
				if s.textButton(c, t, "原课件", "原课件预览（PDF / 图片 / 原文）", wbRightTab == "source").Clicked() {
					s.wbShowSource()
				}
				if s.textButton(c, t, "提取文本", "查看抽取出的原文文本", wbRightTab == "text").Clicked() {
					wbRightTab = "text"
					if isPDF {
						s.SetPDFViewMode("text")
					}
				}

				if !shielded && !s.studying() && s.textButton(c, t, "Harness 透视", "查看上下文分区 Token、Rubric 命中与护栏轨迹", wbRightTab == "trace").Clicked() {
					wbRightTab = "trace"
					s.ShowTrace = true
				}
				if s.textButton(c, t, "学习档案", "查看当前目标的能力证据、错因与联网核实记录", wbRightTab == "dossier").Clicked() {
					wbRightTab = "dossier"
				}
				ui.Spacer(c)
				if !shielded && wbRightTab == "source" && isPDF && s.PDFFileAvailable && (!embeddedPDFEnabled() || s.PDFViewMode == "text") {
					if s.textButton(c, t, "打开 PDF", "用系统阅读器打开原课件", false).Clicked() {
						if !isLocalPDFFile(src.OriginPath) {
							s.ErrorBanner = "原课件已移动或不可用。"
						} else if err := mygo.Shell.OpenPath(src.OriginPath); err != nil {
							s.ErrorBanner = "无法打开原课件：" + err.Error()
						}
					}
				} else if !shielded && wbRightTab == "source" && s.PDFFileAvailable && s.PDFViewMode != "text" {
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
				if shielded {
					s.wbSourceShieldView(c, t)
				} else {
					s.wbTextBody(c, t)
				}
			case "trace":
				if shielded {
					s.wbSourceShieldView(c, t)
				} else {
					s.wbTraceBody(c, t)
				}
			case "notes":
				if shielded {
					s.wbSourceShieldView(c, t)
				} else if s.studying() {
					s.wbStudyNotes(c, t)
				} else {
					s.wbSourceBody(c, t)
				}
			case "dossier":
				if shielded {
					s.wbSourceShieldView(c, t)
				} else {
					s.wbDossierBody(c, t)
				}
			default:
				if shielded {
					s.wbSourceShieldView(c, t)
				} else {
					s.wbSourceBody(c, t)
				}
			}
		})
	})
}

// wbSourceShieldView 渲染独立作答期间的「原课件防透题」遮罩：绝不展示任何可能含答案的原文、档案或短例。
func (s *AppState) wbSourceShieldView(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Fill().Padding(24).Gap(10).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		wbPill(c, "独立作答防透题", t.Warning)
		ui.Text(c, "已暂隐藏可能包含答案的原课件与档案").Bold().FontSize(15)
		ui.Text(c, s.SourceShieldReason()).FontSize(12).TextColor(t.TextMuted)
		if s.CanUnlockShieldedSource() {
			if ui.Button(c, "仍要查看原课件（计入帮助）").Disabled(s.Busy).Clicked() {
				s.RequestUnlockShieldedSourceAsync()
			}
		} else {
			ui.Text(c, "闭卷模式禁止查看原课件，交卷后自动恢复。").FontSize(11).TextColor(t.TextMuted)
		}
	})
}

// wbDossierBody 渲染「学习档案」页签主体：目标要点、能力证据、错因假设与联网核实记录。
func (s *AppState) wbDossierBody(c *ui.Context, t *ui.Theme) {
	target, hasTarget := s.wbSelectedTarget()

	ui.Scroll(c).Fill().Padding(14, 16).Children(func() {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				if s.studying() && s.SelectedKPID != "" && s.textButton(c, t, "改判", "手动标记当前知识点", s.ShowManualModal).Clicked() {
					s.ShowManualModal = !s.ShowManualModal
				}
				if s.studying() && s.textButton(c, t, "查看运行记录", "显示当前请求详情", false).Clicked() {
					wbRightTab = "trace"
					s.ShowTrace = true
				}
			})
			if !hasTarget {
				ui.Text(c, "还没有选中学习目标。").FontSize(12).TextColor(t.TextMuted)
			} else {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, target.Title).FontSize(14).Bold()
					if strings.TrimSpace(target.ActionGoal) != "" {
						ui.Text(c, "学完能做什么："+target.ActionGoal).FontSize(12)
					}
					for _, cond := range target.Conditions {
						if strings.TrimSpace(cond) == "" {
							continue
						}
						ui.Text(c, "关键条件："+cond).FontSize(11).TextColor(t.TextMuted)
					}
					if strings.TrimSpace(target.Pitfalls) != "" {
						ui.Text(c, "易混点："+target.Pitfalls).FontSize(11).TextColor(t.TextMuted)
					}
					if strings.TrimSpace(target.ShortExample) != "" {
						ui.Text(c, "短例："+target.ShortExample).FontSize(11).TextColor(t.TextMuted)
					}
				})
			}

			ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
			ui.Text(c, "能力证据").FontSize(12).Bold()
			if len(s.ActiveEvidence) == 0 {
				ui.Text(c, "还没有证据：独立作答或求助通过后，这里会记录下来。").FontSize(11).TextColor(t.TextMuted)
			} else {
				for i := range s.ActiveEvidence {
					ev := &s.ActiveEvidence[i]
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, wbIndependenceLabel(*ev)).FontSize(11).Grow(1).SingleLine()
						ui.Textf(c, "%.0f%%", ev.ScoreRatio*100).FontSize(11).TextColor(t.TextMuted).Shrink(0).SingleLine()
					})
				}
			}

			ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
			ui.Text(c, "错因假设").FontSize(12).Bold()
			if len(s.ActiveHypotheses) == 0 {
				ui.Text(c, "还没有错因推测。").FontSize(11).TextColor(t.TextMuted)
			} else {
				for i := range s.ActiveHypotheses {
					h := &s.ActiveHypotheses[i]
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, h.Description).FontSize(11).Grow(1)
							wbPill(c, wbHypothesisLabel(h.Status), t.TextMuted)
						})
						if strings.TrimSpace(h.StudentCorrection) != "" {
							ui.Text(c, "你的纠正："+h.StudentCorrection).FontSize(11).TextColor(t.TextMuted)
						}
					})
				}
			}

			ui.Box(c).FillWidth().Height(1).Background(t.Border).Shrink(0)
			ui.Text(c, "最近联网核实").FontSize(12).Bold()
			if len(s.ActiveGroundingRecs) == 0 {
				ui.Text(c, "还没有联网核实记录。").FontSize(11).TextColor(t.TextMuted)
			} else {
				for i := len(s.ActiveGroundingRecs) - 1; i >= 0; i-- {
					rec := &s.ActiveGroundingRecs[i]
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, rec.Query).FontSize(11).Grow(1)
							wbPill(c, wbVerificationLabel(rec.VerificationLevel), t.TextMuted)
						})
						if strings.TrimSpace(rec.Conclusion) != "" {
							ui.Text(c, rec.Conclusion).FontSize(11).TextColor(t.TextMuted)
						}
					})
				}
			}
		})
	})
}

// wbSelectedTarget 返回当前选中的学习目标。
func (s *AppState) wbSelectedTarget() (memory.LearningTarget, bool) {
	for i := range s.Targets {
		if s.Targets[i].ID == s.SelectedTargetID {
			return s.Targets[i], true
		}
	}
	return memory.LearningTarget{}, false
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
						s.focusChatDraft = true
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
			ui.Text(c, "导入资料后，可以在这里看课件、查看提取文本或对照学习笔记。").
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
