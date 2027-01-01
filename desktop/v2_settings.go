package main

import (
	"strings"

	"github.com/egoist/mygo/ui"

	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

// viewSettings renders the minimalist Silver Frost / Space Black settings drawer.
// Developer diagnostics are hidden by default behind an explicit opt-in switch.
func (s *AppState) viewSettings(c *ui.Context, p uisystem.Palette) {
	floatingSheet(c, p, false).Children(func() {
		ui.Scroll(c).Fill().Padding(26, 36).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(680).Gap(22).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Gap(3).Children(func() {
					ui.Text(c, "设置").FontSize(20).FontWeight(600).TextColor(p.Fg)
					ui.Text(c, "密钥只写入本机系统凭据管理器，绝不保存在配置文件或数据库中。").FontSize(12).TextColor(p.Faint)
				})
				if uisystem.PrimaryFlatButton(c, p, "保存并生效", uisystem.IconCheck, "set-save").Clicked() {
					s.SaveSettings()
				}
			})

			if s.ErrorNotice != "" {
				ui.Text(c, s.ErrorNotice).FontSize(12.5).TextColor(p.Warn)
			}
			if s.ToastNotice != "" {
				ui.Text(c, s.ToastNotice).FontSize(12.5).TextColor(p.Ok)
			}

			// 1. Model & API
			settingsBlock(c, p, "模型与多模态", func() {
				uisystem.FlatSegmented(c, p, []uisystem.SegmentOption{
					{ID: "mock", Label: "离线演示"},
					{ID: "openai", Label: "OpenAI 兼容 API"},
					{ID: "ollama", Label: "本地 Ollama"},
				}, s.Cfg.ProviderMode, func(id string) {
					s.Cfg.ProviderMode = id
					if id == "ollama" && (s.Cfg.BaseURL == "" || s.Cfg.BaseURL == defaultOpenAIBaseURL) {
						s.Cfg.BaseURL = defaultOllamaBaseURL
					} else if id == "openai" && (s.Cfg.BaseURL == "" || s.Cfg.BaseURL == defaultOllamaBaseURL) {
						s.Cfg.BaseURL = defaultOpenAIBaseURL
					}
				}, "set-provider")

				if s.Cfg.ProviderMode != "mock" {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "接口地址（BaseURL）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
						ui.TextInput(c, &s.Cfg.BaseURL).FillWidth().Height(36).Radius(10).Background(p.Bg).Border(1, p.Border)
					})
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "模型名称").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &s.Cfg.Model).Grow(1).Height(36).Radius(10).Background(p.Bg).Border(1, p.Border)
							lbl := "读取模型"
							if s.ModelsLoading {
								lbl = "读取中…"
							}
							if uisystem.FlatButton(c, p, lbl, nil, false, "set-fetch-models").Clicked() && !s.ModelsLoading {
								s.FetchModelsAsync()
							}
						})
					})
					if s.ModelsStatus != "" {
						ui.Text(c, s.ModelsStatus).FontSize(12).TextColor(p.Faint)
					}
					if len(s.AvailableModels) > 0 {
						sel := s.Cfg.Model
						if ui.Select(c, &sel, s.AvailableModels).FillWidth().Changed() {
							s.Cfg.Model = sel
						}
					}
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "API Key（写入系统凭据管理器）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &s.APIKeyInput).Password().Grow(1).Height(36).Radius(10).Background(p.Bg).Border(1, p.Border).
								Placeholder("留空保持现有密钥不变")
							if s.APIKeySaved {
								if uisystem.FlatGhostButton(c, p, "清除", nil, "set-clear-key").Clicked() {
									s.ClearAPIKey()
								}
							}
						})
					})
				}

				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, "多模态识图（用于公式框选截图提问）").FontSize(13).TextColor(p.Fg2)
					uisystem.FlatSegmented(c, p, []uisystem.SegmentOption{
						{ID: "yes", Label: "开启"},
						{ID: "auto", Label: "自动"},
						{ID: "no", Label: "关闭"},
					}, s.Cfg.SupportsVision, func(id string) {
						s.Cfg.SupportsVision = id
					}, "set-vision")
				})
			})

			// 2. Web Verification
			settingsBlock(c, p, "联网核实（脱敏防线）", func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, "无课件时允许联网查证公开事实").FontSize(13).TextColor(p.Fg)
						ui.Text(c, "绝不上传私有课件或学习库，只查询脱敏后的公开术语与公式。").FontSize(11.5).TextColor(p.Faint)
					})
					ui.Switch(c, &s.Cfg.WebSearchEnabled).Label("联网核实")
				})
				uisystem.FlatSegmented(c, p, []uisystem.SegmentOption{
					{ID: "auto", Label: "自动"},
					{ID: "wikipedia", Label: "Wikipedia"},
					{ID: "duckduckgo", Label: "DuckDuckGo"},
					{ID: "tavily", Label: "Tavily"},
					{ID: "off", Label: "关闭"},
				}, s.Cfg.WebSearchProvider, func(id string) {
					s.Cfg.WebSearchProvider = id
					s.Cfg.WebSearchEnabled = id != "off"
				}, "set-search")
				if s.Cfg.WebSearchProvider == "tavily" || s.Cfg.WebSearchProvider == "bocha" {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &s.WebSearchKeyInput).Password().Grow(1).Height(36).Radius(10).Background(p.Bg).Border(1, p.Border).
							Placeholder("搜索服务 API Key（仅存系统凭据）")
						if s.WebSearchKeySaved {
							if uisystem.FlatGhostButton(c, p, "清除", nil, "set-clear-search").Clicked() {
								s.ClearWebSearchKey()
							}
						}
					})
				}
			})

			// 3. Learner Profile (cross-session lightweight memory)
			settingsBlock(c, p, "我的学习小档案", func() {
				ui.Text(c, "聊着聊着会自动顺手记住你的常用语言、基础和听课偏好；随时可以直接修改或清空，以后新开主题不用重复自我介绍。").
					FontSize(12).TextColor(p.Faint)
				ui.TextArea(c, &s.LearnerProfileDraft).FillWidth().Height(96).Radius(12).Background(p.Bg).Border(1, p.Border)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, s.LearnerProfileStatus).FontSize(11.5).TextColor(p.Faint)
					ui.Row(c).Gap(6).Children(func() {
						if strings.TrimSpace(s.LearnerProfileDraft) != "" {
							if uisystem.FlatGhostButton(c, p, "清空", nil, "set-clear-profile").Clicked() {
								s.ClearLearnerProfile()
							}
						}
						if uisystem.FlatButton(c, p, "保存小档案", nil, false, "set-save-profile").Clicked() {
							s.SaveLearnerProfileDraft()
						}
					})
				})
			})

			// 4. Local Knowledge Base & Appearance
			settingsBlock(c, p, "本地知识库与外观", func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, "Obsidian / Markdown 知识库目录").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &s.Cfg.NotesDir).Grow(1).Height(36).Radius(10).Background(p.Bg).Border(1, p.Border)
						if uisystem.FlatButton(c, p, "选择目录", nil, false, "set-pick-notes").Clicked() {
							s.PickNotesDirDialog()
						}
					})
				})
				ui.Text(c, "本地数据库："+s.Cfg.DBPath).FontSize(11.5).TextColor(p.Faint)
				ui.Text(c, "托管课件目录："+s.SourcesDir()).FontSize(11.5).TextColor(p.Faint)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, "外观主题（银霜浅色 / 曜石暗色）").FontSize(13).TextColor(p.Fg)
					if uisystem.FlatButton(c, p, themeSwitchLabel(s.Cfg.DarkMode), nil, false, "set-theme").Clicked() {
						s.ToggleDarkMode()
					}
				})
			})

			// 4. Tutor behavior spec (agent.md)
			settingsBlock(c, p, "导师行为规范（agent.md）", func() {
				ui.TextArea(c, &s.AgentSpecDraft).FillWidth().Height(150).Radius(12).Background(p.Bg).Border(1, p.Border)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, s.AgentSpecStatus).FontSize(11.5).TextColor(p.Faint)
					ui.Row(c).Gap(6).Children(func() {
						if uisystem.FlatGhostButton(c, p, "重载磁盘版本", nil, "set-reload-spec").Clicked() {
							s.ReloadAgentSpecDraft()
						}
						if uisystem.FlatButton(c, p, "保存规范", nil, false, "set-save-spec").Clicked() {
							s.SaveAgentSpecDraft()
						}
					})
				})
			})

			// 5. Developer Diagnostics (hidden by default, never shown in main student UI)
			settingsBlock(c, p, "开发者选项", func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Column(c).Gap(2).Children(func() {
						ui.Text(c, "显示开发者诊断日志").FontSize(13).TextColor(p.Fg)
						ui.Text(c, "默认关闭，仅用于排查模型调度与后台提炼状态。").FontSize(11.5).TextColor(p.Faint)
					})
					ui.Switch(c, &s.Cfg.ShowDevDiagnostics).Label("开发者诊断")
				})
				if s.Cfg.ShowDevDiagnostics {
					logText := "暂无诊断记录"
					if len(s.DevTraces) > 0 {
						logText = strings.Join(s.DevTraces, "\n")
					}
					ui.Box(c).FillWidth().Radius(12).Background(p.Bg).Border(1, p.Border).Padding(12).Children(func() {
						ui.Text(c, logText).FontSize(11.5).TextColor(p.Fg2)
					})
				}
			})
		})
	})
	})
}

func settingsBlock(c *ui.Context, p uisystem.Palette, title string, fn func()) {
	ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).
		Border(1, p.Border).Padding(18, 20).Gap(12).Children(func() {
		ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.Fg)
		fn()
	})
}

func themeSwitchLabel(dark bool) string {
	if dark {
		return "当前：曜石暗色（切到银霜浅色）"
	}
	return "当前：银霜浅色（切到曜石暗色）"
}
