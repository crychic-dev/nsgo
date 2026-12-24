//go:build !((linux && !android) || windows) || !(amd64 || arm64)

package cuda

import "errors"

func loadFunctions(*functions) error {
	return errors.New("cuda: CUDA is unavailable on this target")
}
