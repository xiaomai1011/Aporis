// Aporis v2 desktop entry: pure Go + MyGo Native GPU UI + single persistent Studio WebView.
package main

import (
	"fmt"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/desktop/studio"
)

func main() {
	if experiment.Worker() {
		return
	}
	mygo.App.SetName(engine.BrandName)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	// Bind StudioBridge once before creating any WebView.
	studio.GlobalBridge()

	mygo.App.WhenReady(func() {
		st, err := NewAppState(StateOptions{})
		if err != nil {
			log.Printf("%s 启动失败：%v", engine.BrandName, err)
			mygo.Dialog.Error(engine.BrandName+" 启动失败", "初始化本地学习工作台失败：\n"+err.Error())
			mygo.App.Quit()
			return
		}

		bg := "#F7F8FA"
		if st.Cfg.DarkMode {
			bg = "#0B0C0F"
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             fmt.Sprintf("%s — %s", engine.BrandName, engine.AppTagline),
			Width:             1440,
			Height:            880,
			MinWidth:          1040,
			MinHeight:         680,
			BackgroundColor:   bg,
			TitleBarStyle:     mygo.TitleBarHidden,
			TitleBarHeight:    v2CrownHeight + 7,
			HideWindowButtons: true,
			Vibrancy:          mygo.VibrancyTabbed,
			Content:           ui.View(st.view),
		})
		st.window = win
		st.syncWindowAppearance()
		if err := win.SetIcon(brandPNG); err != nil {
			log.Printf("加载窗口图标失败：%v", err)
		}
		win.OnClose(func(_ *mygo.CloseEvent) { _ = st.Close() })

		mygo.App.OnSecondInstance(func(_ []string, _ string) {
			win.Restore()
			win.Show()
			win.Focus()
		})
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
