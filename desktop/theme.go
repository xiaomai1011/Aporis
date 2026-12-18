package main

import (
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// aporisTheme 返回 Aporis 桌面端的主题。
//
// 深色模式是默认外观：以 ui.DarkTheme() 为底，换成黑曜石暗灰层级
// （背景 < 面板 < 悬停 < 按下），并把主按钮的强调色提到靛蓝 #6366F1、
// 配纯白文字，对比度约 4.5:1，修掉 Phase 0 深色主按钮发暗的问题。
// 浅色模式以 ui.LightTheme() 为底，换成纸感白面板与同色系靛蓝强调色。
func aporisTheme(dark bool) *ui.Theme {
	if !dark {
		t := ui.LightTheme()
		t.Background = ui.Hex("#F7F8FB")
		t.Surface = ui.Hex("#FFFFFF")
		t.SurfaceHover = ui.Hex("#F1F3F9")
		t.SurfacePressed = ui.Hex("#E6EAF3")
		t.Border = ui.Hex("#DCE2EE")
		t.Text = ui.Hex("#131722")
		t.TextMuted = ui.Hex("#5B667A")
		t.Accent = ui.Hex("#4F46E5")
		t.AccentHover = ui.Hex("#4338CA")
		t.AccentPressed = ui.Hex("#3730A3")
		t.AccentText = ui.Hex("#FFFFFF")
		t.InactiveAccent = ui.Hex("#4338CA")
		t.Success = ui.Hex("#16A34A")
		t.Warning = ui.Hex("#D97706")
		t.Danger = ui.Hex("#DC2626")
		t.Selection = ui.RGBA(79, 70, 229, 0.22)
		t.Focus = ui.RGBA(79, 70, 229, 0.55)
		t.Scrollbar = ui.RGBA(0, 0, 0, 0.30)
		t.Radius = 8
		t.FontSize = 14
		return t
	}

	t := ui.DarkTheme()
	t.Background = ui.Hex("#0D1017")
	t.Surface = ui.Hex("#151923")
	t.SurfaceHover = ui.Hex("#1E2433")
	t.SurfacePressed = ui.Hex("#262E42")
	t.Border = ui.Hex("#283044")
	t.Text = ui.Hex("#EEF2F8")
	t.TextMuted = ui.Hex("#8E9BB2")
	t.Accent = ui.Hex("#6366F1")
	t.AccentHover = ui.Hex("#7578F5")
	t.AccentPressed = ui.Hex("#4F46E5")
	t.AccentText = ui.Hex("#FFFFFF")
	t.InactiveAccent = ui.Hex("#4F46E5")
	t.Success = ui.Hex("#22C55E")
	t.Warning = ui.Hex("#F59E0B")
	t.Danger = ui.Hex("#EF4444")
	t.Selection = ui.RGBA(99, 102, 241, 0.38)
	t.Focus = ui.RGBA(129, 140, 248, 0.65)
	t.Scrollbar = ui.RGBA(255, 255, 255, 0.28)
	t.Radius = 8
	t.FontSize = 14
	return t
}

// statusBadgeColor 返回掌握状态对应的语义色：
// 独立掌握→成功色，盲区/人工盲区→危险色，人工标熟→强调色，未测→弱化文字色。
func statusBadgeColor(t *ui.Theme, status memory.MasteryStatus) ui.Color {
	switch status {
	case memory.StatusMastered:
		return t.Success
	case memory.StatusWeakness, memory.StatusManualWeakness:
		return t.Danger
	case memory.StatusManualMastered:
		return t.Accent
	default:
		return t.TextMuted
	}
}

// aporisRoleColor 返回对话消息角色对应的左边框与标题色。
func aporisRoleColor(t *ui.Theme, role string) ui.Color {
	switch role {
	case "tutor":
		return t.Accent
	case "user":
		return t.TextMuted
	case "hint":
		return t.Warning
	case "verdict":
		return t.Success
	case "error":
		return t.Danger
	default:
		return t.TextMuted
	}
}

// aporisRoleBackground 返回对话消息角色的卡片底色。
func aporisRoleBackground(t *ui.Theme, role string) ui.Color {
	switch role {
	case "user":
		return t.SurfaceHover
	case "hint":
		return t.Warning.Alpha(0.08)
	case "verdict":
		return t.Success.Alpha(0.08)
	case "error":
		return t.Danger.Alpha(0.10)
	case "system":
		return t.Background
	default:
		return t.Surface
	}
}

// aporisRoleLabel 返回对话消息角色的中文标题。
func aporisRoleLabel(role string) string {
	switch role {
	case "tutor":
		return "导师"
	case "user":
		return "你"
	case "hint":
		return "提示"
	case "verdict":
		return "判定"
	case "error":
		return "错误"
	case "system":
		return "系统"
	default:
		return role
	}
}

// aporisSourceTypeLabel 返回资料类型的中文短标签。
func aporisSourceTypeLabel(sourceType string) string {
	switch sourceType {
	case ingest.TypeMarkdown:
		return "MD"
	case ingest.TypeText:
		return "TXT"
	case ingest.TypeCode:
		return "代码"
	case ingest.TypePDF:
		return "PDF"
	case ingest.TypeImage:
		return "图片"
	default:
		return "资料"
	}
}
