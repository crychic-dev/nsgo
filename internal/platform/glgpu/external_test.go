package glgpu

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/cuda"
)

type fakeEGLImporter struct {
	modifiers bool
	next      uintptr
	live      map[uintptr]bool
	attribs   [][]int32
}

func (f *fakeEGLImporter) Modifiers() bool { return f.modifiers }

func (f *fakeEGLImporter) CreateDMABufImage(attribs []int32) (uintptr, error) {
	f.next++
	if f.live == nil {
		f.live = map[uintptr]bool{}
	}
	f.live[f.next] = true
	f.attribs = append(f.attribs, slices.Clone(attribs))
	return f.next, nil
}

func (f *fakeEGLImporter) DestroyImage(image uintptr) { delete(f.live, image) }

func TestDMABufImageAttribs(t *testing.T) {
	desc := &driver.GPUExternalTextureDesc{
		Kind: driver.GPUExternalDMABuf, Width: 64, Height: 36, Format: driver.GPUFormatRG8Unorm,
		FourCC: drmFormatGR88, Modifier: 0x0100000000000002,
		Planes: []driver.GPUDMABufPlane{{FD: 7, Offset: 4096, Pitch: 128}},
	}
	got, err := dmaBufImageAttribs(desc, true)
	want := []int32{
		eglWidth, 64, eglHeight, 36, eglLinuxDRMFourCC, drmFormatGR88,
		eglDMABufPlane0FD, 7, eglDMABufPlane0Offset, 4096, eglDMABufPlane0Pitch, 128,
		eglDMABufPlane0ModLo, 2, eglDMABufPlane0ModHi, 0x01000000,
		eglNone,
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("attribs = %v, %v; want %v", got, err, want)
	}
	if _, err := dmaBufImageAttribs(desc, false); err == nil {
		t.Error("a tiled modifier without EGL_EXT_image_dma_buf_import_modifiers was accepted")
	}
	linear := *desc
	linear.Modifier = drmFormatModLinear
	if got, err := dmaBufImageAttribs(&linear, false); err != nil || got[len(got)-1] != eglNone || len(got) != 13 {
		t.Errorf("linear without modifiers = %v, %v", got, err)
	}
	implicit := *desc
	implicit.Modifier = driver.GPUDRMFormatModInvalid
	if got, err := dmaBufImageAttribs(&implicit, true); err != nil || len(got) != 13 {
		t.Errorf("DRM_FORMAT_MOD_INVALID = %v, %v; want no modifier attributes", got, err)
	}
	for name, bad := range map[string]driver.GPUExternalTextureDesc{
		"multi-plane NV12":  {Width: 4, Height: 4, Format: driver.GPUFormatR8Unorm, FourCC: 0x3231564e, Planes: desc.Planes},
		"format mismatch":   {Width: 4, Height: 4, Format: driver.GPUFormatR8Unorm, FourCC: drmFormatGR88, Planes: desc.Planes},
		"two planes for R8": {Width: 4, Height: 4, Format: driver.GPUFormatR8Unorm, FourCC: drmFormatR8, Planes: []driver.GPUDMABufPlane{{FD: 1}, {FD: 2}}},
	} {
		if _, err := dmaBufImageAttribs(&bad, true); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if f, ok := drmPlaneFormat(drmFormatR16); !ok || f != driver.GPUFormatR16Unorm {
		t.Errorf("R16 samples as %s", f)
	}
	if f, ok := drmPlaneFormat(drmFormatXRGB8888); !ok || f != driver.GPUFormatBGRA8Unorm {
		t.Errorf("XRGB8888 samples as %s", f)
	}
}

func TestGLGPUImportTextureBindsAndReleasesEGLImage(t *testing.T) {
	gl := newMockGL()
	imp := &fakeEGLImporter{modifiers: true}
	ctx := newGLGPUContext(gl, false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{ImportDMABuf: true})
	ctx.importer = imp
	luma := &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalDMABuf, Width: 8, Height: 8, Format: driver.GPUFormatR8Unorm, FourCC: drmFormatR8, Modifier: driver.GPUDRMFormatModInvalid, Planes: []driver.GPUDMABufPlane{{FD: 3, Pitch: 64}}}
	chroma := &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalDMABuf, Width: 4, Height: 4, Format: driver.GPUFormatRG8Unorm, FourCC: drmFormatGR88, Modifier: driver.GPUDRMFormatModInvalid, Planes: []driver.GPUDMABufPlane{{FD: 3, Offset: 512, Pitch: 64}}}
	_, errs := ctx.executeFrame(driver.GPUFrame{Ops: []driver.GPUResourceOp{
		{Kind: driver.GPUOpImportTexture, ID: 1, External: luma},
		{Kind: driver.GPUOpImportTexture, ID: 2, External: chroma},
		{Kind: driver.GPUOpWriteTexture, ID: 1, Data: []byte{1, 2, 3, 4}, DataLayout: driver.GPUDataLayout{BytesPerRow: 2}},
	}}, 0, 8, 8)
	if len(errs) != 1 || !strings.Contains(errs[0].message, "imported") {
		t.Fatalf("errors = %+v, want only the write to the imported texture rejected", errs)
	}
	if len(imp.live) != 2 || len(gl.eglImageTargets) != 2 || ctx.textures[2].eglImage == 0 || ctx.textures[2].format != driver.GPUFormatRG8Unorm {
		t.Fatalf("images %v, targets %v, textures %+v", imp.live, gl.eglImageTargets, ctx.textures)
	}
	if len(gl.texUploads) != 0 {
		t.Fatalf("an imported texture was uploaded to: %+v", gl.texUploads)
	}
	ctx.executeFrame(driver.GPUFrame{Ops: []driver.GPUResourceOp{{Kind: driver.GPUOpDestroyTexture, ID: 1}}}, 0, 8, 8)
	if len(imp.live) != 1 || len(gl.liveTextures) != 1 {
		t.Fatalf("after destroy: images %v, textures %v", imp.live, gl.liveTextures)
	}
	ctx.destroyAll()
	if len(imp.live) != 0 || len(gl.liveTextures) != 0 {
		t.Fatalf("leak after destroyAll: images %v, textures %v", imp.live, gl.liveTextures)
	}

	// Without an EGL importer, imports are unsupported.
	plain := newGLGPUContext(newMockGL(), false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{})
	if err := plain.importTexture(1, luma); err == nil || err.code != driver.GPUErrorUnsupported {
		t.Fatalf("import without EGL = %+v", err)
	}
}

// fakeCUDA records registrations and copies by GL texture and fails the call named fail.
type fakeCUDA struct {
	fail       string
	registered map[*cuda.Registration]uint32
	registers  int
	copies     map[uint32][]cuda.Plane
}

func (f *fakeCUDA) RegisterGLTexture(ctx uintptr, texture uint32) (*cuda.Registration, error) {
	if f.fail == "register" {
		return nil, errors.New("cuda: cuGraphicsGLRegisterImage failed: CUDA_ERROR_INVALID_GRAPHICS_CONTEXT (219)")
	}
	if f.registered == nil {
		f.registered = map[*cuda.Registration]uint32{}
	}
	reg := &cuda.Registration{}
	f.registered[reg] = texture
	f.registers++
	return reg, nil
}

func (f *fakeCUDA) Copy(reg *cuda.Registration, src cuda.Plane) error {
	if f.fail == "copy" {
		return errors.New("cuda: cuMemcpy2D failed: CUDA_ERROR_INVALID_VALUE (1)")
	}
	tex, ok := f.registered[reg]
	if !ok {
		return errors.New("copy into an unregistered texture")
	}
	if f.copies == nil {
		f.copies = map[uint32][]cuda.Plane{}
	}
	f.copies[tex] = append(f.copies[tex], src)
	return nil
}

func (f *fakeCUDA) Unregister(reg *cuda.Registration) error {
	delete(f.registered, reg)
	return nil
}

func nv12Planes(ptr uint64, w, h uint32) (luma, chroma *driver.GPUExternalTextureDesc) {
	luma = &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalCUDA, Width: w, Height: h, Format: driver.GPUFormatR8Unorm, CUDAContext: 0xc0, DevicePtr: ptr, Pitch: 2048}
	chroma = &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalCUDA, Width: w / 2, Height: h / 2, Format: driver.GPUFormatRG8Unorm, CUDAContext: 0xc0, DevicePtr: ptr + 2048*uint64(h), Pitch: 2048}
	return luma, chroma
}

func TestGLGPUImportCUDACopiesIntoOwnTexture(t *testing.T) {
	gl := newMockGL()
	cu := &fakeCUDA{}
	ctx := newGLGPUContext(gl, false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{ImportCUDA: true})
	ctx.SetCUDA(cu)
	luma := &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalCUDA, Width: 1920, Height: 1080, Format: driver.GPUFormatR16Unorm, CUDAContext: 0xc0, DevicePtr: 0x7000_0000, Pitch: 4096}
	chroma := &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalCUDA, Width: 960, Height: 540, Format: driver.GPUFormatRG16Unorm, CUDAContext: 0xc0, DevicePtr: 0x7000_0000 + 4096*1088, Pitch: 4096}
	_, errs := ctx.executeFrame(driver.GPUFrame{Ops: []driver.GPUResourceOp{
		{Kind: driver.GPUOpImportTexture, ID: 1, External: luma},
		{Kind: driver.GPUOpImportTexture, ID: 2, External: chroma},
		{Kind: driver.GPUOpWriteTexture, ID: 2, Data: []byte{1, 2, 3, 4}, DataLayout: driver.GPUDataLayout{BytesPerRow: 4}},
	}}, 0, 8, 8)
	if len(errs) != 1 || !strings.Contains(errs[0].message, "imported") {
		t.Fatalf("errors = %+v, want only the write to the imported texture rejected", errs)
	}
	y, uv := ctx.textures[1], ctx.textures[2]
	if y == nil || uv == nil || !y.imported || y.internalFmt != gpuGLR16 || uv.internalFmt != gpuGLRG16 || uv.width != 960 {
		t.Fatalf("textures = %+v", ctx.textures)
	}
	if got := cu.copies[y.glID]; len(got) != 1 || got[0] != (cuda.Plane{Context: 0xc0, DevicePtr: 0x7000_0000, Pitch: 4096, WidthInBytes: 3840, Height: 1080}) {
		t.Errorf("luma copies = %+v", got)
	}
	if got := cu.copies[uv.glID]; len(got) != 1 || got[0].DevicePtr != chroma.DevicePtr || got[0].WidthInBytes != 3840 || got[0].Height != 540 {
		t.Errorf("chroma copies = %+v", got)
	}
	if len(gl.texUploads) != 0 || len(gl.eglImageTargets) != 0 {
		t.Fatalf("a CUDA import was uploaded from the CPU or bound to an EGLImage: %+v %+v", gl.texUploads, gl.eglImageTargets)
	}
	if ctx.ImportedTextureCount() != 2 {
		t.Errorf("ImportedTextureCount = %d, want 2", ctx.ImportedTextureCount())
	}
	if err := ctx.importTexture(4, &driver.GPUExternalTextureDesc{Kind: driver.GPUExternalCUDA, Width: 4, Height: 4, Format: driver.GPUFormatRGBA16Float, CUDAContext: 1, DevicePtr: 1, Pitch: 32}); err == nil || err.code != driver.GPUErrorInvalidDescriptor {
		t.Fatalf("RGBA16Float CUDA plane = %+v", err)
	}

	// Without a CUDA device driving the context, CUDA imports are unsupported.
	plain := newGLGPUContext(newMockGL(), false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{})
	if err := plain.importTexture(1, luma); err == nil || err.code != driver.GPUErrorUnsupported {
		t.Fatalf("import without CUDA = %+v", err)
	}
}

func TestGLGPUImportCUDAReusesRegisteredTextures(t *testing.T) {
	gl := newMockGL()
	cu := &fakeCUDA{}
	ctx := newGLGPUContext(gl, false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{ImportCUDA: true})
	ctx.SetCUDA(cu)
	// A video's frames: each imports its two planes, and the frame before closes them once presented.
	var ids []driver.GPUID
	for frame := range 30 {
		luma, chroma := nv12Planes(0x7000_0000+uint64(frame)<<24, 1920, 1080)
		y, uv := driver.GPUID(2*frame+1), driver.GPUID(2*frame+2)
		ops := []driver.GPUResourceOp{
			{Kind: driver.GPUOpImportTexture, ID: y, External: luma},
			{Kind: driver.GPUOpImportTexture, ID: uv, External: chroma},
		}
		if len(ids) >= 4 {
			ops = append(ops, driver.GPUResourceOp{Kind: driver.GPUOpDestroyTexture, ID: ids[0]}, driver.GPUResourceOp{Kind: driver.GPUOpDestroyTexture, ID: ids[1]})
			ids = ids[2:]
		}
		ids = append(ids, y, uv)
		if _, errs := ctx.executeFrame(driver.GPUFrame{Ops: ops}, 0, 8, 8); len(errs) != 0 {
			t.Fatalf("frame %d: %+v", frame, errs)
		}
	}
	// Two frames are live and one frame's planes wait in the pool, so six textures ever get registered.
	if cu.registers != 6 || len(cu.registered) != 6 || len(gl.liveTextures) != 6 {
		t.Fatalf("registrations %d (%d live), GL textures %d; want 6 of each", cu.registers, len(cu.registered), len(gl.liveTextures))
	}
	copies := 0
	for _, c := range cu.copies {
		copies += len(c)
	}
	if copies != 60 || ctx.cudaPool.Len() != 2 {
		t.Fatalf("copies %d, free %d; want 60 and 2", copies, ctx.cudaPool.Len())
	}

	// The video shrinks: the old size's textures are unregistered as their frames close or the next import misses.
	for frame := range 3 {
		luma, chroma := nv12Planes(0x9000_0000, 1280, 720)
		y, uv := driver.GPUID(100+2*frame), driver.GPUID(101+2*frame)
		ops := []driver.GPUResourceOp{
			{Kind: driver.GPUOpImportTexture, ID: y, External: luma},
			{Kind: driver.GPUOpImportTexture, ID: uv, External: chroma},
			{Kind: driver.GPUOpDestroyTexture, ID: ids[0]},
			{Kind: driver.GPUOpDestroyTexture, ID: ids[1]},
		}
		ids = append(ids[2:], y, uv)
		ctx.executeFrame(driver.GPUFrame{Ops: ops}, 0, 8, 8)
	}
	if cu.registers != 12 || len(cu.registered) != 6 || len(gl.liveTextures) != 6 || ctx.cudaPool.Len() != 2 {
		t.Fatalf("after shrinking: %d registrations (%d live), %d GL textures, %d free; want 12, 6, 6, 2", cu.registers, len(cu.registered), len(gl.liveTextures), ctx.cudaPool.Len())
	}
	for id, tex := range ctx.textures {
		if tex.width != 1280 && tex.width != 640 {
			t.Errorf("texture %d is %dx%d after the size change", id, tex.width, tex.height)
		}
	}

	// Closing the device unregisters and deletes every texture, free or live.
	ctx.destroyAll()
	if len(cu.registered) != 0 || len(gl.liveTextures) != 0 || ctx.cudaPool.Len() != 0 {
		t.Fatalf("leak after destroyAll: %d registered, %d GL textures, %d free", len(cu.registered), len(gl.liveTextures), ctx.cudaPool.Len())
	}
}

func TestGLGPUImportCUDAUnwindsFailures(t *testing.T) {
	gl := newMockGL()
	cu := &fakeCUDA{fail: "register"}
	ctx := newGLGPUContext(gl, false, 1, driver.DefaultGPULimits(), driver.GPUFeatures{ImportCUDA: true})
	ctx.SetCUDA(cu)
	luma, _ := nv12Planes(0x7000_0000, 64, 64)
	if err := ctx.importTexture(1, luma); err == nil || err.code != driver.GPUErrorFailed || !strings.Contains(err.message, "INVALID_GRAPHICS_CONTEXT") {
		t.Fatalf("failed registration = %+v", err)
	}
	if len(gl.liveTextures) != 0 || len(ctx.textures) != 0 {
		t.Fatalf("a failed registration left GL textures %v", gl.liveTextures)
	}
	// A failed copy unregisters and deletes the texture rather than pooling one whose contents are unknown.
	cu.fail = ""
	if err := ctx.importTexture(1, luma); err != nil {
		t.Fatal(err)
	}
	ctx.deleteTexture(1)
	cu.fail = "copy"
	if err := ctx.importTexture(2, luma); err == nil || err.code != driver.GPUErrorFailed {
		t.Fatalf("failed copy = %+v", err)
	}
	if len(gl.liveTextures) != 0 || len(cu.registered) != 0 || ctx.cudaPool.Len() != 0 || len(ctx.textures) != 0 {
		t.Fatalf("after a failed copy: GL textures %v, %d registered, %d free", gl.liveTextures, len(cu.registered), ctx.cudaPool.Len())
	}
}

func TestGLCUDATextureFormatSwizzlesBGRA(t *testing.T) {
	if internal, pf, _, bgra, ok := glCUDATextureFormat(driver.GPUFormatBGRA8Unorm); !ok || !bgra || internal != gpuGLRGBA8 || pf != gpuGLRGBA {
		t.Errorf("BGRA8 = %#x %#x %v %v", internal, pf, bgra, ok)
	}
	if _, _, _, bgra, ok := glCUDATextureFormat(driver.GPUFormatRGBA8Unorm); !ok || bgra {
		t.Errorf("RGBA8 swizzles or is unsupported")
	}
}
