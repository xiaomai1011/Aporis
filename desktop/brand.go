package main

import (
	_ "embed"
	"github.com/egoist/mygo/ui"
)

//go:embed brand/app.png
var brandPNG []byte

var brandImage, brandDecodeErr = ui.DecodeImage(brandPNG)

func brandMark(c *ui.Context, size float32) {
	if brandDecodeErr != nil {
		ui.Text(c, "A").FontSize(size * 0.7).Bold()
		return
	}
	ui.Image(c, brandImage).Fit(ui.Contain).Size(size, size).Shrink(0)
}
