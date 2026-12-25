//go:build linux && !android

package linux

import (
	"image"
	"testing"
	"unsafe"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestShowPixelsReadsPackedPixelsInPlace(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	copy(src.Pix, []byte{10, 20, 30, 255, 40, 50, 60, 128})
	var s imageSlot
	s.showPixels(driver.ImageSource{Pixels: src, Frozen: true})
	defer s.reset(driver.ImageSource{})
	if &s.pic.pix[0] != &src.Pix[0] {
		t.Fatal("packed pixels were copied")
	}
	if got := s.pic.rgbaPix(); &got[0] != &src.Pix[0] {
		t.Fatal("rgbaPix copied RGBA pixels")
	}
	surf := s.pic.makeSurface(0, false)
	if surf == 0 {
		t.Skip("no Cairo")
	}
	defer cairoSurfaceDestroy(surf)
	got := unsafe.Slice((*byte)(cPointer(cairoImageSurfaceGetData(surf))), 8)
	want := []byte{30, 20, 10, 255, 60, 50, 40, 128}
	if string(got) != string(want) {
		t.Fatalf("surface = %v, want BGRA %v", got, want)
	}
}

func TestShowPixelsCopiesUnpackedPixels(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 1)).SubImage(image.Rect(2, 0, 4, 1)).(*image.RGBA)
	src.Pix[0], src.Pix[2] = 1, 3
	var s imageSlot
	s.showPixels(driver.ImageSource{Pixels: src})
	defer s.reset(driver.ImageSource{})
	if s.pic.rgba || s.pic.pix[0] != 3 || s.pic.pix[2] != 1 {
		t.Fatalf("unpacked pixels = %v, rgba %v; want a BGRA copy", s.pic.pix[:4], s.pic.rgba)
	}
}
