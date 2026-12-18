//go:build !android

package core

import (
	"io/fs"
	"os"
	"strings"
)

// The backend takes a copy of App().ID during package initialization.
func init() {
	appID = flatpakAppID(os.DirFS("/"), os.Getenv("FLATPAK_ID"), appID)
}

func flatpakAppID(root fs.FS, id, fallback string) string {
	if !fs.ValidPath(id) || id == "." || strings.Contains(id, "/") {
		return fallback
	}
	if _, err := fs.Stat(root, ".flatpak-info"); err != nil {
		return fallback
	}
	return id
}
