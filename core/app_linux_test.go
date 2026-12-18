//go:build !android

package core

import (
	"testing"
	"testing/fstest"
)

func TestFlatpakAppID(t *testing.T) {
	const packaged = "org.example.App"
	const native = "example.app"
	root := fstest.MapFS{".flatpak-info": {}}
	if got := flatpakAppID(root, packaged, native); got != packaged {
		t.Fatalf("sandbox ID = %q, want %q", got, packaged)
	}
	if got := flatpakAppID(fstest.MapFS{}, packaged, native); got != native {
		t.Fatalf("inherited FLATPAK_ID changed native ID to %q", got)
	}
	for _, id := range []string{"", ".", "..", "other/app"} {
		if got := flatpakAppID(root, id, native); got != native {
			t.Errorf("FLATPAK_ID=%q changed native ID to %q", id, got)
		}
	}
}
