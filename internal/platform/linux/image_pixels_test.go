//go:build linux && !android

package linux

import (
	"image"
	"testing"
	"time"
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

func TestShowAnimationSharesPictureDataAndStepsFrames(t *testing.T) {
	saved := pictures
	pictures = &pictureCache{entries: map[pictureKey]*pictureEntry{}}
	defer func() { pictures = saved }()

	f0 := image.NewRGBA(image.Rect(0, 0, 2, 1))
	f1 := image.NewRGBA(image.Rect(0, 0, 2, 1))
	copy(f0.Pix, []byte{10, 20, 30, 255, 40, 50, 60, 255})
	copy(f1.Pix, []byte{70, 80, 90, 255, 100, 110, 120, 255})
	anim := &driver.PixelAnimation{
		Frames: []driver.PixelFrame{
			{Pixels: f0, Delay: 50 * time.Millisecond},
			{Pixels: f1, Delay: 50 * time.Millisecond},
		},
	}
	src := driver.ImageSource{Animation: anim}

	var a, b imageSlot
	a.showAnimation(src, false)
	b.showAnimation(src, false)
	defer a.reset(driver.ImageSource{})
	defer b.reset(driver.ImageSource{})

	if a.pic == nil || b.pic == nil || a.pic == b.pic {
		t.Fatalf("expected distinct picture handles per slot")
	}
	if a.pic.data == nil || a.pic.data != b.pic.data || a.pic.data.refs != 2 {
		t.Fatalf("expected shared pictureData with 2 refs, got same=%v refs=%d", a.pic.data == b.pic.data, a.pic.data.refs)
	}
	if !a.pic.rgba || &a.pic.frames[0].Pix[0] != &f0.Pix[0] || &a.pic.frames[1].Pix[0] != &f1.Pix[0] {
		t.Fatal("packed animation frames were copied instead of read in place")
	}

	// Stepping slot a advances to frame 1 without affecting slot b.
	t0 := time.Now()
	a.frameAt = t0
	if !a.step(t0.Add(60 * time.Millisecond)) || a.frame != 1 || &a.pic.pix[0] != &f1.Pix[0] {
		t.Fatalf("step to frame 1 failed: frame=%d", a.frame)
	}
	if b.frame != 0 || &b.pic.pix[0] != &f0.Pix[0] {
		t.Fatalf("stepping slot a mutated slot b: frame=%d", b.frame)
	}

	// Still mode keeps only frame 0 and does not animate.
	var still imageSlot
	still.showAnimation(src, true)
	defer still.reset(driver.ImageSource{})
	if still.pic == nil || still.pic.frames != nil || &still.pic.pix[0] != &f0.Pix[0] {
		t.Fatalf("still showAnimation produced frames=%v, want nil", still.pic.frames)
	}
}
