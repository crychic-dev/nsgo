package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// VideoCodec identifies a compressed video codec accepted by VideoStream.
type VideoCodec = driver.VideoCodec

const (
	// VideoCodecH264 is H.264 / AVC, framed with Annex-B start codes (0x00000001 or 0x000001).
	VideoCodecH264 = driver.VideoCodecH264
	// VideoCodecHEVC is H.265 / HEVC, framed with Annex-B start codes (0x00000001 or 0x000001).
	VideoCodecHEVC = driver.VideoCodecHEVC
	// VideoCodecVP8 is VP8, raw compressed frames.
	VideoCodecVP8 = driver.VideoCodecVP8
	// VideoCodecVP9 is VP9, raw compressed frames.
	VideoCodecVP9 = driver.VideoCodecVP9
	// VideoCodecAV1 is AV1, raw OBU frames.
	VideoCodecAV1 = driver.VideoCodecAV1
)

// VideoStreamConfig configures the hardware decoder attached to a VideoStream view.
//
// Packet framing expectations for SubmitPacket:
//   - VideoCodecH264 and VideoCodecHEVC: Annex-B byte stream with start codes (0x00000001 or 0x000001).
//   - VideoCodecVP8, VideoCodecVP9, and VideoCodecAV1: raw compressed frame payloads.
type VideoStreamConfig struct {
	Codec  VideoCodec
	Width  int
	Height int
	// CSD holds codec-specific data buffers passed as csd-0, csd-1, ... (for example Annex-B SPS
	// and PPS for H.264, or VPS+SPS+PPS in csd-0 for HEVC).
	CSD [][]byte
}

// Sentinel errors returned by VideoStreamSink operations.
var (
	ErrVideoStreamUnsupported   = driver.ErrVideoStreamUnsupported
	ErrVideoStreamClosed        = driver.ErrVideoStreamClosed
	ErrVideoStreamFlushed       = driver.ErrVideoStreamFlushed
	ErrVideoStreamNotConfigured = driver.ErrVideoStreamNotConfigured
	ErrVideoStreamNotMounted    = driver.ErrVideoStreamNotMounted
)

// SupportsVideoStream reports whether the current platform and runtime support compressed
// hardware video streaming into a VideoStream view. Inside a component's Render, prefer
// cx.Env().SupportsVideoStream() so the view reacts to environment updates.
func SupportsVideoStream() bool {
	if host, ok := driver.VideoStreamHost.(driver.VideoStreamSupporter); ok {
		return host.SupportsVideoStream()
	}
	return false
}

// VideoStream displays compressed video packets decoded directly into a hardware surface
// without pixel readback, driven by a Go player's master clock via VideoStreamSink.
// On platforms where Env.SupportsVideoStream() is false, it renders an empty styled box
// and Configure returns ErrVideoStreamUnsupported.
type VideoStream struct {
	// Sink is the goroutine-safe controller for feeding compressed packets and driving
	// presentation timing. When nil, the view allocates one accessible via Ref.VideoStream().
	Sink           *VideoStreamSink
	ResizeMode     ResizeMode
	ResizeModeFunc func() ResizeMode
	// Class is Tailwind CSS classes, as View's.
	Class     string
	Style     Style
	StyleFunc func() Style
	// OnError receives asynchronous hardware decoder errors on the UI goroutine.
	OnError   func(error)
	OnPress   func(PressEvent)
	OnLayout  func(Bounds)
	Ref       *Ref
	Label     string
	LabelFunc func() string
	TestID    string
}

// Render implements Node.
func (v VideoStream) Render(*Scope) Node { return v }

func (v VideoStream) mountIn(t *Tree, cx *Scope, parent *node) { t.mountVideoStream(cx, parent, v) }

type videoStreamNode struct {
	config, sent driver.VideoStreamConfig
	fresh        bool
	sink         *VideoStreamSink
	onError      func(error)
}

func (t *Tree) mountVideoStream(cx *Scope, parent *node, v VideoStream) {
	n := t.newNode(driver.KindVideoStream, parent, cx)
	t.setClasses(n, v.Class)
	t.bindStyle(cx, n, v.Style, v.StyleFunc)
	t.setRef(n, v.Ref)
	n.setHandlers(handlers{press: v.OnPress, layout: v.OnLayout})
	n.setProps(driver.ViewProps{Label: v.Label, TestID: v.TestID})
	if v.LabelFunc != nil {
		t.bindAccessibilityText(cx, n, &n.ownProps().Label, v.LabelFunc)
	}
	sink := v.Sink
	if sink == nil {
		sink = NewVideoStreamSink()
	}
	vsn := &videoStreamNode{
		config:  driver.VideoStreamConfig{ResizeMode: v.ResizeMode},
		fresh:   true,
		sink:    sink,
		onError: v.OnError,
	}
	n.ownExtra().videoStream = vsn
	sink.attach(t, n.id)
	cx.Cleanup(func() {
		vsn.onError = nil
		sink.detach(t, n.id)
	})
	if f := v.ResizeModeFunc; f != nil {
		cx.renderEffect(func() {
			mode := f()
			if mode != vsn.config.ResizeMode {
				vsn.config.ResizeMode = mode
				vsn.fresh = true
				t.touch(n)
			}
		})
	}
}

func (t *Tree) dispatchVideoStream(n *node, ev driver.Event) bool {
	if ev.Kind != driver.EventError || n.videoStream == nil {
		return false
	}
	if fn := n.videoStream.onError; fn != nil {
		msg := ev.Text
		if msg == "" {
			msg = "video stream error"
		}
		t.within(n.owner, func() { fn(errors.New(msg)) })
	}
	return true
}

// VideoStream returns the VideoStreamSink attached to the VideoStream view r names,
// or nil if r does not refer to a mounted VideoStream.
func (r *Ref) VideoStream() *VideoStreamSink {
	if r == nil || r.n == nil || r.n.deleted || r.n.videoStream == nil {
		return nil
	}
	return r.n.videoStream.sink
}

// VideoStreamSink feeds compressed video packets and presentation timestamps into a
// mounted VideoStream view off-commit. All methods are safe to call from any goroutine.
type VideoStreamSink struct {
	mu         sync.Mutex
	tree       *Tree
	surfaceID  uint32
	viewID     NodeID
	mounted    bool
	configured bool
	closed     bool
	epoch      uint32
}

// NewVideoStreamSink creates a VideoStreamSink to pass as VideoStream.Sink.
func NewVideoStreamSink() *VideoStreamSink {
	return &VideoStreamSink{}
}

func (s *VideoStreamSink) attach(t *Tree, viewID NodeID) {
	s.mu.Lock()
	s.tree = t
	s.surfaceID = t.id
	s.viewID = viewID
	s.mounted = true
	s.closed = false
	s.configured = false
	s.mu.Unlock()
}

func (s *VideoStreamSink) detach(t *Tree, viewID NodeID) {
	s.mu.Lock()
	if s.tree != t || s.viewID != viewID {
		s.mu.Unlock()
		return
	}
	backend := s.backendLocked()
	surfaceID := s.surfaceID
	wasMounted := s.mounted
	s.mounted = false
	s.configured = false
	s.closed = true
	s.tree = nil
	s.mu.Unlock()
	if wasMounted && backend != nil {
		_ = backend.CloseVideoStream(surfaceID, viewID)
	}
}

func (s *VideoStreamSink) backendLocked() driver.VideoStreamBackend {
	if s.tree == nil {
		return nil
	}
	if p, ok := s.tree.platform.(driver.VideoStreamBackend); ok {
		return p
	}
	if p, ok := unwrapPlatform(s.tree.text).(driver.VideoStreamBackend); ok {
		return p
	}
	return nil
}

// Configure opens or reconfigures the platform hardware decoder for cfg.
// Returns ErrVideoStreamUnsupported when the platform or runtime does not support
// compressed video streaming, or a decoder error when the codec/configuration is rejected.
func (s *VideoStreamSink) Configure(ctx context.Context, cfg VideoStreamConfig) error {
	if s == nil {
		return ErrVideoStreamClosed
	}
	if !cfg.Codec.Valid() {
		return fmt.Errorf("nsgo: video stream: unsupported codec %d", cfg.Codec)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("nsgo: video stream: invalid dimensions %dx%d", cfg.Width, cfg.Height)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrVideoStreamClosed
	}
	if !s.mounted {
		s.mu.Unlock()
		if !SupportsVideoStream() {
			return ErrVideoStreamUnsupported
		}
		return ErrVideoStreamNotMounted
	}
	backend := s.backendLocked()
	if backend == nil || !backend.SupportsVideoStream() {
		s.mu.Unlock()
		return ErrVideoStreamUnsupported
	}
	s.epoch++
	epoch := s.epoch
	surfaceID := s.surfaceID
	viewID := s.viewID
	s.configured = false
	s.mu.Unlock()

	var csd [][]byte
	if len(cfg.CSD) > 0 {
		csd = make([][]byte, len(cfg.CSD))
		for i, b := range cfg.CSD {
			csd[i] = slices.Clone(b)
		}
	}
	dcfg := driver.VideoStreamDecoderConfig{
		Codec:  cfg.Codec,
		Width:  cfg.Width,
		Height: cfg.Height,
		CSD:    csd,
	}
	if err := backend.ConfigureVideoStream(ctx, surfaceID, viewID, epoch, dcfg, nil); err != nil {
		return err
	}

	s.mu.Lock()
	if !s.closed && s.mounted && s.epoch == epoch {
		s.configured = true
	}
	s.mu.Unlock()
	return nil
}

// SubmitPacket queues one compressed video packet for decoding with bounded backpressure.
// It blocks when the decoder's in-flight packet window is full until credit returns,
// ctx is cancelled, Flush is called (returning ErrVideoStreamFlushed), or Close is called.
func (s *VideoStreamSink) SubmitPacket(ctx context.Context, data []byte, pts time.Duration, keyframe bool) error {
	if s == nil {
		return ErrVideoStreamClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrVideoStreamClosed
	}
	if !s.configured {
		s.mu.Unlock()
		return ErrVideoStreamNotConfigured
	}
	backend := s.backendLocked()
	surfaceID := s.surfaceID
	viewID := s.viewID
	epoch := s.epoch
	s.mu.Unlock()
	if backend == nil {
		return ErrVideoStreamUnsupported
	}
	return backend.SubmitVideoPacket(ctx, surfaceID, viewID, epoch, data, pts, keyframe)
}

// Present advances the sink's presentation clock to mediaTime. The platform renders
// the latest decoded frame with PTS <= mediaTime and drops superseded older frames.
func (s *VideoStreamSink) Present(mediaTime time.Duration) error {
	if s == nil {
		return ErrVideoStreamClosed
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrVideoStreamClosed
	}
	if !s.configured {
		s.mu.Unlock()
		return ErrVideoStreamNotConfigured
	}
	backend := s.backendLocked()
	surfaceID := s.surfaceID
	viewID := s.viewID
	epoch := s.epoch
	s.mu.Unlock()
	if backend == nil {
		return ErrVideoStreamUnsupported
	}
	return backend.PresentVideoStream(surfaceID, viewID, epoch, mediaTime)
}

// Flush increments the stream epoch, flushes the hardware decoder, and drops queued
// stale input and output buffers for accurate seeking.
func (s *VideoStreamSink) Flush() error {
	if s == nil {
		return ErrVideoStreamClosed
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrVideoStreamClosed
	}
	if !s.configured {
		s.mu.Unlock()
		return nil
	}
	s.epoch++
	epoch := s.epoch
	backend := s.backendLocked()
	surfaceID := s.surfaceID
	viewID := s.viewID
	s.mu.Unlock()
	if backend == nil {
		return ErrVideoStreamUnsupported
	}
	return backend.FlushVideoStream(surfaceID, viewID, epoch)
}

// Close stops and releases the hardware decoder promptly. Subsequent calls are no-ops.
func (s *VideoStreamSink) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	backend := s.backendLocked()
	surfaceID := s.surfaceID
	viewID := s.viewID
	wasMounted := s.mounted
	s.closed = true
	s.configured = false
	s.mu.Unlock()
	if wasMounted && backend != nil {
		return backend.CloseVideoStream(surfaceID, viewID)
	}
	return nil
}
