package core

import (
	"sync"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

type fakeFrameBackend struct {
	mu        sync.Mutex
	supported bool
	shown     []driver.NodeID
	cleared   []driver.NodeID
}

func (f *fakeFrameBackend) SupportsDMABufFrames() bool { return f.supported }

func (f *fakeFrameBackend) ShowFrame(_ uint32, viewID driver.NodeID, frame *driver.DMABufFrame) {
	f.mu.Lock()
	f.shown = append(f.shown, viewID)
	f.mu.Unlock()
	frame.Release()
}

func (f *fakeFrameBackend) ClearFrame(_ uint32, viewID driver.NodeID) {
	f.mu.Lock()
	f.cleared = append(f.cleared, viewID)
	f.mu.Unlock()
}

func countingFrame(released *int) *DMABufFrame {
	return &DMABufFrame{Width: 4, Height: 2, Release: func() { *released++ }}
}

func TestFrameSinkReleasesFramesNoViewShows(t *testing.T) {
	sink := NewFrameSink()
	released := 0
	if sink.Show(countingFrame(&released)) {
		t.Fatal("an unmounted sink reported a frame shown")
	}
	if released != 1 {
		t.Fatalf("released = %d, want 1", released)
	}

	unsupported := &fakeFrameBackend{}
	h := newHost(t, Size{Width: 400, Height: 300}, func(*Scope) Node { return FrameView{Sink: sink} })
	h.tree.SetPlatform(unsupported)
	h.commit()
	if sink.Show(countingFrame(&released)) || released != 2 {
		t.Fatalf("a sink on a platform without DMA-BUF frames showed one (released %d)", released)
	}
	if len(unsupported.shown) != 0 {
		t.Fatalf("frames reached an unsupported backend: %v", unsupported.shown)
	}
}

func TestFrameViewSendsFramesOffCommitAndClearsOnUnmount(t *testing.T) {
	backend := &fakeFrameBackend{supported: true}
	sink := NewFrameSink()
	var on *Signal[bool]
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		on = NewSignal(cx, true)
		return Show{When: on.Get, Then: func(*Scope) Node {
			return FrameView{Sink: sink, ResizeMode: Contain, Style: Style{Width: Pct(100), Height: Pct(100)}}
		}}
	})
	h.tree.SetPlatform(backend)
	b := h.commit()
	var viewID driver.NodeID
	for _, it := range b.Items {
		if it.Kind == driver.ItemCreate && it.View == driver.KindImage {
			viewID = it.ID
		}
	}
	if viewID == 0 {
		t.Fatal("FrameView mounted no image view")
	}

	released := 0
	if !sink.Show(countingFrame(&released)) {
		t.Fatal("a mounted sink did not show its frame")
	}
	if len(backend.shown) != 1 || backend.shown[0] != viewID || released != 1 {
		t.Fatalf("shown %v, released %d; want the frame in view %d, released by the backend", backend.shown, released, viewID)
	}
	if b := h.commit(); len(b.Items) != 0 {
		t.Fatalf("showing a frame committed %d items", len(b.Items))
	}

	on.Set(false)
	h.commit()
	if len(backend.cleared) != 1 || backend.cleared[0] != viewID {
		t.Fatalf("cleared %v, want view %d once", backend.cleared, viewID)
	}
	if sink.Show(countingFrame(&released)) || released != 2 {
		t.Fatal("a sink whose view unmounted still showed a frame")
	}
}
