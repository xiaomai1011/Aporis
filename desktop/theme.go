package main

import (
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// aporisTheme 返回 Aporis 桌面端的主题。
//
// 深色模式是默认外观：以 ui.DarkTheme() 为底，换成对标 Lody / Linear 的中性炭黑层级
// （背景 < 侧栏 < 悬停 < 按下），不带蓝调的深邃灰让主对话画布最安静、侧栏次之。
// 强调色用靛蓝 #5B63F6 配纯白文字，对比度约 4.6:1，主按钮在深色下不再发暗。
// 浅色模式以 ui.LightTheme() 为底，换成清爽纸白层级：纯白画布 + 极浅灰侧栏。
func aporisTheme(dark bool) *ui.Theme {
	if !dark {
		t := ui.LightTheme()
		t.Background = ui.Hex("#FFFFFF")
		t.Surface = ui.Hex("#F6F7F9")
		t.SurfaceHover = ui.Hex("#ECEEF2")
		t.SurfacePressed = ui.Hex("#E3E6EE")
		t.Border = ui.Hex("#E5E7EB")
		t.Text = ui.Hex("#111318")
		t.TextMuted = ui.Hex("#6B7280")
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
		t.Radius = 10
		t.FontSize = 14
		return t
	}

	t := ui.DarkTheme()
	t.Background = ui.Hex("#0E0F12")
	t.Surface = ui.Hex("#141519")
	t.SurfaceHover = ui.Hex("#1C1E24")
	t.SurfacePressed = ui.Hex("#23262E")
	t.Border = ui.Hex("#23262F")
	t.Text = ui.Hex("#ECEEF2")
	t.TextMuted = ui.Hex("#888E9B")
	t.Accent = ui.Hex("#5B63F6")
	t.AccentHover = ui.Hex("#6E76FA")
	t.AccentPressed = ui.Hex("#4B52DF")
	t.AccentText = ui.Hex("#FFFFFF")
	t.InactiveAccent = ui.Hex("#4B52DF")
	t.Success = ui.Hex("#22C55E")
	t.Warning = ui.Hex("#F59E0B")
	t.Danger = ui.Hex("#EF4444")
	t.Selection = ui.RGBA(91, 99, 246, 0.36)
	t.Focus = ui.RGBA(110, 118, 250, 0.65)
	t.Scrollbar = ui.RGBA(255, 255, 255, 0.24)
	t.Radius = 10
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
	case ingest.TypeDOCX:
		return "DOCX"
	case ingest.TypeImage:
		return "图片"
	default:
		return "资料"
	}
}
