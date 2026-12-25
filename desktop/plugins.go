// Aporis 桌面端「插件与自定义」板块：
// 官方教学风格与已加载规则包、双层护栏实时调控、自定义教学风格规则包表单。
package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/plugin"
)

// pluginsViewFilter 是「插件与自定义」板块顶部分段筛选的当前值：
// "all"（默认，完整可滚总览）/ "capability"（仅外部能力插件与官方目录）/ "teaching"（仅规则包、护栏与自定义表单）。
var pluginsViewFilter = "all"

// viewPlugins 渲染「插件与自定义」板块（只读绑定 AppState，不改后端）。
func (s *AppState) viewPlugins(c *ui.Context) {
	t := c.Theme()
	active := s.ActiveRulePack()

	ui.Scroll(c).Fill().Padding(20).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(1040).Gap(16).Children(func() {
			s.pluginsFilterBar(c, t)
			if pluginsViewFilter == "all" {
				s.experimentCard(c, t)
			}
			if pluginsViewFilter == "capability" {
				s.pluginsCapabilitySection(c, t)
				return
			}
			s.pluginsPacksSection(c, t, active)
			if pluginsViewFilter == "all" {
				s.pluginsCapabilitySection(c, t)
			}
			s.pluginsGuardSection(c, t, active)
			s.pluginsCustomSection(c, t)
		})
	})
}

// pluginsFilterBar 渲染顶部分段胶囊：总览 / 外部能力插件 / 教学风格与护栏。
// 默认「教学与插件总览」保留完整可滚页面，并把外部能力插件提到首屏可见位置。
func (s *AppState) pluginsFilterBar(c *ui.Context, t *ui.Theme) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
		pluginsFilterChip(c, "教学与插件总览", "all")
		pluginsFilterChip(c, fmt.Sprintf("外部能力插件 (%d)", len(s.CapabilityPlugins)), "capability")
		pluginsFilterChip(c, "教学风格与护栏", "teaching")
	})
}

// pluginsFilterChip 渲染单个分段胶囊；当前项以主按钮高亮且不重复触发。
func pluginsFilterChip(c *ui.Context, label, value string) {
	if pluginsViewFilter == value {
		ui.PrimaryButton(c, label)
		return
	}
	if ui.Button(c, label).Clicked() {
		pluginsViewFilter = value
	}
}

// ---------- 区块 1：官方教学风格与已加载规则包 ----------

func (s *AppState) pluginsPacksSection(c *ui.Context, t *ui.Theme, active plugin.RulePack) {
	builtinCount, customCount := 0, 0
	for _, pack := range s.AllPacks {
		if pack.Builtin {
			builtinCount++
		} else {
			customCount++
		}
	}

	pluginsSectionHeader(c, t,
		"官方教学风格与已加载规则包",
		fmt.Sprintf("共 %d 个规则包：官方 %d 个 · 自定义 %d 个。切换后立即重建 Harness 并作用于后续问答。",
			len(s.AllPacks), builtinCount, customCount),
		func() {
			if ui.Button(c, "导入规则包 (.yaml/.json)").Clicked() {
				s.ImportRulePackDialog()
			}
		})

	if len(s.AllPacks) == 0 {
		ui.Text(c, "暂无可用规则包，请点击右上角导入。").FontSize(13).TextColor(t.TextMuted)
		return
	}

	ui.Column(c).FillWidth().Gap(10).Children(func() {
		for _, pack := range s.AllPacks {
			s.pluginsPackCard(c, t, pack, pack.ID == active.ID)
		}
	})
}

// pluginsPackCard 渲染单个规则包卡片；当前启用者以 Accent 边框高亮。
func (s *AppState) pluginsPackCard(c *ui.Context, t *ui.Theme, pack plugin.RulePack, isActive bool) {
	card := ui.Column(c).FillWidth().Padding(12).Gap(8).Radius(t.Radius).Background(t.Surface)
	if isActive {
		card = card.Border(1.5, t.Accent)
	} else {
		card = card.Border(1, t.Border)
	}

	card.Children(func() {
		// 标题行：名称 + 官方/自定义徽章 + 护栏档位徽章 + 当前使用中。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			name := strings.TrimSpace(pack.Name)
			if name == "" {
				name = "未命名规则包"
			}
			ui.Text(c, name).FontSize(15).Bold()
			if pack.Builtin {
				ui.Badge(c, "官方")
			} else {
				ui.Badge(c, "自定义")
			}
			ui.Badge(c, "护栏 · "+pluginsPresetLabel(string(pack.GuardPreset)))
			if strings.TrimSpace(pack.WeaknessNoteTemplate) != "" {
				ui.Badge(c, "自定义盲区模板")
			}
			if isActive {
				ui.Badge(c, "当前使用中")
			}
		})

		if desc := strings.TrimSpace(pack.Description); desc != "" {
			ui.Text(c, desc).FontSize(13).TextColor(t.TextMuted)
		}

		// 风格指令预览。
		if directives := strings.TrimSpace(pack.StyleDirectives); directives != "" {
			ui.Box(c).FillWidth().Padding(10).Radius(t.Radius).Background(t.Background).Children(func() {
				ui.Text(c, directives).FontSize(12).TextColor(t.TextMuted).MaxLines(3)
			})
		}

		// 操作栏。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			guardCfg := pack.ToGuardConfig(nil)
			meta := fmt.Sprintf("作者：%s · 通过阈值 %.2f · 语义复查默认%s",
				pluginsAuthorLabel(pack), guardCfg.PassThreshold, pluginsOnOff(pack.EnableSemanticCheck))
			ui.Text(c, meta).FontSize(12).TextColor(t.TextMuted).Grow(1)

			if isActive {
				ui.Text(c, "当前使用中").FontSize(13).Bold().TextColor(t.Accent)
			} else if ui.Button(c, "启用此风格").Clicked() {
				s.SelectRulePack(pack.ID)
			}
			if ui.Button(c, "导出分享").Clicked() {
				s.ExportRulePackDialog(pack)
			}
		})
	})
}

// ---------- 区块 2：双层护栏实时调控 ----------

func (s *AppState) pluginsGuardSection(c *ui.Context, t *ui.Theme, active plugin.RulePack) {
	current := strings.TrimSpace(s.Cfg.GuardPresetOverride)

	pluginsSectionHeader(c, t,
		"双层护栏实时调控",
		"第一层防泄与 Rubric 档位即时生效；第二层语义复查按需开启。",
		nil)

	pluginsCard(c, t, func() {
		// 第一层：防泄与 Rubric 档位覆盖。
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, "第一层 · 防泄与 Rubric 档位").FontSize(14).Bold()
			effective := string(active.GuardPreset)
			if current != "" {
				effective = current
			}
			ui.Textf(c, "当前生效档位：%s（规则包「%s」默认：%s）",
				pluginsPresetLabel(effective), active.Name, pluginsPresetLabel(string(active.GuardPreset))).
				FontSize(12).TextColor(t.TextMuted)
		})

		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			pluginsPresetButton(c, "跟随规则包", "", current, func(preset string) {
				s.SetGuardPresetOverride(preset)
			})
			pluginsPresetButton(c, "严格 strict", string(plugin.PresetStrict), current, func(preset string) {
				s.SetGuardPresetOverride(preset)
			})
			pluginsPresetButton(c, "均衡 balanced", string(plugin.PresetBalanced), current, func(preset string) {
				s.SetGuardPresetOverride(preset)
			})
			pluginsPresetButton(c, "宽松 relaxed", string(plugin.PresetRelaxed), current, func(preset string) {
				s.SetGuardPresetOverride(preset)
			})
		})

		ui.Divider(c)

		// 第二层：语义防剧透复查开关。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "第二层 · 语义防剧透复查").FontSize(14).Bold()
				ui.Text(c, "开启后会额外调用一次模型拦截「换大白话讲透答案」的隐蔽剧透；默认关闭以省费提速。").
					FontSize(12).TextColor(t.TextMuted)
			})
			if sw := ui.Switch(c, &s.Cfg.EnableSemanticCheck).Label("第二层语义防剧透复查"); sw.Changed() {
				s.SetLayer2Semantic(s.Cfg.EnableSemanticCheck)
			}
		})
	})
}

// ---------- 区块 3：创建自定义教学风格规则包 ----------

func (s *AppState) pluginsCustomSection(c *ui.Context, t *ui.Theme) {
	pluginsSectionHeader(c, t,
		"创建自定义教学风格规则包",
		"用大白话写下你希望导师怎么教；保存后自动加入规则包列表并立即启用。",
		nil)

	pluginsCard(c, t, func() {
		ui.Field(c, "规则包名称", func() {
			ui.TextInput(c, &s.CustomPackName).FillWidth().Placeholder("例如：苏格拉底式追问")
		})

		ui.Field(c, "一句话简介", func() {
			ui.TextInput(c, &s.CustomPackDesc).FillWidth().Placeholder("例如：只反问不解释，逼我自己说出依据")
		})

		current := strings.TrimSpace(s.CustomPackPreset)
		if current == "" {
			// 与 SaveCustomRulePack 的默认行为保持一致：留空即均衡档。
			current = string(plugin.PresetBalanced)
		}
		ui.Field(c, "护栏档位", func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				pluginsPresetButton(c, "均衡 balanced", string(plugin.PresetBalanced), current, func(preset string) {
					s.CustomPackPreset = preset
				})
				pluginsPresetButton(c, "严格 strict", string(plugin.PresetStrict), current, func(preset string) {
					s.CustomPackPreset = preset
				})
				pluginsPresetButton(c, "宽松 relaxed", string(plugin.PresetRelaxed), current, func(preset string) {
					s.CustomPackPreset = preset
				})
			})
		}).Description("不选时按「均衡 balanced」保存。")

		ui.Field(c, "教学风格指令", func() {
			ui.TextArea(c, &s.CustomPackDirectives).Height(140).FillWidth().
				Placeholder("例如：每次只提出一个具体问题；我答错时不直接纠正，先反问我的依据；只有在我连续两次卡壳后才给最小提示。")
		}).Description("这段指令会与 agent.md 一起约束导师的出题、提示与追问方式。")

		ui.Field(c, "盲区笔记 Markdown 模板（可选）", func() {
			ui.TextArea(c, &s.CustomPackWeaknessTemplate).Height(96).FillWidth().
				Placeholder("留空使用默认盲区 Markdown 格式。支持 Go 模板变量：{{.Title}} / {{.Subject}} / {{range .Items}}{{.Title}} {{.Reason}} {{.Notes}}{{end}}")
		}).Description("自定义该规则包导出到本地笔记目录的盲区文档排版，保存时自动校验模板语法。")

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, "保存后可用「导出分享」生成 .yaml/.json 规则包，发给同伴一键导入。").
				FontSize(12).TextColor(t.TextMuted).Grow(1)
			if ui.PrimaryButton(c, "保存并启用自定义规则包").Clicked() {
				s.SaveCustomRulePack()
			}
		})
	})
}

// ---------- 区块 4：外部能力插件（plugin.yaml + stdio JSON-RPC） ----------

// pluginsCapabilitySection 渲染外部能力插件管理区：已发现本地插件卡片 + 官方参考目录速览。
func (s *AppState) pluginsCapabilitySection(c *ui.Context, t *ui.Theme) {
	pluginsSectionHeader(c, t,
		"外部能力插件（stdio JSON-RPC）",
		"通过统一 plugin.yaml 扩展记忆同步、Anki 导出、外部搜索与解析能力；所有外部插件默认未信任，需明确核查权限后启用。",
		func() {
			if ui.Button(c, "刷新插件").Clicked() {
				s.RefreshCapabilityPlugins()
			}
		})

	if len(s.CapabilityPlugins) == 0 {
		pluginsCard(c, t, func() {
			ui.Text(c, "暂未发现任何外部能力插件。").FontSize(14).Bold()
			ui.Text(c, "把含 plugin.yaml（或 plugin.json）的插件目录放入 plugins/ 后，点击右上角「刷新插件」即可在此看到并授权。尚未信任的插件不会被宿主执行。").
				FontSize(12).TextColor(t.TextMuted)
		})
	} else {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for _, p := range s.CapabilityPlugins {
				s.pluginsCapabilityCard(c, t, p)
			}
		})
	}

	if len(s.PluginCatalog) > 0 {
		pluginsCard(c, t, func() {
			ui.Text(c, "官方参考目录").FontSize(14).Bold()
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				for _, entry := range s.PluginCatalog {
					ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(12).Bold()
						ui.Badge(c, pluginsCapabilityKindLabel(entry.Kind))
						ui.Text(c, entry.Description).FontSize(12).TextColor(t.TextMuted).Grow(1)
					})
				}
			})
		})
	}
}

// pluginsCapabilityCard 渲染单个外部能力插件卡片：授权状态、权限边界、命令预览与操作。
func (s *AppState) pluginsCapabilityCard(c *ui.Context, t *ui.Theme, p plugin.InstalledPlugin) {
	m := p.Manifest
	id := m.ID

	card := ui.Column(c).FillWidth().Padding(14).Gap(8).Radius(t.Radius).Background(t.Surface)
	if p.CanExecute() {
		card = card.Border(1, t.Border)
	} else {
		card = card.Border(1, t.Warning)
	}

	card.Children(func() {
		// 标题行：名称 + 版本 + 类型徽章 + 授权状态徽章。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = id
			}
			ui.Text(c, name).FontSize(15).Bold()
			if v := strings.TrimSpace(m.Version); v != "" {
				ui.Text(c, "v"+v).FontSize(12).TextColor(t.TextMuted)
			}
			ui.Badge(c, pluginsCapabilityKindLabel(m.Kind))
			switch {
			case p.Trusted && p.Enabled:
				ui.Badge(c, "已信任并启用").Background(t.Success.Alpha(0.14)).TextColor(t.Success)
			case p.Trusted:
				ui.Badge(c, "已信任未启用").Background(t.TextMuted.Alpha(0.14)).TextColor(t.TextMuted)
			default:
				ui.Badge(c, "未信任（已拦截执行）").Background(t.Warning.Alpha(0.14)).TextColor(t.Warning)
			}
		})

		if desc := strings.TrimSpace(m.Description); desc != "" {
			ui.Text(c, desc).FontSize(13).TextColor(t.TextMuted)
		}

		// 权限声明行：启用前让用户看清边界。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			ui.Text(c, "权限：").FontSize(12).TextColor(t.TextMuted)
			if len(m.Permissions) == 0 {
				ui.Text(c, "未声明额外权限").FontSize(12).TextColor(t.TextMuted)
			}
			for _, perm := range m.Permissions {
				perm = strings.TrimSpace(perm)
				if perm == "" {
					continue
				}
				ui.Badge(c, perm).Background(t.Warning.Alpha(0.14)).TextColor(t.Warning)
			}
		})

		// 执行命令预览。
		if len(m.Command) > 0 {
			ui.Text(c, "执行命令："+strings.Join(m.Command, " ")).
				FontSize(12).TextColor(t.TextMuted).Font("monospace").MaxLines(2)
		}

		if status := strings.TrimSpace(s.PluginStatuses[id]); status != "" {
			ui.Text(c, "执行结果："+status).FontSize(12).TextColor(t.Success)
		}
		if lastErr := strings.TrimSpace(p.LastError); lastErr != "" {
			ui.Text(c, "最近错误："+lastErr).FontSize(12).TextColor(t.Danger)
		}

		// 操作行。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			switch {
			case !p.Trusted:
				if ui.PrimaryButton(c, "信任并启用").Clicked() {
					s.SetPluginTrustAndEnable(id, true, true)
				}
			case p.Enabled:
				if ui.Button(c, "停用").Clicked() {
					s.SetPluginTrustAndEnable(id, true, false)
				}
				if ui.Button(c, "撤销信任").Clicked() {
					s.SetPluginTrustAndEnable(id, false, false)
				}
			default:
				if ui.PrimaryButton(c, "启用").Clicked() {
					s.SetPluginTrustAndEnable(id, true, true)
				}
				if ui.Button(c, "撤销信任").Clicked() {
					s.SetPluginTrustAndEnable(id, false, false)
				}
			}

			if ui.Button(c, "连通检测").Disabled(s.Busy || !p.CanExecute()).Clicked() {
				s.PingCapabilityPluginAsync(id)
			}
			if ui.Button(c, pluginsCapabilityRunLabel(m.Kind)).Disabled(s.Busy || !p.CanExecute()).Clicked() {
				s.RunCapabilityPluginAsync(id)
			}
		})
	})
}

// pluginsCapabilityKindLabel 把插件类型映射为中文标签。
func pluginsCapabilityKindLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case plugin.KindMemorySync:
		return "记忆同步"
	case plugin.KindExporter:
		return "导出器"
	case plugin.KindSearcher:
		return "搜索源"
	case plugin.KindIngester:
		return "解析器"
	case plugin.CatalogKindRulePack:
		return "规则包"
	default:
		if strings.TrimSpace(kind) == "" {
			return "未知类型"
		}
		return strings.TrimSpace(kind)
	}
}

// pluginsCapabilityRunLabel 按插件类型给出执行按钮文案。
func pluginsCapabilityRunLabel(kind string) string {
	switch strings.TrimSpace(kind) {
	case plugin.KindExporter:
		return "立即导出 TSV"
	case plugin.KindMemorySync:
		return "同步记忆"
	default:
		return "测试运行"
	}
}

// ---------- 板块内共用的小部件 ----------

// pluginsSectionHeader 渲染区块标题（标题 + 说明 + 可选右侧操作）。
func pluginsSectionHeader(c *ui.Context, t *ui.Theme, title, subtitle string, action func()) {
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

// pluginsCard 渲染一个表层卡片容器。
func pluginsCard(c *ui.Context, t *ui.Theme, fn func()) {
	ui.Column(c).FillWidth().Padding(16).Gap(14).Radius(t.Radius).
		Background(t.Surface).Border(1, t.Border).Children(fn)
}

// pluginsPresetButton 渲染档位按钮组中的一项；当前项以主按钮高亮且不重复触发。
func pluginsPresetButton(c *ui.Context, label, value, current string, apply func(preset string)) {
	if strings.TrimSpace(current) == value {
		ui.PrimaryButton(c, label)
		return
	}
	if ui.Button(c, label).Clicked() {
		apply(value)
	}
}

func pluginsPresetLabel(preset string) string {
	switch plugin.GuardPreset(strings.TrimSpace(preset)) {
	case plugin.PresetStrict:
		return "严格 strict"
	case plugin.PresetBalanced:
		return "均衡 balanced"
	case plugin.PresetRelaxed:
		return "宽松 relaxed"
	default:
		if strings.TrimSpace(preset) == "" {
			return "未指定"
		}
		return strings.TrimSpace(preset)
	}
}

func pluginsAuthorLabel(pack plugin.RulePack) string {
	if author := strings.TrimSpace(pack.Author); author != "" {
		return author
	}
	if pack.Builtin {
		return "Aporis"
	}
	return "用户"
}

func pluginsOnOff(on bool) string {
	if on {
		return "开"
	}
	return "关"
}

func (s *AppState) experimentCard(c *ui.Context, t *ui.Theme) {
	accent := learningAccent(t, s.Cfg.DarkMode)
	disabled := s.Busy || !s.studying() || s.FreeAskQuestion != "" || s.deskBlocked()
	status := "仅填入草稿"
	statusColor := t.TextMuted
	note := "点选后仅写入学习输入框，可先编辑再决定是否发送；也可在学习输入框的「+」菜单中快速填入。"
	noteColor := t.TextMuted
	codeTip := "将几行受限 Starlark 样例带回学习输入框编辑，先不发送"
	if !s.studying() {
		status = "未打开资料"
		statusColor = accent
		note = "请先打开一份学习资料，再将实验样例带回学习输入框。"
		noteColor = accent
		codeTip = "请先打开学习资料后再填入样例"
	} else if s.FreeAskQuestion != "" {
		status = "输入框已有草稿"
		statusColor = accent
		note = "学习输入框已有草稿，请先发送或清空后再填入样例。"
		noteColor = accent
		codeTip = "输入框已有草稿，请先发送或清空"
	} else if s.Busy {
		status = "回复中"
		note = "当前正在处理中，请稍候再填入实验样例。"
		codeTip = "当前正在处理中，请稍后再试"
	}
	ui.Column(c).Key("experiment-card").FillWidth().Padding(13, 18).Gap(7).Radius(12).Background(t.Accent.Alpha(0.09)).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "本地实验").FontSize(12).Bold().TextColor(accent)
			ui.Text(c, "178 条 Wine 样本  ·  Starlark 无需安装 Python，不支持导入包").FontSize(12).Grow(1).SingleLine().TextColor(t.TextMuted)
			ui.Text(c, status).FontSize(12).SingleLine().TextColor(statusColor)
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "试试一组数据，或运行几行代码").FontSize(16).Bold().Grow(1).MaxLines(2)
			if ui.PrimaryButton(c, "Wine 分类对比").Disabled(disabled).Clicked() {
				s.draftExperiment(false)
			}
			if s.textButton(c, t, "试几行代码", codeTip, false).Disabled(disabled).Clicked() {
				s.draftExperiment(true)
			}
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, note).FontSize(12).Grow(1).MaxLines(2).TextColor(noteColor)
		})
	})
}

func (s *AppState) draftExperiment(code bool) {
	if s.Busy || !s.studying() || s.FreeAskQuestion != "" || s.deskBlocked() {
		return
	}
	s.FreeAskQuestion = "运行 Wine 数据集的 KNN 标准化对比实验，k=4，随机种子 42。解释为什么要只用训练集拟合标准化参数。"
	if code {
		s.FreeAskQuestion = "运行这段代码\n```starlark\npoint = [3, 4]\nprint(sqrt(sum([x*x for x in point])))\n```"
	}
	s.switchTab(TabWorkbench)
	s.focusChatDraft = true
	wbComposerMode = "freeask"
}
