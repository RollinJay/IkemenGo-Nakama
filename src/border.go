package main

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"strings"
)

func (m *Motif) drawBorderLayer(layer BorderLayerProperties) {
	if layer.AnimData == nil && layer.Text.TextSpriteData == nil && layer.Overlay.RectData == nil {
		return
	}
	if layer.AnimData != nil {
		layer.AnimData.Update(false)
	}
	if layer.Text.TextSpriteData != nil {
		layer.Text.TextSpriteData.Update()
	}
	if layer.Overlay.RectData != nil {
		layer.Overlay.RectData.Update()
	}
	for ln := int16(0); ln <= 3; ln++ {
		if layer.AnimData != nil {
			layer.AnimData.Draw(ln)
		}
		if layer.Text.TextSpriteData != nil {
			layer.Text.TextSpriteData.Draw(ln)
		}
		if layer.Overlay.RectData != nil {
			layer.Overlay.RectData.Draw(ln)
		}
	}
}

func (m *Motif) drawBorderBackground() {
	if !sys.presentationEnabled() || !m.Border.Enabled {
		return
	}
	m.drawBorderLayer(m.Border.Background)
}

func (m *Motif) drawBorderForeground() {
	if !sys.presentationEnabled() || !m.Border.Enabled {
		return
	}
	m.drawBorderLayer(m.Border.Foreground)
}

// borderImage is the border picture as a texture, drawn in canvas pixels.
type borderImage struct {
	tex  Texture
	w, h int32
}

// borderArtState caches the border picture for the motif and settings it
// was loaded for (key): it is loaded once, on the first bordered frame, so
// an unbordered game never decodes it or holds its texture.
type borderArtState struct {
	key string
	img *borderImage
}

// borderImageSource returns the border picture's path as set, and whether
// it was set explicitly (screenpack key or config) rather than being the
// engine default. Order: the screenpack's [Border] image.file (empty turns the
// picture off), else config Video.Border.Image, else the default
// image.file of defaultMotif.ini (border.png, found in data/).
func (s *System) borderImageSource(m *Motif) (path string, explicit bool) {
	if m.UserIniFile != nil && hasUserKey(m.UserIniFile, "Border", "image.file") {
		return strings.TrimSpace(m.Border.Image.File), true
	}
	if p := strings.TrimSpace(s.cfg.Video.Border.Image); p != "" {
		return p, true
	}
	path = strings.TrimSpace(m.Border.Image.File)
	if path == "" && m.IniFile == nil {
		// No motif loaded (quick VS without -loadmotif): defaultMotif.ini's value.
		path = "border.png"
	}
	return path, false
}

// loadBorderImage decodes a PNG (RGB or RGBA) to straight RGBA.
func loadBorderImage(path string) (*image.NRGBA, error) {
	f, err := OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	rect := img.Bounds()
	if rect.Dx() <= 0 || rect.Dy() <= 0 || rect.Dx() > math.MaxUint16 || rect.Dy() > math.MaxUint16 {
		return nil, fmt.Errorf("%s: unsupported size %dx%d", path, rect.Dx(), rect.Dy())
	}
	nrgba := image.NewNRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(nrgba, nrgba.Bounds(), img, rect.Min, draw.Src)
	return nrgba, nil
}

// borderArtImage returns the border picture for the current motif, loading
// it on first use (on the main thread: it is called while drawing). A
// missing picture is nil: the border stays black. Only a picture set
// explicitly logs a warning, once.
func (s *System) borderArtImage() *borderImage {
	m := &s.motif
	path, explicit := s.borderImageSource(m)
	filter := !strings.EqualFold(strings.TrimSpace(m.Border.Image.Filter), "nearest")
	key := fmt.Sprintf("%s\x00%s\x00%v\x00%v", m.Def, path, explicit, filter)
	if key == s.borderArt.key {
		return s.borderArt.img
	}
	s.borderArt = borderArtState{key: key}
	if path == "" || gfx == nil {
		return nil
	}
	resolved := FileExist(SearchFile(path, []string{m.Def, "", "data/"}))
	if resolved == "" {
		if explicit {
			LogMessage("Border image not found: %s", path)
		}
		return nil
	}
	nrgba, err := loadBorderImage(resolved)
	if err != nil {
		LogMessage("Border image not loaded: %v", err)
		return nil
	}
	w, h := int32(nrgba.Rect.Dx()), int32(nrgba.Rect.Dy())
	premultiplyRGBA(nrgba.Pix)
	tex, err := gfx.newTexture(w, h, 32, filter)
	if err != nil {
		LogMessage("Border image texture failed: %v", err)
		return nil
	}
	tex.SetData(nrgba.Pix)
	s.borderArt.img = &borderImage{tex: tex, w: w, h: h}
	return s.borderArt.img
}

// borderPlacement is one draw of the border picture: top-left corner and
// scale, in canvas pixels.
type borderPlacement struct {
	x, y, sx, sy float32
}

// borderImagePlacements lays an iw x ih picture out on a cw x ch canvas:
// cover (scaled to fill, cropped evenly; the default), stretch (fills,
// ignoring aspect), center (1x, centred) or tile (1x from the top-left).
func borderImagePlacements(fit string, iw, ih, cw, ch int32) []borderPlacement {
	if iw <= 0 || ih <= 0 || cw <= 0 || ch <= 0 {
		return nil
	}
	fw, fh := float32(iw), float32(ih)
	switch strings.ToLower(strings.TrimSpace(fit)) {
	case "stretch":
		return []borderPlacement{{0, 0, float32(cw) / fw, float32(ch) / fh}}
	case "center":
		return []borderPlacement{{float32((cw - iw) / 2), float32((ch - ih) / 2), 1, 1}}
	case "tile":
		var out []borderPlacement
		for y := int32(0); y < ch; y += ih {
			for x := int32(0); x < cw; x += iw {
				out = append(out, borderPlacement{float32(x), float32(y), 1, 1})
			}
		}
		return out
	default: // cover
		scale := Max(float32(cw)/fw, float32(ch)/fh)
		return []borderPlacement{{(float32(cw) - fw*scale) / 2, (float32(ch) - fh*scale) / 2, scale, scale}}
	}
}

// drawBorderBase starts a canvas pass of a configured border: the canvas
// opaque black, then the border picture. Online the frame is not cleared
// (BeginFrame), so the black is what keeps stale pixels out of the strips.
// clearGame also blackens the game rect, as an unbordered frame starts, for
// screens that do not fill it themselves; the lobby's canvas keeps the
// picture there. It draws on the current surface, which must be the canvas.
func (s *System) drawBorderBase(clearGame bool) {
	if !s.borderConfigured() || gfx == nil {
		return
	}
	FillRect(s.scrrect, 0x000000, [2]int32{255, 0}, nil)
	if img := s.borderArtImage(); img != nil {
		window := s.scrrect
		for _, p := range borderImagePlacements(s.motif.Border.Image.Fit, img.w, img.h, s.scrrect[2], s.scrrect[3]) {
			RenderSprite(RenderParams{
				tex:        img.tex,
				size:       [2]uint16{uint16(img.w), uint16(img.h)},
				x:          -p.x,
				y:          -p.y,
				tile:       notiling,
				xts:        p.sx,
				xbs:        p.sx,
				ys:         p.sy,
				vs:         1,
				xas:        1,
				yas:        1,
				blendMode:  TT_add,
				blendAlpha: [2]int32{255, 0},
				window:     &window,
			})
		}
	}
	if clearGame {
		// The configured rect, also under a watch window that is the
		// border's game rect: a fight letterboxed in it gets black bars.
		FillRect(s.borderConfiguredGameRect(), 0x000000, [2]int32{255, 0}, nil)
	}
}
