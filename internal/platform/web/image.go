//go:build js && wasm

package web

import (
	"bytes"
	goimage "image"
	"os"
	"strconv"
	"strings"
	"syscall/js"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/wasmhost"
	"github.com/nsgo-dev/nsgo/internal/platform/webstyle"
)

// image is what an image view draws: its source over its placeholder.
// Encoded sources load in an <img> outside the page and draw as their layer's
// background or tint mask. Pixel sources draw in a canvas inside that layer.
// An <img> reports no progress, so EventProgress is never sent.
type image struct {
	config              driver.ImageConfig
	tint                driver.Color
	source, placeholder picture
}

// picture is one image of an image view.
type picture struct {
	layer       js.Value
	img         js.Value
	css         *cssBox
	bitmap      *pixelCanvas
	bitmapCSS   *cssBox
	still       bool
	stillFrame  js.Value
	stillCanvas js.Value
	stillCtx    js.Value
	stillCSS    *cssBox
	stillDrawn  js.Value
	stillTint   driver.Color
	decoded     *goimage.RGBA
	src         driver.ImageSource
	url         string
	object      bool // url is an object URL the picture revokes
	loaded      bool
	pixels      driver.Size // the natural size, once loaded
}

func (s *surface) createImage(v *view) {
	im := &image{}
	v.image = im
	for _, p := range []*picture{&im.placeholder, &im.source} {
		p.layer = s.element("div")
		p.css = newCSSBox(p.layer)
		p.css.set(map[string]string{
			"width": "100%", "height": "100%", "border-radius": "inherit", "pointer-events": "none", "overflow": "hidden",
			"background-position": "center", "background-repeat": "no-repeat",
			"mask-position": "center", "mask-repeat": "no-repeat",
			"-webkit-mask-position": "center", "-webkit-mask-repeat": "no-repeat",
		})
		v.el.Call("appendChild", p.layer)
		p.img = s.doc.Call("createElement", "img")
	}
	ph, src := &im.placeholder, &im.source
	v.listeners.on(ph.img, "load", func(js.Value) {
		if ph.url == "" {
			return
		}
		ph.loaded, ph.pixels = true, naturalSize(ph.img)
		if ph.still && !isSVGSource(ph.src) {
			ph.captureStill()
		}
		im.draw(v.size)
	})
	v.listeners.on(src.img, "load", func(js.Value) {
		if src.url == "" {
			return
		}
		src.loaded, src.pixels = true, naturalSize(src.img)
		if src.still && !isSVGSource(src.src) {
			src.captureStill()
		}
		im.draw(v.size)
		if fade := int(im.config.FadeDuration.Milliseconds()); fade > 0 && src.src.Offscreen == nil {
			animate(src.layer, map[string]any{"opacity": 0}, fade, "linear")
			// The placeholder stays under the source until it is opaque.
			ph.layer.Call("animate", []any{
				map[string]any{"visibility": "visible"}, map[string]any{"visibility": "visible"},
			}, fade)
		}
		s.send(v, driver.Event{Kind: driver.EventLoad, Size: src.pixels})
		s.send(v, driver.Event{Kind: driver.EventLoadEnd})
	})
	v.listeners.on(src.img, "error", func(js.Value) {
		if src.url == "" {
			return
		}
		s.send(v, driver.Event{Kind: driver.EventError, Text: "web: cannot load the image " + shorten(src.src.URI)})
		s.send(v, driver.Event{Kind: driver.EventLoadEnd})
	})
}

func naturalSize(img js.Value) driver.Size {
	return driver.Size{
		Width:  driver.Points(img.Get("naturalWidth").Float()),
		Height: driver.Points(img.Get("naturalHeight").Float()),
	}
}

// shorten keeps a data: URI out of messages.
func shorten(uri string) string {
	if len(uri) > 80 {
		return uri[:77] + "..."
	}
	return uri
}

func (s *surface) setImage(v *view, c *driver.ImageConfig) {
	im := v.image
	if im == nil {
		return
	}
	if c.Source.Pixels != nil && im.source.src.Pixels == nil {
		// A frame replaces an encoded image immediately, including an old fade.
		for _, p := range []*picture{&im.source, &im.placeholder} {
			animations := p.layer.Call("getAnimations")
			for i := range animations.Length() {
				animations.Index(i).Call("cancel")
			}
		}
	}
	im.config = *c
	im.placeholder.load(s, v, c.Placeholder, c.Still)
	if im.source.load(s, v, c.Source, c.Still) && c.Source.Offscreen == nil {
		s.send(v, driver.Event{Kind: driver.EventLoadStart})
	}
	im.draw(v.size)
	if c.Source.Pixels != nil {
		s.requestGlassPaint()
	}
}

// load installs a pixel frame, renders an offscreen drawing, or starts loading an encoded source.
// It reports whether the browser began a load.
func (p *picture) load(s *surface, v *view, src driver.ImageSource, still bool) bool {
	if sameSource(p.src, src) && (p.still == still || src.Pixels != nil || src.Animation != nil || src.Compressed != nil || src.Offscreen != nil || isSVGSource(src)) {
		p.still = still
		return false
	}
	p.still = still
	px := src.Pixels
	if px == nil && src.Animation != nil {
		px = src.Animation.First()
	}
	p.src, p.loaded, p.decoded = src, px != nil, nil
	if px != nil {
		p.decoded = px
		b := px.Rect
		p.pixels = driver.Size{Width: driver.Points(b.Dx()), Height: driver.Points(b.Dy())}
		if p.bitmap == nil || p.bitmap.colorSpace != src.ColorSpace {
			p.release()
			el := p.layer.Get("ownerDocument").Call("createElement", "canvas")
			el.Set("className", "nsgo-el")
			el.Call("setAttribute", "aria-hidden", "true")
			p.layer.Call("appendChild", el)
			p.bitmap = newPixelCanvasInSpace(el, src.ColorSpace)
			p.bitmapCSS = newCSSBox(el)
		}
		return false
	}
	if comp, cerr := resolveCompressed(src); comp != nil || cerr != nil {
		var rgba *goimage.RGBA
		if cerr == nil {
			rgba, cerr = driver.DecodeCompressedImageToRGBA(comp)
		}
		if cerr == nil && rgba != nil {
			p.decoded = rgba
			p.loaded = true
			b := rgba.Rect
			p.pixels = driver.Size{Width: driver.Points(b.Dx()), Height: driver.Points(b.Dy())}
			if p.bitmap == nil {
				p.release()
				el := p.layer.Get("ownerDocument").Call("createElement", "canvas")
				el.Set("className", "nsgo-el")
				el.Call("setAttribute", "aria-hidden", "true")
				p.layer.Call("appendChild", el)
				p.bitmap = newPixelCanvas(el)
				p.bitmapCSS = newCSSBox(el)
			}
			if p == &v.image.source {
				s.send(v, driver.Event{Kind: driver.EventLoad, Size: p.pixels})
				s.send(v, driver.Event{Kind: driver.EventLoadEnd})
			}
		} else {
			if p.bitmap != nil {
				p.bitmap.el.Call("remove")
				p.bitmap, p.bitmapCSS = nil, nil
			}
			if p == &v.image.source {
				msg := "cannot decode compressed image"
				if cerr != nil {
					msg = cerr.Error()
				}
				s.send(v, driver.Event{Kind: driver.EventError, Text: msg})
				s.send(v, driver.Event{Kind: driver.EventLoadEnd})
			}
		}
		return false
	}
	if p.bitmap != nil {
		p.bitmap.el.Call("remove")
		p.bitmap, p.bitmapCSS = nil, nil
	}
	p.release()
	if src.Offscreen != nil {
		if getOff, ok := webOffscreenCanvas.Get(); ok {
			if canvas, _, ok := getOff(s, src.Offscreen, v); ok && canvas.Truthy() {
				p.url, p.object = canvas.Call("toDataURL", "image/png").String(), false
			}
		}
	} else {
		p.url, p.object = imageURL(src)
	}
	if p.url == "" {
		return false
	}
	p.img.Set("src", p.url)
	return true
}

func sameSource(a, b driver.ImageSource) bool {
	return a.URI == b.URI && driver.SameImageHeaders(a.Headers, b.Headers) && len(a.Data) == len(b.Data) && (len(a.Data) == 0 || &a.Data[0] == &b.Data[0]) &&
		a.Compressed.Same(b.Compressed) && a.Pixels == b.Pixels && a.Animation == b.Animation && a.Offscreen.Same(b.Offscreen) && a.Version == b.Version &&
		a.ColorSpace == b.ColorSpace
}

// imageURL returns where the browser loads encoded src from: an object URL
// for bytes and "asset:" paths beside the page.
func imageURL(src driver.ImageSource) (url string, object bool) {
	if len(src.Data) > 0 {
		g := js.Global()
		data := g.Get("Uint8Array").New(len(src.Data))
		js.CopyBytesToJS(data, src.Data)
		opts := map[string]any{}
		// Browsers sniff the other image types, but draw SVG only when
		// told.
		if driver.IsSVGSource(src) {
			opts["type"] = "image/svg+xml"
		} else if head := src.Data[:min(len(src.Data), 512)]; bytes.Contains(head, []byte("<svg")) {
			opts["type"] = "image/svg+xml"
		}
		blob := g.Get("Blob").New([]any{data}, opts)
		return g.Get("URL").Call("createObjectURL", blob).String(), true
	}
	if path, ok := strings.CutPrefix(src.URI, "asset:"); ok {
		return resourceURL(path), false
	}
	return src.URI, false
}

// resourceURL returns where the browser fetches the app's resource path: the page's resources, which a published site names by their content (resourceNames maps each path to its name) and a dev build serves under the paths themselves.
func resourceURL(path string) string {
	path = strings.TrimPrefix(path, "/")
	if name, ok := resourceNames[path]; ok {
		return resourceBase + name
	}
	return resourceBase + path
}

// resourceBase and resourceNames say where the app's files are from the page. The loader sets NSGO_BASE in the app's environment and the names in its loader object, or a page of the app's own sets them in globalThis.nsgoResources.
var (
	resourceBase  string
	resourceNames map[string]string
)

// loadResourceNames reads where the app's files are. NSGO_RESOURCES, the environment variable earlier loaders set, is still read, though a large map in it exceeds what wasm_exec.js allows.
func loadResourceNames() {
	resourceBase = os.Getenv("NSGO_BASE")
	if names := wasmhost.Field("resources"); names.Type() == js.TypeObject && !names.IsNull() {
		resourceNames = jsStringMap(names)
		return
	}
	if s := os.Getenv("NSGO_RESOURCES"); s != "" {
		if parsed, ok := jsParseJSON(s); ok && parsed.Type() == js.TypeObject && !parsed.IsNull() {
			resourceNames = jsStringMap(parsed)
		}
		return
	}
	if names := js.Global().Get("nsgoResources"); names.Type() == js.TypeObject && !names.IsNull() {
		resourceNames = jsStringMap(names)
	}
}

// ReleaseConfig returns the published nsgo.json the loader started the app from, or "" outside a release.
func ReleaseConfig() string {
	if config := wasmhost.Field("config"); config.Type() == js.TypeString {
		return config.String()
	}
	return ""
}

func jsParseJSON(raw string) (val js.Value, ok bool) {
	defer func() {
		if recover() != nil {
			val, ok = js.Undefined(), false
		}
	}()
	return js.Global().Get("JSON").Call("parse", raw), true
}

func jsStringMap(obj js.Value) map[string]string {
	keys := js.Global().Get("Object").Call("keys", obj)
	n := keys.Length()
	out := make(map[string]string, n)
	for i := range n {
		k := keys.Index(i).String()
		if v := obj.Get(k); v.Type() == js.TypeString {
			out[k] = v.String()
		}
	}
	return out
}

// isSVGSource reports whether src is an SVG document, which stays vector rather
// than being frozen onto a raster still canvas.
func isSVGSource(src driver.ImageSource) bool {
	if driver.IsSVGSource(src) {
		return true
	}
	if len(src.Data) > 0 {
		head := src.Data[:min(len(src.Data), 512)]
		return bytes.Contains(head, []byte("<svg"))
	}
	lower := strings.ToLower(src.URI)
	if strings.HasPrefix(lower, "data:image/svg+xml") {
		return true
	}
	if i := strings.IndexAny(lower, "?#"); i >= 0 {
		lower = lower[:i]
	}
	return strings.HasSuffix(lower, ".svg")
}

// captureStill draws the loaded <img>'s first frame into a detached static
// canvas and clears the <img> src so the browser does not tick animations.
func (p *picture) captureStill() {
	w, h := p.img.Get("naturalWidth").Int(), p.img.Get("naturalHeight").Int()
	if w <= 0 || h <= 0 {
		return
	}
	frame := p.layer.Get("ownerDocument").Call("createElement", "canvas")
	frame.Set("width", w)
	frame.Set("height", h)
	ctx := frame.Call("getContext", "2d")
	if !ctx.Truthy() {
		return
	}
	ctx.Call("drawImage", p.img, 0, 0)
	p.stillFrame = frame
	if p.img.Truthy() {
		p.img.Call("removeAttribute", "src")
	}
}

func (p *picture) drawStill(tint driver.Color, x, y, w, h string) {
	if !p.stillCanvas.Truthy() {
		el := p.layer.Get("ownerDocument").Call("createElement", "canvas")
		el.Set("className", "nsgo-el")
		el.Call("setAttribute", "aria-hidden", "true")
		p.layer.Call("appendChild", el)
		p.stillCanvas = el
		p.stillCtx = el.Call("getContext", "2d")
		p.stillCSS = newCSSBox(el)
	}
	if p.stillCtx.Truthy() && (!p.stillDrawn.Equal(p.stillFrame) || p.stillTint != tint) {
		fw := p.stillFrame.Get("width").Int()
		fh := p.stillFrame.Get("height").Int()
		if p.stillCanvas.Get("width").Int() != fw {
			p.stillCanvas.Set("width", fw)
		}
		if p.stillCanvas.Get("height").Int() != fh {
			p.stillCanvas.Set("height", fh)
		}
		p.stillCtx.Set("globalCompositeOperation", "source-over")
		p.stillCtx.Call("clearRect", 0, 0, fw, fh)
		p.stillCtx.Call("drawImage", p.stillFrame, 0, 0)
		if tint != 0 {
			p.stillCtx.Set("globalCompositeOperation", "source-in")
			p.stillCtx.Set("fillStyle", webstyle.Color(tint))
			p.stillCtx.Call("fillRect", 0, 0, fw, fh)
			p.stillCtx.Set("globalCompositeOperation", "source-over")
		}
		p.stillDrawn = p.stillFrame
		p.stillTint = tint
	}
	p.stillCSS.set1("width", w)
	p.stillCSS.set1("height", h)
	p.stillCSS.set1("left", x)
	p.stillCSS.set1("top", y)
}

func (p *picture) clearStill() {
	if p.stillCanvas.Truthy() {
		p.stillCanvas.Call("remove")
	}
	p.stillFrame = js.Undefined()
	p.stillCanvas = js.Undefined()
	p.stillCtx = js.Undefined()
	p.stillCSS = nil
	p.stillDrawn = js.Undefined()
	p.stillTint = 0
}

// release stops loading and revokes the object URL the picture made.
func (p *picture) release() {
	p.clearStill()
	// Without a src attribute, the <img> stops and reports nothing.
	if p.img.Truthy() {
		p.img.Call("removeAttribute", "src")
	}
	if p.object {
		js.Global().Get("URL").Call("revokeObjectURL", p.url)
	}
	p.url, p.object = "", false
}

func (im *image) release() {
	im.placeholder.release()
	im.source.release()
}

// draw shows the source once loaded, else the placeholder, in a box of
// size.
func (im *image) draw(size driver.Size) {
	src, ph := &im.source, &im.placeholder
	ph.draw(im, size)
	src.draw(im, size)
	opacity, visibility := "0", "visible"
	if src.loaded {
		opacity, visibility = "1", "hidden"
	}
	src.css.set1("opacity", opacity)
	ph.css.set1("visibility", visibility)
}

// draw draws p at the rectangle core's fit gives its natural size in box.
func (p *picture) draw(im *image, box driver.Size) {
	style := map[string]string{
		"background-image": "none", "background-color": "transparent",
		"mask-image": "none", "-webkit-mask-image": "none", "filter": "none",
		"image-rendering": "auto",
	}
	if p.loaded {
		b := im.config.ResizeMode.Fit(p.natural(), box, im.config.Position)
		w, h := webstyle.Px(b.Size.Width), webstyle.Px(b.Size.Height)
		x, y := webstyle.Px(b.Origin.X), webstyle.Px(b.Origin.Y)
		switch {
		case p.bitmap != nil:
			px := p.src.Pixels
			if px == nil {
				px = p.decoded
			}
			p.bitmap.put(px, im.tint)
			p.bitmapCSS.set1("width", w)
			p.bitmapCSS.set1("height", h)
			p.bitmapCSS.set1("left", x)
			p.bitmapCSS.set1("top", y)
		case p.stillFrame.Truthy():
			p.drawStill(im.tint, x, y, w, h)
		case im.tint != 0:
			url := cssURL(p.url)
			style["background-color"] = webstyle.Color(im.tint)
			style["mask-image"], style["-webkit-mask-image"] = url, url
			style["mask-size"], style["-webkit-mask-size"] = w+" "+h, w+" "+h
			style["mask-position"], style["-webkit-mask-position"] = x+" "+y, x+" "+y
		default:
			style["background-image"] = cssURL(p.url)
			style["background-size"] = w + " " + h
			style["background-position"] = x + " " + y
		}
		if b := im.config.BlurRadius; b > 0 {
			style["filter"] = "blur(" + webstyle.Px(b) + ")"
		}
		// image-rendering is inherited, so it also reaches a pixel buffer's canvas.
		if im.config.Sampling == driver.ImageSamplingNearest {
			style["image-rendering"] = "pixelated"
			if js.Global().Get("CSS").Call("supports", "image-rendering", "crisp-edges").Bool() {
				style["image-rendering"] = "crisp-edges"
			}
		}
	}
	p.css.set(style)
}

// natural returns the size in points p shows at: the size its source
// declares, else the browser's natural size over the density a name's
// "@2x" declares (an SVG's is its own).
func (p *picture) natural() driver.Size {
	if s := p.src.Size; s.Width > 0 && s.Height > 0 {
		return s
	}
	if p.src.Pixels != nil || p.decoded != nil {
		return p.pixels
	}
	d := driver.Points(density(p.src.URI))
	return driver.Size{Width: p.pixels.Width / d, Height: p.pixels.Height / d}
}

// imageInfo answers an ItemImageInfo with an <img> outside the page: the
// browser loads and decodes the source, keeping it in its caches for the
// views that show it next, and reports its natural size.
func (s *surface) imageInfo(it *driver.MountItem) {
	id := it.Count
	var src driver.ImageSource
	if it.Image() != nil {
		src = it.Image().Source
	}
	if driver.IsKTX2(src.Data) {
		size, err := driver.KTX2Size(src.Data)
		ev := driver.Event{Kind: driver.EventImageInfo, Count: id, Size: size}
		if err != nil {
			ev.Text = err.Error()
		}
		s.engine.Dispatch(ev)
		return
	}
	url, object := imageURL(src)
	answer := func(ev driver.Event) {
		if object {
			js.Global().Get("URL").Call("revokeObjectURL", url)
		}
		ev.Kind, ev.Count = driver.EventImageInfo, id
		s.engine.Dispatch(ev)
	}
	if url == "" {
		answer(driver.Event{Text: "web: empty image source"})
		return
	}
	img := s.doc.Call("createElement", "img")
	img.Set("src", url)
	then(img.Call("decode"), func(js.Value) {
		answer(driver.Event{Size: naturalSize(img)})
	}, func(js.Value) {
		answer(driver.Event{Text: "web: cannot load the image " + shorten(src.URI)})
	})
}

// density returns the N of a bitmap's "name@Nx.png" URI, else 1.
func density(uri string) float64 {
	name := uri[strings.LastIndexAny(uri, "/\\:")+1:]
	if strings.HasSuffix(strings.ToLower(name), ".svg") {
		return 1
	}
	at := strings.LastIndexByte(name, '@')
	if at < 0 {
		return 1
	}
	n, _, ok := strings.Cut(name[at+1:], "x")
	f, err := strconv.ParseFloat(n, 64)
	if !ok || err != nil || f <= 0 {
		return 1
	}
	return f
}

var cssEscape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\a `)

func cssURL(url string) string { return `url("` + cssEscape.Replace(url) + `")` }
