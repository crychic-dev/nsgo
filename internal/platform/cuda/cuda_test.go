package cuda

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

// fakeDriver records the driver calls a copy makes and fails the one named fail.
type fakeDriver struct {
	calls   []string
	fail    string
	current []uintptr
	copied  memcpy2D
	glTex   uint32
	d3dTex  uintptr
}

func (f *fakeDriver) call(name string) result {
	f.calls = append(f.calls, name)
	if name == f.fail {
		return 219 // CUDA_ERROR_INVALID_GRAPHICS_CONTEXT
	}
	return success
}

func (f *fakeDriver) driver() *Driver {
	errName := []byte("CUDA_ERROR_INVALID_GRAPHICS_CONTEXT\x00")
	return &Driver{fn: functions{
		init: func(uint32) result { return f.call("init") },
		ctxPushCurrent: func(ctx uintptr) result {
			f.current = append(f.current, ctx)
			return f.call("push")
		},
		ctxPopCurrent: func(ctx *uintptr) result {
			*ctx = f.current[len(f.current)-1]
			f.current = f.current[:len(f.current)-1]
			return f.call("pop")
		},
		getErrorName: func(_ result, name **byte) result {
			*name = &errName[0]
			return success
		},
		graphicsSetMapFlags: func(res uintptr, flags uint32) result {
			if res != 0x77 || flags != mapFlagsWriteDiscard {
				return 1
			}
			return f.call("flags")
		},
		graphicsMapResources: func(n uint32, res *uintptr, stream uintptr) result {
			if n != 1 || *res != 0x77 || stream != 0 {
				return 1
			}
			return f.call("map")
		},
		graphicsMappedArray: func(arr *uintptr, res uintptr, index, level uint32) result {
			*arr = 0x99
			return f.call("array")
		},
		graphicsUnmapResources: func(n uint32, res *uintptr, stream uintptr) result { return f.call("unmap") },
		graphicsUnregister:     func(res uintptr) result { return f.call("unregister") },
		memcpy2D: func(p *memcpy2D) result {
			f.copied = *p
			return f.call("copy")
		},
		glGetDevices: func(count *uint32, devices *int32, size, list uint32) result {
			*count = 1
			return f.call("gldevices")
		},
		glRegisterImage: func(res *uintptr, image, target, flags uint32) result {
			if target != glTexture2D || flags != registerFlagsNone {
				return 1
			}
			f.glTex, *res = image, 0x77
			return f.call("register")
		},
		d3d11GetDevices: func(count *uint32, devices *int32, size uint32, device uintptr, list uint32) result {
			if device != 0x5150 {
				return f.call("d3ddevices-none")
			}
			*count = 1
			return f.call("d3ddevices")
		},
		d3d11RegisterResource: func(res *uintptr, tex uintptr, flags uint32) result {
			f.d3dTex, *res = tex, 0x77
			return f.call("register")
		},
	}}
}

func TestMemcpy2DLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("CUDA runs only in 64-bit processes")
	}
	var p memcpy2D
	// Offsets of CUDA_MEMCPY2D's fields in cuda.h on LP64 and LLP64 targets.
	for name, got := range map[string]uintptr{
		"srcMemoryType": unsafe.Offsetof(p.srcMemoryType),
		"srcHost":       unsafe.Offsetof(p.srcHost),
		"srcDevice":     unsafe.Offsetof(p.srcDevice),
		"srcPitch":      unsafe.Offsetof(p.srcPitch),
		"dstMemoryType": unsafe.Offsetof(p.dstMemoryType),
		"dstArray":      unsafe.Offsetof(p.dstArray),
		"WidthInBytes":  unsafe.Offsetof(p.widthInBytes),
		"Height":        unsafe.Offsetof(p.height),
	} {
		want := map[string]uintptr{"srcMemoryType": 16, "srcHost": 24, "srcDevice": 32, "srcPitch": 48, "dstMemoryType": 72, "dstArray": 96, "WidthInBytes": 112, "Height": 120}[name]
		if got != want {
			t.Errorf("%s at %d, want %d", name, got, want)
		}
	}
	if s := unsafe.Sizeof(p); s != 128 {
		t.Errorf("CUDA_MEMCPY2D is %d bytes, want 128", s)
	}
}

func TestCopyToGLTexture(t *testing.T) {
	f := &fakeDriver{}
	d := f.driver()
	src := Plane{Context: 0xc0, DevicePtr: 0x7000_0000, Pitch: 2048, WidthInBytes: 1920, Height: 1080}
	if err := d.CopyToGLTexture(src, 5); err != nil {
		t.Fatal(err)
	}
	if want := []string{"push", "register", "flags", "map", "array", "copy", "unmap", "unregister", "pop"}; !slices.Equal(f.calls, want) {
		t.Fatalf("calls = %v, want %v", f.calls, want)
	}
	want := memcpy2D{srcMemoryType: memoryTypeDevice, srcDevice: 0x7000_0000, srcPitch: 2048, dstMemoryType: memoryTypeArray, dstArray: 0x99, widthInBytes: 1920, height: 1080}
	if f.copied != want || f.glTex != 5 || len(f.current) != 0 {
		t.Fatalf("copied %+v into texture %d, contexts left %v", f.copied, f.glTex, f.current)
	}
}

func TestCopyUnwindsOnFailure(t *testing.T) {
	src := Plane{Context: 0xc0, DevicePtr: 0x1000, Pitch: 64, WidthInBytes: 64, Height: 4}
	for fail, want := range map[string][]string{
		"push":     {"push"},
		"register": {"push", "register", "pop"},
		"map":      {"push", "register", "flags", "map", "unregister", "pop"},
		"copy":     {"push", "register", "flags", "map", "array", "copy", "unmap", "unregister", "pop"},
		"unmap":    {"push", "register", "flags", "map", "array", "copy", "unmap", "unregister", "pop"},
	} {
		f := &fakeDriver{fail: fail}
		err := f.driver().CopyToD3D11Texture(src, 0xd3d)
		if err == nil || !strings.Contains(err.Error(), "CUDA_ERROR_INVALID_GRAPHICS_CONTEXT") {
			t.Errorf("%s failing: err = %v", fail, err)
		}
		if !slices.Equal(f.calls, want) {
			t.Errorf("%s failing: calls = %v, want %v", fail, f.calls, want)
		}
		if fail != "push" && len(f.current) != 0 {
			t.Errorf("%s failing: context %v left current", fail, f.current)
		}
	}
}

func TestCopyRejectsBadPlanes(t *testing.T) {
	f := &fakeDriver{}
	d := f.driver()
	for name, src := range map[string]Plane{
		"no context":  {DevicePtr: 1, Pitch: 4, WidthInBytes: 4, Height: 1},
		"no pointer":  {Context: 1, Pitch: 4, WidthInBytes: 4, Height: 1},
		"short pitch": {Context: 1, DevicePtr: 1, Pitch: 3, WidthInBytes: 4, Height: 1},
	} {
		if err := d.CopyToGLTexture(src, 1); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("rejected planes reached the driver: %v", f.calls)
	}
}

func TestInteropDevices(t *testing.T) {
	f := &fakeDriver{}
	d := f.driver()
	if !d.drivesCurrentGL() || !d.drivesD3D11(0x5150) {
		t.Error("a CUDA device driving the GL context or D3D11 device was not found")
	}
	if d.drivesD3D11(0x1234) || d.drivesD3D11(0) {
		t.Error("a D3D11 device no CUDA device drives was reported as driven")
	}
	d.fn.glGetDevices, d.fn.glRegisterImage = nil, nil
	if d.drivesCurrentGL() {
		t.Error("a library without GL interop was reported as driving the GL context")
	}
	if err := d.CopyToGLTexture(Plane{Context: 1, DevicePtr: 1, Pitch: 4, WidthInBytes: 4, Height: 1}, 1); err == nil {
		t.Error("a copy without GL interop was accepted")
	}
}

func TestBindFunctions(t *testing.T) {
	symbols := map[string]uintptr{}
	for i, name := range []string{"cuInit", "cuCtxPushCurrent_v2", "cuCtxPopCurrent_v2", "cuGetErrorName", "cuGraphicsResourceSetMapFlags_v2", "cuGraphicsMapResources", "cuGraphicsSubResourceGetMappedArray", "cuGraphicsUnmapResources", "cuGraphicsUnregisterResource", "cuMemcpy2D_v2", "cuGLGetDevices_v2", "cuGraphicsGLRegisterImage"} {
		symbols[name] = uintptr(i + 1)
	}
	lookup := func(name string) (uintptr, error) {
		if a := symbols[name]; a != 0 {
			return a, nil
		}
		return 0, errors.New("missing " + name)
	}
	var bound []uintptr
	register := func(_ any, addr uintptr) { bound = append(bound, addr) }
	var fn functions
	if err := bindFunctions(&fn, lookup, register); err != nil {
		t.Fatal(err)
	}
	// Linux's libcuda has no Direct3D 11 entry points; its GL interop still binds.
	if len(bound) != len(symbols) {
		t.Errorf("bound %d entry points, want %d", len(bound), len(symbols))
	}
	delete(symbols, "cuMemcpy2D_v2")
	if err := bindFunctions(&functions{}, lookup, register); err == nil || !strings.Contains(err.Error(), "cuMemcpy2D_v2") {
		t.Errorf("a library without cuMemcpy2D_v2 bound: %v", err)
	}
}
