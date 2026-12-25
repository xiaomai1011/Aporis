// Aporis 桌面端「设置与 agent.md」板块：
// 模型与 API 配置（多模态优先推荐）、本地数据与外观设置、agent.md 行为规范编辑器。
package main

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// viewSettings 渲染「设置与 agent.md」板块（只读绑定 AppState，不改后端）。
func (s *AppState) viewSettings(c *ui.Context) {
	t := c.Theme()

	ui.Scroll(c).Fill().Padding(20).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(1040).Gap(18).Children(func() {
			s.settingsModelSection(c, t)
			s.settingsGroundingSection(c, t)
			s.settingsLocalSection(c, t)
			s.settingsAgentSpecSection(c, t)
		})
	})
}

// ---------- 区块 1：模型与 API 配置 ----------

func (s *AppState) settingsModelSection(c *ui.Context, t *ui.Theme) {
	mode := strings.TrimSpace(s.Cfg.ProviderMode)
	if mode == "" {
		mode = defaultProviderMode
	}

	settingsSectionHeader(c, t,
		"模型与 API 配置",
		"离线 Mock 可完整体验；接入真实模型时推荐优先配置多模态强模型。",
		nil)

	settingsCard(c, t, func() {
		// 供应商模式切换。
		ui.Field(c, "模型来源", func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				settingsChoiceButton(c, "离线 Mock 演示", "mock", mode, func(v string) {
					s.settingsSetProviderMode(v)
				})
				settingsChoiceButton(c, "OpenAI 兼容 API", "openai", mode, func(v string) {
					s.settingsSetProviderMode(v)
				})
				settingsChoiceButton(c, "本地 Ollama", "ollama", mode, func(v string) {
					s.settingsSetProviderMode(v)
				})
			})
		}).Description(settingsProviderModeHint(mode))

		// 多模态优先推荐提示条。
		ui.Box(c).FillWidth().Padding(12).Radius(t.Radius).
			Background(t.Accent.Alpha(0.10)).Border(1, t.Accent.Alpha(0.35)).Children(func() {
			ui.Text(c, "推荐优先配置多模态强模型").FontSize(13).Bold().TextColor(t.Accent)
			ui.Text(c, "建议使用 gemini-2.5-flash / gpt-4o / claude-sonnet-4 / qwen2.5-vl 等多模态模型，"+
				"以支持截图与图片考点抽取；若配纯文本模型，导入图片时将给出友好提示，不影响文档/代码/PDF 使用。").
				FontSize(12).TextColor(t.TextMuted)
		})

		ui.Field(c, "BaseURL", func() {
			ui.TextInput(c, &s.Cfg.BaseURL).FillWidth().Placeholder(defaultOpenAIBaseURL)
		})

		ui.Field(c, "模型名称", func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(c, &s.Cfg.Model).Grow(1).Placeholder(defaultModel)
				btnLabel := "自动读取模型"
				if s.ModelsLoading {
					btnLabel = "读取中…"
				}
				if ui.Button(c, btnLabel).Disabled(s.ModelsLoading || mode == "mock").Clicked() {
					s.FetchModelsAsync()
				}
			})
		}).Description("启动与保存设置时会自动从 /models 读取可用模型，下拉选择后立即生效")

		// 模型列表拉取状态（语义色：加载中 / 成功 / 失败 / 提示）。
		if status := strings.TrimSpace(s.ModelsStatus); status != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				switch {
				case s.ModelsLoading:
					ui.Spinner(c)
					ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
				case strings.Contains(status, "失败"):
					ui.Text(c, status).FontSize(12).TextColor(t.Danger)
				case strings.HasPrefix(status, "已自动读取"):
					ui.Text(c, status).FontSize(12).TextColor(t.Success)
				case mode == "mock":
					ui.Text(c, status).FontSize(12).TextColor(t.TextMuted)
				default:
					ui.Text(c, status).FontSize(12).TextColor(t.Warning)
				}
			})
		}

		// 可用模型一键切换：选中后立即持久化并重建 Harness。
		if len(s.AvailableModels) > 0 {
			ui.Field(c, "可用模型选择", func() {
				selected := s.Cfg.Model
				if ui.Select(c, &selected, s.AvailableModels).FillWidth().Changed() {
					s.SelectModel(selected)
				}
			})
		}

		// 图像多模态支持（默认开启，兼容各类自定义网关模型名）。
		vision := strings.TrimSpace(s.Cfg.SupportsVision)
		if vision == "" {
			vision = defaultVisionMode
		}
		ui.Field(c, "图像多模态支持", func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				settingsChoiceButton(c, "开启多模态 yes（默认）", "yes", vision, func(v string) {
					s.Cfg.SupportsVision = v
				})
				settingsChoiceButton(c, "自动识别 auto", "auto", vision, func(v string) {
					s.Cfg.SupportsVision = v
				})
				settingsChoiceButton(c, "仅纯文本 no", "no", vision, func(v string) {
					s.Cfg.SupportsVision = v
				})
			})
		}).Description("默认开启多模态以兼容各类自定义网关模型名；若所选模型不支持图片，调用时仍会自动给出友好提示。")

		ui.Divider(c)

		// API Key：只写系统凭据管理器，绝不入库。
		ui.Field(c, "API Key", func() {
			ui.TextInput(c, &s.APIKeyInput).Password().FillWidth().
				Placeholder("sk-...（仅写入本机系统凭据管理器）")
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Wrap().Children(func() {
			if s.APIKeySaved {
				ui.Text(c, "已安全存进本机系统凭据管理器，不入库").FontSize(12).TextColor(t.Success).Grow(1)
			} else {
				ui.Text(c, "尚未保存 API Key（OpenAI 兼容 API 需要；本地 Ollama 可留空）").
					FontSize(12).TextColor(t.TextMuted).Grow(1)
			}
			if ui.Button(c, "清除密钥").Clicked() {
				s.ClearAPIKey()
			}
		})

		ui.Divider(c)

		// 当前能力预览（按已生效的供应商配置计算）。
		caps := s.CurrentCapabilities()
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Text(c, "当前多模态支持：").FontSize(13)
			if caps.Vision {
				ui.Text(c, "已开启").FontSize(13).Bold().TextColor(t.Success)
			} else {
				ui.Text(c, "仅纯文本").FontSize(13).Bold().TextColor(t.Warning)
			}
			ui.Text(c, "（按已生效的供应商配置计算，保存设置后刷新）").FontSize(12).TextColor(t.TextMuted).Grow(1)
			if ui.PrimaryButton(c, "保存并生效设置").Clicked() {
				s.SaveSettings()
			}
		})
	})
}

// settingsSetProviderMode 切换供应商模式，并在 BaseURL 仍是另一家默认地址时顺手改成对应默认值。
func (s *AppState) settingsSetProviderMode(mode string) {
	s.Cfg.ProviderMode = mode
	base := strings.TrimSpace(s.Cfg.BaseURL)
	switch mode {
	case "ollama":
		if base == "" || settingsLooksLikeOpenAI(base) {
			s.Cfg.BaseURL = defaultOllamaBaseURL
		}
	case "openai":
		if base == "" || settingsLooksLikeOllama(base) {
			s.Cfg.BaseURL = defaultOpenAIBaseURL
		}
	}
}

func settingsLooksLikeOpenAI(base string) bool {
	b := strings.ToLower(strings.TrimSpace(base))
	return b == strings.ToLower(defaultOpenAIBaseURL) || strings.Contains(b, "api.openai.com")
}

func settingsLooksLikeOllama(base string) bool {
	b := strings.ToLower(strings.TrimSpace(base))
	return b == strings.ToLower(defaultOllamaBaseURL) ||
		strings.Contains(b, "127.0.0.1:11434") || strings.Contains(b, "localhost:11434")
}

func settingsProviderModeHint(mode string) string {
	switch mode {
	case "openai":
		return "OpenAI 兼容 API：可填任何兼容 /v1/chat/completions 的服务地址，需 API Key。"
	case "ollama":
		return "本地 Ollama：默认地址 " + defaultOllamaBaseURL + "，通常无需 API Key。"
	default:
		return "离线 Mock 演示：全程离线、停用外部搜索，回复为本地固定示例；接入真实授课模型后可针对课件完整答疑。"
	}
}

// ---------- 区块 2：联网查证（防幻觉） ----------

func (s *AppState) settingsGroundingSection(c *ui.Context, t *ui.Theme) {
	mode := strings.TrimSpace(s.Cfg.ProviderMode)
	isMock := mode == "" || mode == "mock"

	settingsSectionHeader(c, t,
		"联网查证（防幻觉）",
		"课件足够时优先使用原文。需要时可以请老师联网查证。",
		nil)

	settingsCard(c, t, func() {
		if isMock {
			savedSummary := "已关闭"
			if s.Cfg.WebSearchEnabled && strings.ToLower(strings.TrimSpace(s.Cfg.WebSearchProvider)) != "off" {
				savedSummary = "已开启 · " + settingsWebSearchProviderLabel(s.Cfg.WebSearchProvider)
			}
			ui.Column(c).FillWidth().Padding(12).Gap(4).Radius(t.Radius).
				Background(t.Warning.Alpha(0.10)).Border(1, t.Warning.Alpha(0.35)).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					wbPill(c, "演示时已停用", t.Warning)
					ui.Text(c, "本地演示模式不会发起外部搜索").FontSize(13).Bold().TextColor(t.Text)
				})
				ui.Text(c, "当前为本地演示模式，外部搜索已停用。下方保留你为真实模式配置的联网设置（"+savedSummary+"），切换到真实授课模型后自动恢复生效。").
					FontSize(12).TextColor(t.TextMuted)
			})
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "允许联网查证").FontSize(14).Bold()
					if isMock {
						wbPill(c, "演示模式停用", t.Warning)
					}
				})
				desc := "开启后，要求外部查证或询问最新信息时可将问题发给搜索服务。"
				if isMock {
					desc = "本地演示模式下不发起外网检索；此处展示的开关仅用于保留真实模式的原设置。"
				}
				ui.Text(c, desc).FontSize(12).TextColor(t.TextMuted)
			})
			ui.Switch(c, &s.Cfg.WebSearchEnabled).Label("允许联网查证").Disabled(isMock)
		})

		ui.Divider(c)

		providerDesc := "auto 模式下有搜索 Key 时优先 Tavily，无 Key 时自动使用免费的 Wikipedia / DuckDuckGo 核实事实"
		if isMock {
			providerDesc = "演示模式下已停用外部搜索，原有搜索源配置已保留，切回真实模型后可修改并生效。"
		}
		ui.Field(c, "搜索源", func() {
			settingsRadioGroupDisabled(c, s.Cfg.WebSearchProvider, []settingsRadioOption{
				{"自动 auto（默认）", "auto"},
				{"维基百科", "wikipedia"},
				{"DuckDuckGo", "duckduckgo"},
				{"Tavily", "tavily"},
				{"博查", "bocha"},
				{"关闭", "off"},
			}, isMock, func(v string) {
				s.Cfg.WebSearchProvider = v
			})
		}).Description(providerDesc)

		ui.Divider(c)

		// 搜索 Key：只写系统凭据管理器，绝不入库。
		ui.Field(c, "搜索 API Key（可选）", func() {
			ui.TextInput(c, &s.WebSearchKeyInput).Password().FillWidth().
				Placeholder("留空使用免费公开源；填 Tavily / 博查 Key 将加密存系统凭据")
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Wrap().Children(func() {
			if s.WebSearchKeySaved {
				ui.Text(c, "已安全保存").FontSize(12).TextColor(t.Success).Grow(1)
			} else {
				ui.Text(c, "尚未保存搜索 Key（留空即可使用免费公开源）").
					FontSize(12).TextColor(t.TextMuted).Grow(1)
			}
			if ui.Button(c, "清除搜索密钥").Clicked() {
				s.ClearWebSearchKey()
			}
		})

		ui.Text(c, "改动统一通过下方「保存并生效设置」按钮生效。").FontSize(12).TextColor(t.TextMuted)
	})
}

// ---------- 区块 3：本地数据与外观设置 ----------

func (s *AppState) settingsLocalSection(c *ui.Context, t *ui.Theme) {
	settingsSectionHeader(c, t,
		"本地数据与外观设置",
		"学习记录与笔记全部保存在本机，不上传。",
		nil)

	settingsCard(c, t, func() {
		ui.Field(c, "盲区与速查笔记目录", func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.TextInput(c, &s.Cfg.NotesDir).FillWidth().Placeholder("可直接指向 Obsidian 仓库目录").Grow(1)
				if ui.Button(c, "选择目录").Clicked() {
					s.PickNotesDirDialog()
				}
			})
		}).Description("盲区与速查卡导出为 Markdown 写入该目录；可直接指向 Obsidian 仓库。")

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "数据库路径（只读）").FontSize(13).Bold()
			ui.Text(c, settingsOrDash(s.Cfg.DBPath)).FontSize(12).TextColor(t.TextMuted)
		})

		ui.Divider(c)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "深色黑曜石外观").FontSize(14).Bold()
				ui.Text(c, "关闭后切换为浅色纸感主题；保存后长期生效。").FontSize(12).TextColor(t.TextMuted)
			})
			ui.Switch(c, &s.Cfg.DarkMode).Label("深色黑曜石外观")
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, "保存后会重建模型供应商与 Harness，并立即作用于后续问答。").
				FontSize(12).TextColor(t.TextMuted).Grow(1)
			if ui.PrimaryButton(c, "保存并生效设置").Clicked() {
				s.SaveSettings()
			}
		})
	})
}

// ---------- 区块 4：agent.md 行为规范编辑器 ----------

func (s *AppState) settingsAgentSpecSection(c *ui.Context, t *ui.Theme) {
	settingsSectionHeader(c, t,
		"agent.md 行为规范",
		"在此编辑 Agent 行为准则（原文第一依据、未核实不输出、防泄答案、客观评估），保存后立即作用于后续问答与抽取。",
		nil)

	settingsCard(c, t, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Text(c, "路径：").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, settingsOrDash(s.Cfg.AgentSpecPath)).FontSize(12).TextColor(t.TextMuted).Grow(1)
			if status := strings.TrimSpace(s.AgentSpecStatus); status != "" {
				ui.Badge(c, status)
			}
		})

		ui.TextArea(c, &s.AgentSpecDraft).Height(220).FillWidth()

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Text(c, "「重新加载磁盘版本」会丢弃未保存的修改。").FontSize(12).TextColor(t.TextMuted).Grow(1)
			if ui.Button(c, "重新加载磁盘版本").Clicked() {
				s.ReloadAgentSpecDraft()
			}
			if ui.PrimaryButton(c, "保存规范并生效").Clicked() {
				s.SaveAgentSpecDraft()
			}
		})
	})
}

// ---------- 板块内共用的小部件 ----------

// settingsSectionHeader 渲染区块标题（标题 + 说明 + 可选右侧操作）。
func settingsSectionHeader(c *ui.Context, t *ui.Theme, title, subtitle string, action func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Column(c).Grow(1).Gap(4).Children(func() {
			ui.Text(c, title).FontSize(16).Bold()
			if strings.TrimSpace(subtitle) != "" {
				ui.Text(c, subtitle).FontSize(12).TextColor(t.TextMuted)
			}
		})
		if action != nil {
			action()
		}
	})
}

// settingsCard 渲染一个表层卡片容器。
func settingsCard(c *ui.Context, t *ui.Theme, fn func()) {
	ui.Column(c).FillWidth().Padding(16).Gap(14).Radius(t.Radius).
		Background(t.Surface).Border(1, t.Border).Children(fn)
}

// settingsChoiceButton 渲染单选按钮组中的一项；当前项以主按钮高亮且不重复触发。
func settingsChoiceButton(c *ui.Context, label, value, current string, apply func(value string)) {
	if strings.TrimSpace(current) == value {
		ui.PrimaryButton(c, label)
		return
	}
	if ui.Button(c, label).Clicked() {
		apply(value)
	}
}

// settingsRadioOption 描述单选组中的一项：显示标签 + 写入配置的值。
type settingsRadioOption struct {
	Label string
	Value string
}

// settingsRadioGroup 渲染一组单选按钮：当前项以主按钮高亮，点击其余项写入配置。
func settingsRadioGroup(c *ui.Context, current string, options []settingsRadioOption, apply func(value string)) {
	settingsRadioGroupDisabled(c, current, options, false, apply)
}

// settingsRadioGroupDisabled 支持在只读状态下保留当前选项高亮但不触发修改。
func settingsRadioGroupDisabled(c *ui.Context, current string, options []settingsRadioOption, disabled bool, apply func(value string)) {
	cur := strings.ToLower(strings.TrimSpace(current))
	ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
		for _, opt := range options {
			if strings.TrimSpace(cur) == opt.Value {
				ui.PrimaryButton(c, opt.Label).Disabled(disabled)
				continue
			}
			if ui.Button(c, opt.Label).Disabled(disabled).Clicked() && !disabled {
				apply(opt.Value)
			}
		}
	})
}

func settingsOrDash(v string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return "（未设置，保存时自动使用默认路径）"
}
