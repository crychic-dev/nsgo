//go:build windows && (amd64 || arm64)

package cuda

import (
	"fmt"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/windows"
)

func loadFunctions(fn *functions) error {
	lib := windows.NewLazySystemDLL("nvcuda.dll")
	if err := lib.Load(); err != nil {
		return fmt.Errorf("cuda: nvcuda.dll unavailable: %w", err)
	}
	return bindFunctions(fn, func(name string) (uintptr, error) {
		p := lib.NewProc(name)
		if err := p.Find(); err != nil {
			return 0, err
		}
		return p.Addr(), nil
	}, purego.RegisterFunc)
}
