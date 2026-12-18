// pedagogy-harness 桌面端（MyGo Native UI）Phase 0 冒烟窗口。
package main

import (
	"fmt"
	"log"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/xiaomai1011/pedagogy-harness/core/engine"
)

const markdownSample = `### 中文 Markdown 渲染示例

- **本地优先**：资料与学习记录保存在本机
- 支持 *原生 UI* 与 Windows 中文输入法
- 预留插件与自定义规则扩展入口

> 提示：在输入框中输入文字，点击“更新预览”查看状态。`

type state struct {
	agentStatus string
	input       string
	preview     string
	md          markdown.Options
}

func newState() *state {
	return &state{
		agentStatus: loadAgentStatus(),
		preview:     "（尚未输入内容）",
	}
}

func loadAgentStatus() string {
	spec, err := engine.LoadAgentSpec(engine.DefaultAgentSpecPath)
	if err != nil {
		return "未加载：" + err.Error()
	}
	return fmt.Sprintf("已加载（%d 字）", utf8.RuneCountInString(spec))
}

func (s *state) view(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Fill().Padding(24).Gap(12).Children(func() {
		ui.Text(c, engine.AppName).FontSize(26).Bold()
		ui.Textf(c, "版本 %s · 纯 Go + MyGo Native UI 本地学习 Harness", engine.AppVersion).FontSize(13).TextColor(t.TextMuted)
		ui.Textf(c, "Agent 规范（%s）：%s", engine.DefaultAgentSpecPath, s.agentStatus).FontSize(13)

		ui.Row(c).Gap(8).Children(func() {
			in := ui.TextInput(c, &s.input).Placeholder("输入中文，测试输入法与排版…").Grow(1).AutoFocus()
			if ui.PrimaryButton(c, "更新预览").Clicked() || in.Submitted() {
				if s.input == "" {
					s.preview = "（尚未输入内容）"
				} else {
					s.preview = fmt.Sprintf("已接收：%s（%d 字）", s.input, utf8.RuneCountInString(s.input))
				}
			}
		})
		ui.Text(c, "预览状态："+s.preview).FontSize(14)

		ui.Scroll(c).Grow(1).Children(func() {
			markdown.View(c, markdownSample, &s.md)
		})
	})
}

func main() {
	s := newState()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   fmt.Sprintf("学习 Harness · %s %s", engine.AppName, engine.AppVersion),
			Width:   720,
			Height:  560,
			Content: ui.View(s.view),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
