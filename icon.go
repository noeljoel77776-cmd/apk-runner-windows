package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"strings"

	"github.com/shogo82148/androidbinary"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// apkIcon renders an app's launcher icon, including Android 8+ "adaptive"
// icons (an XML file naming a background and a foreground layer).
func apkIcon(path string) (image.Image, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) ([]byte, error) {
		f := files[name]
		if f == nil {
			return nil, errors.New("missing " + name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	arsc, err := read("resources.arsc")
	if err != nil {
		return nil, err
	}
	table, err := androidbinary.NewTableFile(bytes.NewReader(arsc))
	if err != nil {
		return nil, err
	}
	mf, err := read("AndroidManifest.xml")
	if err != nil {
		return nil, err
	}
	xf, err := androidbinary.NewXMLFile(bytes.NewReader(mf))
	if err != nil {
		return nil, err
	}
	var manifest struct {
		App struct {
			Icon      string `xml:"http://schemas.android.com/apk/res/android icon,attr"`
			RoundIcon string `xml:"http://schemas.android.com/apk/res/android roundIcon,attr"`
		} `xml:"application"`
	}
	if err := xf.Decode(&manifest, nil, nil); err != nil {
		return nil, err
	}
	r := &iconResolver{table: table, read: read, cfg: &androidbinary.ResTableConfig{Density: 640, SDKVersion: 34}}
	for _, ref := range []string{manifest.App.Icon, manifest.App.RoundIcon} {
		if ref == "" {
			continue
		}
		if img := r.render(ref, 0); img != nil {
			return roundMask(img), nil
		}
	}
	return nil, errors.New("no usable icon")
}

type iconResolver struct {
	table *androidbinary.TableFile
	read  func(string) ([]byte, error)
	cfg   *androidbinary.ResTableConfig
}

const iconSize = 256

// render turns a resource reference into an image: a bitmap, a color, or an
// adaptive icon. Vector drawables can't be drawn and return nil.
func (r *iconResolver) render(ref string, depth int) image.Image {
	if depth > 4 {
		return nil
	}
	if !androidbinary.IsResID(ref) {
		return r.file(ref, depth)
	}
	id, err := androidbinary.ParseResID(ref)
	if err != nil {
		return nil
	}
	v, err := r.table.GetResource(id, r.cfg)
	if err != nil {
		return nil
	}
	switch val := v.(type) {
	case string:
		return r.file(val, depth)
	case uint32:
		// either a reference to another resource or an ARGB color
		if _, err := r.table.GetResource(androidbinary.ResID(val), r.cfg); err == nil && val>>24 >= 0x01 && val>>24 <= 0x7f {
			return r.render("@0x"+strings.ToUpper(hex8(val)), depth+1)
		}
		return solid(color.NRGBA{uint8(val >> 16), uint8(val >> 8), uint8(val), uint8(val >> 24)})
	}
	return nil
}

func hex8(v uint32) string {
	const digits = "0123456789ABCDEF"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = digits[v&0xF]
		v >>= 4
	}
	return string(b)
}

func solid(c color.Color) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	draw.Draw(img, img.Bounds(), &image.Uniform{c}, image.Point{}, draw.Src)
	return img
}

func (r *iconResolver) file(path string, depth int) image.Image {
	data, err := r.read(path)
	if err != nil {
		return nil
	}
	if !strings.HasSuffix(strings.ToLower(path), ".xml") {
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil
		}
		return img
	}
	xf, err := androidbinary.NewXMLFile(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var adaptive struct {
		XMLName    struct{} `xml:"adaptive-icon"`
		Background struct {
			Drawable string `xml:"http://schemas.android.com/apk/res/android drawable,attr"`
		} `xml:"background"`
		Foreground struct {
			Drawable string `xml:"http://schemas.android.com/apk/res/android drawable,attr"`
		} `xml:"foreground"`
	}
	if err := xf.Decode(&adaptive, nil, nil); err == nil && adaptive.Foreground.Drawable != "" {
		fg := r.render(adaptive.Foreground.Drawable, depth+1)
		if fg == nil {
			return nil
		}
		out := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
		draw.Draw(out, out.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
		if adaptive.Background.Drawable != "" {
			if bg := r.render(adaptive.Background.Drawable, depth+1); bg != nil {
				drawLayer(out, bg)
			}
		}
		drawLayer(out, fg)
		return out
	}
	// <bitmap android:src=...> wrappers
	var bitmap struct {
		Src string `xml:"http://schemas.android.com/apk/res/android src,attr"`
	}
	if err := xf.Decode(&bitmap, nil, nil); err == nil && bitmap.Src != "" {
		return r.render(bitmap.Src, depth+1)
	}
	return nil
}

// drawLayer draws an adaptive layer: layers are 108dp and launchers show the
// middle 72dp, so the outer sixth on each side is cropped.
func drawLayer(dst *image.NRGBA, layer image.Image) {
	b := layer.Bounds()
	cx, cy := b.Dx()/6, b.Dy()/6
	src := image.Rect(b.Min.X+cx, b.Min.Y+cy, b.Max.X-cx, b.Max.Y-cy)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), layer, src, xdraw.Over, nil)
}

// roundMask gives the icon soft rounded corners, like a launcher would.
func roundMask(src image.Image) image.Image {
	out := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	xdraw.CatmullRom.Scale(out, out.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	rad := float64(iconSize) * 0.22
	for y := 0; y < iconSize; y++ {
		for x := 0; x < iconSize; x++ {
			fx, fy := float64(x)+.5, float64(y)+.5
			cx := math.Max(rad, math.Min(iconSize-rad, fx))
			cy := math.Max(rad, math.Min(iconSize-rad, fy))
			d := math.Hypot(fx-cx, fy-cy) - rad
			if d <= -0.5 {
				continue
			}
			a := math.Max(0, 0.5-d)
			c := out.NRGBAAt(x, y)
			c.A = uint8(float64(c.A) * math.Min(1, a))
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}
