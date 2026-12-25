//go:build linux && !android

package linux

import (
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/logging"
)

// A FrameView's frames become GdkDmabufTextures, which GSK samples where
// the decoder wrote them: Vulkan and GL import the planes, so no frame is
// copied or read back. Each texture gives its frame back (Release) from
// its destroy notify, once GSK no longer draws it.

var (
	gdkDmabufTextureBuilderNew           func() uintptr
	gdkDmabufTextureBuilderSetDisplay    func(b, display uintptr)
	gdkDmabufTextureBuilderSetWidth      func(b uintptr, w uint32)
	gdkDmabufTextureBuilderSetHeight     func(b uintptr, h uint32)
	gdkDmabufTextureBuilderSetFourcc     func(b uintptr, fourcc uint32)
	gdkDmabufTextureBuilderSetModifier   func(b uintptr, modifier uint64)
	gdkDmabufTextureBuilderSetNPlanes    func(b uintptr, n uint32)
	gdkDmabufTextureBuilderSetFd         func(b uintptr, plane uint32, fd int32)
	gdkDmabufTextureBuilderSetStride     func(b uintptr, plane, stride uint32)
	gdkDmabufTextureBuilderSetOffset     func(b uintptr, plane, offset uint32)
	gdkDmabufTextureBuilderSetColorState func(b, cs uintptr)
	gdkDmabufTextureBuilderBuild         func(b, destroy, data uintptr, gerr *uintptr) uintptr
	gdkCicpParamsNew                     func() uintptr
	gdkCicpParamsSetColorPrimaries       func(p uintptr, v uint32)
	gdkCicpParamsSetTransferFunction     func(p uintptr, v uint32)
	gdkCicpParamsSetMatrixCoefficients   func(p uintptr, v uint32)
	gdkCicpParamsSetRange                func(p uintptr, v int32)
	gdkCicpParamsBuildColorState         func(p uintptr, gerr *uintptr) uintptr
	gdkColorStateUnref                   func(cs uintptr)
	gtkSnapshotRotate                    func(snap uintptr, degrees float32)
	dmabufBindOnce                       sync.Once
	dmabufBound                          bool
	cbDMABufFrameDone                    uintptr
)

// bindDMABufFrames binds GTK 4.16's DMA-BUF texture builder and CICP color
// states, reporting whether this GTK has them.
func bindDMABufFrames() bool {
	dmabufBindOnce.Do(func() {
		if gtkLib == 0 {
			return
		}
		syms := map[string]any{
			"gdk_dmabuf_texture_builder_new":             &gdkDmabufTextureBuilderNew,
			"gdk_dmabuf_texture_builder_set_display":     &gdkDmabufTextureBuilderSetDisplay,
			"gdk_dmabuf_texture_builder_set_width":       &gdkDmabufTextureBuilderSetWidth,
			"gdk_dmabuf_texture_builder_set_height":      &gdkDmabufTextureBuilderSetHeight,
			"gdk_dmabuf_texture_builder_set_fourcc":      &gdkDmabufTextureBuilderSetFourcc,
			"gdk_dmabuf_texture_builder_set_modifier":    &gdkDmabufTextureBuilderSetModifier,
			"gdk_dmabuf_texture_builder_set_n_planes":    &gdkDmabufTextureBuilderSetNPlanes,
			"gdk_dmabuf_texture_builder_set_fd":          &gdkDmabufTextureBuilderSetFd,
			"gdk_dmabuf_texture_builder_set_stride":      &gdkDmabufTextureBuilderSetStride,
			"gdk_dmabuf_texture_builder_set_offset":      &gdkDmabufTextureBuilderSetOffset,
			"gdk_dmabuf_texture_builder_set_color_state": &gdkDmabufTextureBuilderSetColorState,
			"gdk_dmabuf_texture_builder_build":           &gdkDmabufTextureBuilderBuild,
			"gdk_cicp_params_new":                        &gdkCicpParamsNew,
			"gdk_cicp_params_set_color_primaries":        &gdkCicpParamsSetColorPrimaries,
			"gdk_cicp_params_set_transfer_function":      &gdkCicpParamsSetTransferFunction,
			"gdk_cicp_params_set_matrix_coefficients":    &gdkCicpParamsSetMatrixCoefficients,
			"gdk_cicp_params_set_range":                  &gdkCicpParamsSetRange,
			"gdk_cicp_params_build_color_state":          &gdkCicpParamsBuildColorState,
			"gdk_color_state_unref":                      &gdkColorStateUnref,
			"gtk_snapshot_rotate":                        &gtkSnapshotRotate,
		}
		for name := range syms {
			if _, err := purego.Dlsym(gtkLib, name); err != nil {
				return
			}
		}
		for name, fn := range syms {
			purego.RegisterLibFunc(fn, gtkLib, name)
		}
		cbDMABufFrameDone = newCallback(dmabufFrameDone)
		dmabufBound = true
	})
	return dmabufBound
}

func init() { driver.FrameHost = dmabufFrameHost{} }

// dmabufFrameHost answers core.SupportsDMABufFrames.
type dmabufFrameHost struct{}

func (dmabufFrameHost) SupportsDMABufFrames() bool                           { return bindDMABufFrames() }
func (dmabufFrameHost) ShowFrame(uint32, driver.NodeID, *driver.DMABufFrame) {}
func (dmabufFrameHost) ClearFrame(uint32, driver.NodeID)                     {}

// SupportsDMABufFrames implements driver.FrameBackend.
func (w *window) SupportsDMABufFrames() bool { return bindDMABufFrames() }

// ShowFrame implements driver.FrameBackend.
func (w *window) ShowFrame(_ uint32, viewID driver.NodeID, f *driver.DMABufFrame) {
	if !w.post(func() { w.showDMABufFrame(viewID, f) }) {
		releaseDMABufFrame(f)
	}
}

// ClearFrame implements driver.FrameBackend.
func (w *window) ClearFrame(_ uint32, viewID driver.NodeID) {
	w.post(func() {
		if v := w.view(viewID); v != nil {
			w.dropDMABufFrame(v)
			gtkWidgetQueueDraw(v.widget)
		}
	})
}

// frameTexture is the frame a FrameView shows, as a texture.
type frameTexture struct {
	tex           uintptr
	width, height int
	rotation      int
	mirror        bool
}

func (w *window) showDMABufFrame(viewID driver.NodeID, f *driver.DMABufFrame) {
	v := w.view(viewID)
	if v == nil || v.deleted || v.kind != driver.KindImage {
		releaseDMABufFrame(f)
		return
	}
	tex := dmabufTexture(gtkWidgetGetDisplay(v.widget), f)
	if tex == 0 {
		return
	}
	w.dropDMABufFrame(v)
	v.frameTex = &frameTexture{tex: tex, width: f.Width, height: f.Height, rotation: ((f.Rotation % 360) + 360) % 360, mirror: f.Mirror}
	gtkWidgetQueueDraw(v.widget)
}

// dropDMABufFrame lets the texture of the frame v shows go; GSK gives the frame
// back once it no longer draws it.
func (w *window) dropDMABufFrame(v *view) {
	if v.frameTex != nil {
		gObjectUnref(v.frameTex.tex)
		v.frameTex = nil
	}
}

// snapshotDMABufFrame draws the frame v shows, turned and flipped as it
// asks, fitted into its box.
func (w *window) snapshotDMABufFrame(v *view, snap uintptr, width, height float64) {
	f := v.frameTex
	scale := float64(w.displayScale())
	turned := f.rotation == 90 || f.rotation == 270
	natural := driver.Size{Width: driver.Points(float64(f.width) / scale), Height: driver.Points(float64(f.height) / scale)}
	if turned {
		natural.Width, natural.Height = natural.Height, natural.Width
	}
	b := v.imageConfig().ResizeMode.Fit(natural, driver.Size{Width: driver.Points(width), Height: driver.Points(height)}, v.imageConfig().Position)
	tw, th := float32(b.Size.Width), float32(b.Size.Height)
	if turned {
		tw, th = th, tw
	}
	if f.rotation == 0 && !f.mirror {
		bounds := grapheneRect{float32(b.Origin.X), float32(b.Origin.Y), tw, th}
		gtkSnapshotAppendTexture(snap, f.tex, &bounds)
		return
	}
	bindEffects() // gtkSnapshotScale
	gtkSnapshotSave(snap)
	gtkSnapshotTranslate(snap, &graphenePoint{float32(b.Origin.X) + float32(b.Size.Width)/2, float32(b.Origin.Y) + float32(b.Size.Height)/2})
	if f.mirror {
		gtkSnapshotScale(snap, -1, 1)
	}
	if f.rotation != 0 {
		gtkSnapshotRotate(snap, float32(f.rotation))
	}
	bounds := grapheneRect{-tw / 2, -th / 2, tw, th}
	gtkSnapshotAppendTexture(snap, f.tex, &bounds)
	gtkSnapshotRestore(snap)
}

// pendingDMABufFrames maps a texture's destroy-notify data to its frame.
var (
	pendingDMABufFrames sync.Map
	nextDMABufFrameID   atomic.Uintptr
)

// dmabufTexture wraps f in a GdkDmabufTexture on display, or releases f
// and returns 0 when GTK cannot import it.
func dmabufTexture(display uintptr, f *driver.DMABufFrame) uintptr {
	if f.Width <= 0 || f.Height <= 0 || f.FourCC == 0 || len(f.Planes) == 0 || len(f.Planes) > 4 || !bindDMABufFrames() {
		releaseDMABufFrame(f)
		return 0
	}
	b := gdkDmabufTextureBuilderNew()
	defer gObjectUnref(b)
	gdkDmabufTextureBuilderSetDisplay(b, display)
	gdkDmabufTextureBuilderSetWidth(b, uint32(f.Width))
	gdkDmabufTextureBuilderSetHeight(b, uint32(f.Height))
	gdkDmabufTextureBuilderSetFourcc(b, f.FourCC)
	gdkDmabufTextureBuilderSetModifier(b, f.Modifier)
	gdkDmabufTextureBuilderSetNPlanes(b, uint32(len(f.Planes)))
	for i, p := range f.Planes {
		gdkDmabufTextureBuilderSetFd(b, uint32(i), int32(p.FD))
		gdkDmabufTextureBuilderSetStride(b, uint32(i), p.Stride)
		gdkDmabufTextureBuilderSetOffset(b, uint32(i), p.Offset)
	}
	if cs := yuvColorState(f.Matrix, f.FullRange); cs != 0 {
		gdkDmabufTextureBuilderSetColorState(b, cs)
		gdkColorStateUnref(cs)
	}
	id := nextDMABufFrameID.Add(1)
	pendingDMABufFrames.Store(id, f)
	var gerr uintptr
	tex := gdkDmabufTextureBuilderBuild(b, cbDMABufFrameDone, id, &gerr)
	if tex == 0 {
		if gerr != 0 {
			logDMABufFrameError(gErrorMessage(gerr))
			gErrorFree(gerr)
		}
		if _, ok := pendingDMABufFrames.LoadAndDelete(id); ok {
			releaseDMABufFrame(f)
		}
	}
	return tex
}

// dmabufFrameDone is a texture's destroy notify: GSK no longer draws its frame.
func dmabufFrameDone(data uintptr) {
	if f, ok := pendingDMABufFrames.LoadAndDelete(data); ok {
		releaseDMABufFrame(f.(*driver.DMABufFrame))
	}
}

func releaseDMABufFrame(f *driver.DMABufFrame) {
	if f != nil && f.Release != nil {
		f.Release()
	}
}

var dmabufErrorOnce sync.Once

func logDMABufFrameError(msg string) {
	dmabufErrorOnce.Do(func() { logging.Errorf("nsgo: frame view: GTK refused a DMA-BUF frame: %s", msg) })
}

// CICP code points (ITU-T H.273) of the matrices driver.YUVMatrix names.
const (
	cicpBT709     = 1
	cicpSMPTE170M = 6 // BT.601 525-line
	cicpRangeFull = 1 // GDK_CICP_RANGE_FULL
)

// yuvColorState returns a new GdkColorState for samples encoded with m.
func yuvColorState(m driver.YUVMatrix, fullRange bool) uintptr {
	code := uint32(cicpBT709)
	if m == driver.YUVMatrixBT601 {
		code = cicpSMPTE170M
	}
	p := gdkCicpParamsNew()
	defer gObjectUnref(p)
	gdkCicpParamsSetColorPrimaries(p, code)
	gdkCicpParamsSetTransferFunction(p, code)
	gdkCicpParamsSetMatrixCoefficients(p, code)
	if fullRange {
		gdkCicpParamsSetRange(p, cicpRangeFull)
	}
	var gerr uintptr
	cs := gdkCicpParamsBuildColorState(p, &gerr)
	if gerr != 0 {
		gErrorFree(gerr)
	}
	return cs
}
