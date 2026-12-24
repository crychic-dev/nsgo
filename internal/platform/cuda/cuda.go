// Package cuda copies planes in CUDA device memory, such as NVDEC's frames, into OpenGL and Direct3D 11 textures through CUDA's graphics interop (gpu.ExternalCUDA, #2296). It loads the driver API from libcuda.so.1 or nvcuda.dll at run time, so a machine without NVIDIA's driver only reports no support.
package cuda

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

// result is a CUresult.
type result int32

const success result = 0

// CUDA driver API constants (cuda.h, cudaGL.h, cudaD3D11.h).
const (
	memoryTypeDevice     = 2 // CU_MEMORYTYPE_DEVICE
	memoryTypeArray      = 3 // CU_MEMORYTYPE_ARRAY
	mapFlagsWriteDiscard = 2 // CU_GRAPHICS_MAP_RESOURCE_FLAGS_WRITE_DISCARD
	registerFlagsNone    = 0 // CU_GRAPHICS_REGISTER_FLAGS_NONE
	glDeviceListAll      = 1 // CU_GL_DEVICE_LIST_ALL
	d3d11DeviceListAll   = 1 // CU_D3D11_DEVICE_LIST_ALL
	glTexture2D          = 0x0DE1
	maxInteropDevices    = 16
	interopResourceCount = 1
	defaultStream        = 0
	mappedArrayIndex     = 0
	mappedArrayMipLevel  = 0
)

// memcpy2D is CUDA_MEMCPY2D on 64-bit targets, the only ones CUDA supports.
type memcpy2D struct {
	srcXInBytes, srcY uintptr
	srcMemoryType     uint32
	_                 uint32
	srcHost           uintptr
	srcDevice         uint64
	srcArray          uintptr
	srcPitch          uintptr
	dstXInBytes, dstY uintptr
	dstMemoryType     uint32
	_                 uint32
	dstHost           uintptr
	dstDevice         uint64
	dstArray          uintptr
	dstPitch          uintptr
	widthInBytes      uintptr
	height            uintptr
}

// functions holds the driver API entry points; a nil GL or Direct3D 11 one means the library lacks that interop.
type functions struct {
	init                   func(flags uint32) result
	ctxPushCurrent         func(ctx uintptr) result
	ctxPopCurrent          func(ctx *uintptr) result
	getErrorName           func(r result, name **byte) result
	graphicsSetMapFlags    func(resource uintptr, flags uint32) result
	graphicsMapResources   func(count uint32, resources *uintptr, stream uintptr) result
	graphicsMappedArray    func(array *uintptr, resource uintptr, index, level uint32) result
	graphicsUnmapResources func(count uint32, resources *uintptr, stream uintptr) result
	graphicsUnregister     func(resource uintptr) result
	memcpy2D               func(p *memcpy2D) result
	glGetDevices           func(count *uint32, devices *int32, size uint32, list uint32) result
	glRegisterImage        func(resource *uintptr, image uint32, target uint32, flags uint32) result
	d3d11GetDevices        func(count *uint32, devices *int32, size uint32, device uintptr, list uint32) result
	d3d11RegisterResource  func(resource *uintptr, d3dResource uintptr, flags uint32) result
}

// Driver is the CUDA driver API of the process.
type Driver struct {
	fn functions
}

var (
	loadOnce   sync.Once
	loadDriver *Driver
	loadErr    error
)

// Load opens libcuda and initializes it once per process. It fails where the library is missing or finds no CUDA device.
func Load() (*Driver, error) {
	loadOnce.Do(func() {
		if unsafe.Sizeof(uintptr(0)) != 8 {
			loadErr = errors.New("cuda: CUDA needs a 64-bit process")
			return
		}
		var fn functions
		if loadErr = loadFunctions(&fn); loadErr != nil {
			return
		}
		d := &Driver{fn: fn}
		if r := fn.init(0); r != success {
			loadErr = d.error("cuInit", r)
			return
		}
		loadDriver = d
	})
	return loadDriver, loadErr
}

// ForCurrentGL returns the driver when a CUDA device drives the OpenGL context current on the calling thread, or nil.
func ForCurrentGL() *Driver {
	d, err := Load()
	if err != nil || !d.drivesCurrentGL() {
		return nil
	}
	return d
}

// ForD3D11 returns the driver when a CUDA device drives the ID3D11Device device, or nil.
func ForD3D11(device uintptr) *Driver {
	d, err := Load()
	if err != nil || !d.drivesD3D11(device) {
		return nil
	}
	return d
}

func (d *Driver) drivesCurrentGL() bool {
	if d.fn.glGetDevices == nil || d.fn.glRegisterImage == nil {
		return false
	}
	var count uint32
	var devices [maxInteropDevices]int32
	return d.fn.glGetDevices(&count, &devices[0], maxInteropDevices, glDeviceListAll) == success && count > 0
}

func (d *Driver) drivesD3D11(device uintptr) bool {
	if device == 0 || d.fn.d3d11GetDevices == nil || d.fn.d3d11RegisterResource == nil {
		return false
	}
	var count uint32
	var devices [maxInteropDevices]int32
	return d.fn.d3d11GetDevices(&count, &devices[0], maxInteropDevices, device, d3d11DeviceListAll) == success && count > 0
}

// Plane is a plane in CUDA device memory: its CUcontext, its CUdeviceptr, its row pitch, and the bytes and rows to copy.
type Plane struct {
	Context      uintptr
	DevicePtr    uint64
	Pitch        uint32
	WidthInBytes uint32
	Height       uint32
}

// Registration is a texture registered with CUDA in one context, which copies map, fill and unmap until Unregister.
type Registration struct {
	ctx, res uintptr
}

// RegisterGLTexture registers the GL_TEXTURE_2D texture of the OpenGL context current on the calling thread in the CUcontext ctx, for copies that overwrite all of it.
func (d *Driver) RegisterGLTexture(ctx uintptr, texture uint32) (*Registration, error) {
	if d.fn.glRegisterImage == nil {
		return nil, errors.New("cuda: libcuda has no OpenGL interop")
	}
	return d.register(ctx, "cuGraphicsGLRegisterImage", func(res *uintptr) result {
		return d.fn.glRegisterImage(res, texture, glTexture2D, registerFlagsNone)
	})
}

// RegisterD3D11Texture registers the ID3D11Texture2D texture in the CUcontext ctx, for copies that overwrite all of it.
func (d *Driver) RegisterD3D11Texture(ctx, texture uintptr) (*Registration, error) {
	if d.fn.d3d11RegisterResource == nil {
		return nil, errors.New("cuda: libcuda has no Direct3D 11 interop")
	}
	return d.register(ctx, "cuGraphicsD3D11RegisterResource", func(res *uintptr) result {
		return d.fn.d3d11RegisterResource(res, texture, registerFlagsNone)
	})
}

func (d *Driver) register(ctx uintptr, name string, register func(*uintptr) result) (*Registration, error) {
	if ctx == 0 {
		return nil, errors.New("cuda: a registration needs a context")
	}
	reg := &Registration{ctx: ctx}
	err := d.inContext(ctx, func() error {
		if r := register(&reg.res); r != success {
			return d.error(name, r)
		}
		if r := d.fn.graphicsSetMapFlags(reg.res, mapFlagsWriteDiscard); r != success {
			d.fn.graphicsUnregister(reg.res)
			return d.error("cuGraphicsResourceSetMapFlags", r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return reg, nil
}

// Copy maps reg, copies src into its array on the GPU and unmaps it. CUDA orders the copy after the graphics commands issued before it and before those issued after it.
func (d *Driver) Copy(reg *Registration, src Plane) error {
	if reg == nil || src.Context != reg.ctx {
		return errors.New("cuda: a plane is copied only into a texture registered in its context")
	}
	if src.DevicePtr == 0 {
		return errors.New("cuda: a plane needs a device pointer")
	}
	if src.Pitch < src.WidthInBytes {
		return fmt.Errorf("cuda: pitch %d is shorter than a row of %d bytes", src.Pitch, src.WidthInBytes)
	}
	return d.inContext(reg.ctx, func() (err error) {
		res := reg.res
		if r := d.fn.graphicsMapResources(interopResourceCount, &res, defaultStream); r != success {
			return d.error("cuGraphicsMapResources", r)
		}
		defer func() {
			if r := d.fn.graphicsUnmapResources(interopResourceCount, &res, defaultStream); r != success && err == nil {
				err = d.error("cuGraphicsUnmapResources", r)
			}
		}()
		var array uintptr
		if r := d.fn.graphicsMappedArray(&array, res, mappedArrayIndex, mappedArrayMipLevel); r != success {
			return d.error("cuGraphicsSubResourceGetMappedArray", r)
		}
		p := memcpy2D{
			srcMemoryType: memoryTypeDevice,
			srcDevice:     src.DevicePtr,
			srcPitch:      uintptr(src.Pitch),
			dstMemoryType: memoryTypeArray,
			dstArray:      array,
			widthInBytes:  uintptr(src.WidthInBytes),
			height:        uintptr(src.Height),
		}
		if r := d.fn.memcpy2D(&p); r != success {
			return d.error("cuMemcpy2D", r)
		}
		return nil
	})
}

// Unregister releases reg; unregister a texture before deleting it.
func (d *Driver) Unregister(reg *Registration) error {
	return d.inContext(reg.ctx, func() error {
		if r := d.fn.graphicsUnregister(reg.res); r != success {
			return d.error("cuGraphicsUnregisterResource", r)
		}
		return nil
	})
}

// inContext runs f with ctx current on the calling thread.
func (d *Driver) inContext(ctx uintptr, f func() error) (err error) {
	// A context is current per OS thread, so the pop must run on the thread of the push.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r := d.fn.ctxPushCurrent(ctx); r != success {
		return d.error("cuCtxPushCurrent", r)
	}
	defer func() {
		var popped uintptr
		if r := d.fn.ctxPopCurrent(&popped); r != success && err == nil {
			err = d.error("cuCtxPopCurrent", r)
		}
	}()
	return f()
}

// error describes the CUresult r a call returned by its name, such as CUDA_ERROR_INVALID_GRAPHICS_CONTEXT.
func (d *Driver) error(call string, r result) error {
	var name *byte
	if d.fn.getErrorName != nil && d.fn.getErrorName(r, &name) == success && name != nil {
		return fmt.Errorf("cuda: %s failed: %s (%d)", call, goString(name), r)
	}
	return fmt.Errorf("cuda: %s failed with CUresult %d", call, r)
}

func goString(p *byte) string {
	var n uintptr
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}
