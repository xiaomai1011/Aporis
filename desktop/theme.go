package main

import (
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// Warm paper in daylight, slate in dark mode.
func aporisTheme(dark bool) *ui.Theme {
	if !dark {
		t := ui.LightTheme()
		t.Background = ui.Hex("#FAF8F4")
		t.Surface = ui.Hex("#F2EFE9")
		t.SurfaceHover = ui.Hex("#E8E3DA")
		t.SurfacePressed = ui.Hex("#DED8CC")
		t.Border = ui.Hex("#E3DDD3")
		t.Text = ui.Hex("#1E212B")
		t.TextMuted = ui.Hex("#656B7A")
		t.Accent = ui.Hex("#4E46D8")
		t.AccentHover = ui.Hex("#423AC4")
		t.AccentPressed = ui.Hex("#3730AC")
		t.AccentText = ui.Hex("#FFFFFF")
		t.InactiveAccent = ui.Hex("#645CE0")
		t.Success = ui.Hex("#1F8A5B")
		t.Warning = ui.Hex("#C47418")
		t.Danger = ui.Hex("#C93B3B")
		t.Selection = ui.RGBA(78, 70, 216, 0.18)
		t.Focus = ui.RGBA(78, 70, 216, 0.50)
		t.Scrollbar = ui.RGBA(30, 33, 43, 0.22)
		t.Radius = 10
		t.FontSize = 14
		return t
	}

	t := ui.DarkTheme()
	t.Background = ui.Hex("#111620")
	t.Surface = ui.Hex("#171D2B")
	t.SurfaceHover = ui.Hex("#20283A")
	t.SurfacePressed = ui.Hex("#283248")
	t.Border = ui.Hex("#252E42")
	t.Text = ui.Hex("#E9EEF7")
	t.TextMuted = ui.Hex("#8D99B0")
	t.Accent = ui.Hex("#6661EB")
	t.AccentHover = ui.Hex("#7974F2")
	t.AccentPressed = ui.Hex("#544FD8")
	t.AccentText = ui.Hex("#FFFFFF")
	t.InactiveAccent = ui.Hex("#544FD8")
	t.Success = ui.Hex("#34B97E")
	t.Warning = ui.Hex("#E59A38")
	t.Danger = ui.Hex("#E55C5C")
	t.Selection = ui.RGBA(102, 97, 235, 0.34)
	t.Focus = ui.RGBA(121, 116, 242, 0.62)
	t.Scrollbar = ui.RGBA(233, 238, 247, 0.22)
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

// Small labels need more contrast than a filled primary button.
func learningAccent(t *ui.Theme, dark bool) ui.Color {
	if dark {
		return ui.Hex("#B1ACFF")
	}
	return t.Accent
}
