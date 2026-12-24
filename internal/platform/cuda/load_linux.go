//go:build linux && !android && (amd64 || arm64)

package cuda

import (
	"fmt"

	"github.com/ebitengine/purego"
)

func loadFunctions(fn *functions) error {
	lib, err := purego.Dlopen("libcuda.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return fmt.Errorf("cuda: libcuda.so.1 unavailable: %w", err)
	}
	return bindFunctions(fn, func(name string) (uintptr, error) { return purego.Dlsym(lib, name) }, purego.RegisterFunc)
}
