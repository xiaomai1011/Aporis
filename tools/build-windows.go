//go:build ignore

// Run from the repository root with go run ./tools/build-windows.go [-o ...].
// MyGo v0.11.1 holds one WebView2 environment reference after all views
// have closed. Release it on the UI thread before Windows unloads WebView2.
// Only patch a temporary copy. Remove this workaround when upgrading MyGo.
// After building, embed desktop/brand/app.png as the PE icon resource.
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func main() {
	output := flag.String("o", "bin/Aporis.exe", "Windows executable")
	overlay := flag.String("overlay", "", "optional Go build overlay")
	icon := flag.String("icon", "desktop/brand/app.png", "source icon PNG")
	flag.Parse()
	if err := build(*output, *overlay); err != nil {
		log.Fatal(err)
	}
	if err := embedIcon(*output, *icon); err != nil {
		log.Fatal(err)
	}
}

func runGo(args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func build(output, overlay string) error {
	const module = "github.com/egoist/mygo"
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Version}}|{{.Dir}}", module)
	cmd.Stderr = os.Stderr
	info, err := cmd.Output()
	if err != nil {
		return err
	}
	version, dir, ok := strings.Cut(strings.TrimSpace(string(info)), "|")
	if !ok || version != "v0.11.1" || dir == "" {
		return fmt.Errorf("review the WebView2 shutdown workaround for MyGo %s", version)
	}
	tmp, err := os.MkdirTemp("", "aporis-mygo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "mygo")
	if err = os.CopyFS(local, os.DirFS(dir)); err != nil {
		return err
	}
	app := filepath.Join(local, "internal", "windows", "app.go")
	data, err := os.ReadFile(app)
	if err != nil {
		return err
	}
	const before = "\tb.running = false"
	if strings.Count(string(data), before) != 1 {
		return fmt.Errorf("unexpected MyGo event loop, check %s", version)
	}
	patched := strings.Replace(string(data), before, before+"\n\tif b.env != 0 {\n\t\trelease(b.env)\n\t\tb.env = 0\n\t}", 1)
	if err = os.WriteFile(app, []byte(patched), 0644); err != nil {
		return err
	}

	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(tmp, name), data, 0600); err != nil {
			return err
		}
	}
	modfile := "-modfile=" + filepath.Join(tmp, "go.mod")
	if err = runGo("mod", "edit", modfile, "-replace="+module+"="+local); err != nil {
		return err
	}
	args := []string{"build", modfile, "-ldflags", "-H=windowsgui -X main.webViewCleanup=enabled", "-o", output}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	return runGo(append(args, "./desktop")...)
}

// embedIcon uses the Windows resource API so no external tool is needed.
// Icons are stored as PNG entries (Vista+), matching the source image.
func embedIcon(exe, icon string) error {
	f, err := os.Open(icon)
	if err != nil {
		return fmt.Errorf("icon: %w", err)
	}
	src, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("icon %s: %w", icon, err)
	}

	sizes := []int{16, 32, 48, 64, 128, 256}
	var images [][]byte
	for _, size := range sizes {
		var buf bytes.Buffer
		if err := png.Encode(&buf, resizeIcon(src, size)); err != nil {
			return err
		}
		images = append(images, buf.Bytes())
	}
	// GRPICONDIR header plus one GRPICONDIRENTRY per image (14 bytes each).
	group := make([]byte, 6+14*len(sizes))
	binary.LittleEndian.PutUint16(group[2:], 1)
	binary.LittleEndian.PutUint16(group[4:], uint16(len(sizes)))
	for i, size := range sizes {
		e := group[6+14*i:]
		if size == 256 {
			size = 0 // 0 encodes 256 in icon directory entries
		}
		e[0], e[1] = byte(size), byte(size)
		binary.LittleEndian.PutUint16(e[4:], 1)  // planes
		binary.LittleEndian.PutUint16(e[6:], 32) // bit count
		binary.LittleEndian.PutUint32(e[8:], uint32(len(images[i])))
		binary.LittleEndian.PutUint16(e[12:], uint16(i+1))
	}

	abs, err := filepath.Abs(exe)
	if err != nil {
		return err
	}
	path, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return err
	}
	k32 := syscall.NewLazyDLL("kernel32.dll")
	begin := k32.NewProc("BeginUpdateResourceW")
	update := k32.NewProc("UpdateResourceW")
	end := k32.NewProc("EndUpdateResourceW")
	h, _, callErr := begin.Call(uintptr(unsafe.Pointer(path)), 0)
	if h == 0 {
		return fmt.Errorf("BeginUpdateResource: %w", callErr)
	}
	committed := false
	defer func() {
		if !committed {
			end.Call(h, 1) // discard partial update
		}
	}()
	apply := func(kind, name uintptr, data []byte) error {
		ptr := uintptr(0)
		if len(data) > 0 {
			ptr = uintptr(unsafe.Pointer(&data[0]))
		}
		r, _, err := update.Call(h, kind, name, 0x0409, ptr, uintptr(len(data)))
		if r == 0 {
			return fmt.Errorf("UpdateResource(%d/%d): %w", kind, name, err)
		}
		return nil
	}
	for i, data := range images {
		if err := apply(3, uintptr(i+1), data); err != nil { // RT_ICON
			return err
		}
	}
	if err := apply(14, 1, group); err != nil { // RT_GROUP_ICON
		return err
	}
	r, _, callErr := end.Call(h, 0)
	if r == 0 {
		return fmt.Errorf("EndUpdateResource: %w", callErr)
	}
	committed = true
	return nil
}

// resizeIcon downscales with premultiplied-alpha box averaging to avoid halos.
func resizeIcon(src image.Image, size int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		y0, y1 := y*sh/size, (y+1)*sh/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0, x1 := x*sw/size, (x+1)*sw/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			if a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8((r * 0xffff / a) >> 8),
				G: uint8((g * 0xffff / a) >> 8),
				B: uint8((bl * 0xffff / a) >> 8),
				A: uint8(a / n >> 8),
			})
		}
	}
	return dst
}
