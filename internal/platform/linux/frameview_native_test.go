//go:build linux && !android

package linux

import (
	"testing"

	"golang.org/x/sys/unix"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

const drmFormatNV12 = 0x3231564e // 'NV12'

// TestDMABufFrameGoesBackOnce checks that a frame GTK wraps goes back to
// its decoder once its texture is gone, and one GTK refuses goes back at
// once, each exactly once.
func TestDMABufFrameGoesBackOnce(t *testing.T) {
	if err := openLibs(); err != nil {
		t.Skip(err)
	}
	if !bindDMABufFrames() {
		t.Skip("GTK has no DMA-BUF texture builder")
	}
	if !gtkDisplayReady() {
		t.Skip("no display")
	}
	display := gdkDisplayGetDefault()
	const w, h = 64, 32
	fd, err := unix.MemfdCreate("nv12", 0)
	if err != nil {
		t.Skip(err)
	}
	defer unix.Close(fd)
	if err := unix.Ftruncate(fd, w*h*3/2); err != nil {
		t.Fatal(err)
	}
	released := 0
	frame := func(fourcc uint32) *driver.DMABufFrame {
		return &driver.DMABufFrame{Width: w, Height: h, FourCC: fourcc, Modifier: 0,
			Planes:  []driver.DMABufFramePlane{{FD: fd, Stride: w}, {FD: fd, Offset: w * h, Stride: w}},
			Release: func() { released++ }}
	}

	tex := dmabufTexture(display, frame(drmFormatNV12))
	if tex == 0 {
		if released != 1 {
			t.Fatalf("a refused frame went back %d times, want 1", released)
		}
		t.Skip("GTK refused a linear NV12 frame on this display")
	}
	if released != 0 {
		t.Fatalf("a frame went back while its texture lives (%d)", released)
	}
	gObjectUnref(tex)
	if released != 1 {
		t.Fatalf("frame went back %d times after its texture went, want 1", released)
	}

	released = 0
	if tex := dmabufTexture(display, frame(0)); tex != 0 {
		gObjectUnref(tex)
		t.Fatal("GTK wrapped a frame of no format")
	}
	if released != 1 {
		t.Fatalf("a refused frame went back %d times, want 1", released)
	}
}
