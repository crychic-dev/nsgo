package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

type fakeVideoStreamBackend struct {
	mu          sync.Mutex
	supported   bool
	configErr   error
	configured  []driver.VideoStreamDecoderConfig
	configEpoch []uint32
	packets     []fakeVideoPacket
	presents    []time.Duration
	flushes     []uint32
	closed      int
}

type fakeVideoPacket struct {
	epoch    uint32
	data     []byte
	pts      time.Duration
	keyframe bool
}

func (f *fakeVideoStreamBackend) SupportsVideoStream() bool { return f.supported }

func (f *fakeVideoStreamBackend) ConfigureVideoStream(_ context.Context, _ uint32, _ driver.NodeID, epoch uint32, cfg driver.VideoStreamDecoderConfig, _ func(error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configErr != nil {
		return f.configErr
	}
	f.configured = append(f.configured, cfg)
	f.configEpoch = append(f.configEpoch, epoch)
	return nil
}

func (f *fakeVideoStreamBackend) SubmitVideoPacket(_ context.Context, _ uint32, _ driver.NodeID, epoch uint32, data []byte, pts time.Duration, keyframe bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.packets = append(f.packets, fakeVideoPacket{epoch: epoch, data: append([]byte(nil), data...), pts: pts, keyframe: keyframe})
	return nil
}

func (f *fakeVideoStreamBackend) PresentVideoStream(_ uint32, _ driver.NodeID, _ uint32, mediaTime time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presents = append(f.presents, mediaTime)
	return nil
}

func (f *fakeVideoStreamBackend) FlushVideoStream(_ uint32, _ driver.NodeID, epoch uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flushes = append(f.flushes, epoch)
	return nil
}

func (f *fakeVideoStreamBackend) CloseVideoStream(_ uint32, _ driver.NodeID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func TestVideoStreamUnsupportedPlatform(t *testing.T) {
	prev := driver.VideoStreamHost
	t.Cleanup(func() { driver.VideoStreamHost = prev })
	driver.VideoStreamHost = nil

	if SupportsVideoStream() {
		t.Fatal("SupportsVideoStream() = true with nil host, want false")
	}

	sink := NewVideoStreamSink()
	var envSupported bool
	h := newHost(t, Size{Width: 320, Height: 240}, func(cx *Scope) Node {
		envSupported = cx.Env().SupportsVideoStream()
		return VideoStream{Sink: sink, ResizeMode: Contain}
	})
	_ = h.commit()

	if envSupported {
		t.Fatal("Env.SupportsVideoStream() = true on unsupported platform, want false")
	}
	err := sink.Configure(context.Background(), VideoStreamConfig{Codec: VideoCodecH264, Width: 1280, Height: 720})
	if !errors.Is(err, ErrVideoStreamUnsupported) {
		t.Fatalf("Configure() = %v, want ErrVideoStreamUnsupported", err)
	}
}

func TestVideoStreamLifecycleAndEpochFlush(t *testing.T) {
	backend := &fakeVideoStreamBackend{supported: true}
	prev := driver.VideoStreamHost
	t.Cleanup(func() { driver.VideoStreamHost = prev })
	driver.VideoStreamHost = backend

	if !SupportsVideoStream() {
		t.Fatal("SupportsVideoStream() = false with supported host, want true")
	}

	var ref Ref
	var mode *Signal[ResizeMode]
	var gotErr error
	var envSupported bool
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		mode = NewSignal(cx, Contain)
		return VideoStream{
			Ref:            &ref,
			ResizeModeFunc: mode.Get,
			OnError:        func(err error) { gotErr = err },
		}
	})
	h.tree.SetPlatform(backend)
	h.tree.SetEnvironment(driver.Environment{VideoStream: true})
	envSupported = h.tree.root.Env().SupportsVideoStream()
	b := h.commit()
	if !envSupported {
		t.Fatal("Env.SupportsVideoStream() = false, want true")
	}

	var sawCreate, sawItem bool
	var viewID driver.NodeID
	for _, it := range b.Items {
		if it.Kind == driver.ItemCreate && it.View == driver.KindVideoStream {
			sawCreate = true
			viewID = it.ID
		}
		if it.Kind == driver.ItemVideoStream && it.VideoStream().ResizeMode == Contain {
			sawItem = true
		}
	}
	if !sawCreate || !sawItem {
		t.Fatalf("mount batch missing KindVideoStream (%v) or ItemVideoStream (%v)", sawCreate, sawItem)
	}

	// Reactive ResizeModeFunc emits updated ItemVideoStream.
	mode.Set(Cover)
	b2 := h.commit()
	var sawCover bool
	for _, it := range b2.Items {
		if it.Kind == driver.ItemVideoStream && it.VideoStream().ResizeMode == Cover {
			sawCover = true
		}
	}
	if !sawCover {
		t.Fatal("updating ResizeModeFunc did not emit ItemVideoStream with Cover")
	}

	sink := ref.VideoStream()
	if sink == nil {
		t.Fatal("Ref.VideoStream() = nil, want sink")
	}
	if err := sink.SubmitPacket(context.Background(), []byte{0, 0, 0, 1}, 0, true); !errors.Is(err, ErrVideoStreamNotConfigured) {
		t.Fatalf("SubmitPacket before Configure = %v, want ErrVideoStreamNotConfigured", err)
	}

	cfg := VideoStreamConfig{
		Codec:  VideoCodecH264,
		Width:  1920,
		Height: 1080,
		CSD:    [][]byte{{0, 0, 0, 1, 0x67}, {0, 0, 0, 1, 0x68}},
	}
	if err := sink.Configure(context.Background(), cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if err := sink.SubmitPacket(context.Background(), []byte{0, 0, 0, 1, 0x65}, 33*time.Millisecond, true); err != nil {
		t.Fatalf("SubmitPacket: %v", err)
	}
	if err := sink.Present(33 * time.Millisecond); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := sink.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := sink.SubmitPacket(context.Background(), []byte{0, 0, 0, 1, 0x65}, 10*time.Second, true); err != nil {
		t.Fatalf("SubmitPacket after Flush: %v", err)
	}

	backend.mu.Lock()
	if len(backend.packets) != 2 || backend.packets[0].epoch != 1 || backend.packets[1].epoch != 2 {
		t.Fatalf("packet epochs = %+v, want [1, 2]", backend.packets)
	}
	if len(backend.flushes) != 1 || backend.flushes[0] != 2 {
		t.Fatalf("flushes = %v, want [2]", backend.flushes)
	}
	if len(backend.presents) != 1 || backend.presents[0] != 33*time.Millisecond {
		t.Fatalf("presents = %v, want [33ms]", backend.presents)
	}
	backend.mu.Unlock()

	// Async error event routes to OnError.
	h.tree.Dispatch(driver.Event{Kind: driver.EventError, ID: viewID, Text: "decoder reset"})
	if gotErr == nil || gotErr.Error() != "decoder reset" {
		t.Fatalf("OnError = %v, want %q", gotErr, "decoder reset")
	}

	// Unmounting closes the backend decoder promptly.
	h.tree.root.Dispose()
	backend.mu.Lock()
	closed := backend.closed
	backend.mu.Unlock()
	if closed != 1 {
		t.Fatalf("CloseVideoStream calls = %d, want 1", closed)
	}
	if err := sink.SubmitPacket(context.Background(), []byte{1}, 0, true); !errors.Is(err, ErrVideoStreamClosed) {
		t.Fatalf("SubmitPacket after Dispose = %v, want ErrVideoStreamClosed", err)
	}
}
