package cuda

import "fmt"

// bindFunctions resolves fn's entry points with lookup and binds them with register: the ones every copy needs, or an error, and the interops the library has.
func bindFunctions(fn *functions, lookup func(string) (uintptr, error), register func(fptr any, cfn uintptr)) error {
	bind := func(out any, name string) bool {
		addr, err := lookup(name)
		if err != nil || addr == 0 {
			return false
		}
		register(out, addr)
		return true
	}
	for _, f := range []struct {
		out  any
		name string
	}{
		{&fn.init, "cuInit"},
		{&fn.ctxPushCurrent, "cuCtxPushCurrent_v2"},
		{&fn.ctxPopCurrent, "cuCtxPopCurrent_v2"},
		{&fn.getErrorName, "cuGetErrorName"},
		{&fn.graphicsSetMapFlags, "cuGraphicsResourceSetMapFlags_v2"},
		{&fn.graphicsMapResources, "cuGraphicsMapResources"},
		{&fn.graphicsMappedArray, "cuGraphicsSubResourceGetMappedArray"},
		{&fn.graphicsUnmapResources, "cuGraphicsUnmapResources"},
		{&fn.graphicsUnregister, "cuGraphicsUnregisterResource"},
		{&fn.memcpy2D, "cuMemcpy2D_v2"},
	} {
		if !bind(f.out, f.name) {
			return fmt.Errorf("cuda: libcuda lacks %s", f.name)
		}
	}
	if !bind(&fn.glGetDevices, "cuGLGetDevices_v2") || !bind(&fn.glRegisterImage, "cuGraphicsGLRegisterImage") {
		fn.glGetDevices, fn.glRegisterImage = nil, nil
	}
	if !bind(&fn.d3d11GetDevices, "cuD3D11GetDevices") || !bind(&fn.d3d11RegisterResource, "cuGraphicsD3D11RegisterResource") {
		fn.d3d11GetDevices, fn.d3d11RegisterResource = nil, nil
	}
	return nil
}
