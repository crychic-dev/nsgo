package core

import (
	"sync"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// DMABufFrame is a decoded picture in DMA-BUF memory, which a FrameView
// shows without copying it.
type DMABufFrame = driver.DMABufFrame

// DMABufFramePlane is one plane of a DMABufFrame.
type DMABufFramePlane = driver.DMABufFramePlane

// YUVMatrix names the matrix a YUV picture's samples were encoded with.
type YUVMatrix = driver.YUVMatrix

const (
	// YUVMatrixBT709 is ITU-R BT.709, which HD video uses.
	YUVMatrixBT709 = driver.YUVMatrixBT709
	// YUVMatrixBT601 is ITU-R BT.601, which SD video uses.
	YUVMatrixBT601 = driver.YUVMatrixBT601
)

// SupportsDMABufFrames reports whether FrameView shows DMA-BUF frames on
// this platform: Linux with GTK 4.16 or later.
func SupportsDMABufFrames() bool {
	return driver.FrameHost != nil && driver.FrameHost.SupportsDMABufFrames()
}

// FrameView shows the decoded frames its FrameSink pushes, fitted into
// its box by ResizeMode. Frames reach the platform off-commit, so a video
// shows each one without a commit. Where SupportsDMABufFrames is false it
// is an empty styled box.
type FrameView struct {
	// Sink pushes the frames; nil shows none.
	Sink       *FrameSink
	ResizeMode ResizeMode
	// Class is Tailwind CSS classes, as View's.
	Class     string
	Style     Style
	StyleFunc func() Style
	OnPress   func(PressEvent)
	OnLayout  func(Bounds)
	Ref       *Ref
	Label     string
	TestID    string
}

// Render implements Node.
func (v FrameView) Render(*Scope) Node { return v }

func (v FrameView) mountIn(t *Tree, cx *Scope, parent *node) { t.mountFrameView(cx, parent, v) }

func (t *Tree) mountFrameView(cx *Scope, parent *node, v FrameView) {
	enableService(t, driver.ImageEnabler.EnableImages)
	n := t.newNode(driver.KindImage, parent, cx)
	t.setClasses(n, v.Class)
	t.bindStyle(cx, n, v.Style, v.StyleFunc)
	t.setRef(n, v.Ref)
	n.setHandlers(handlers{press: v.OnPress, layout: v.OnLayout})
	n.setProps(driver.ViewProps{Role: RoleImage, Label: v.Label, TestID: v.TestID})
	n.ownExtra().image = &imageNode{config: driver.ImageConfig{ResizeMode: v.ResizeMode}}
	if v.Sink != nil {
		v.Sink.attach(t, n.id)
		cx.Cleanup(func() { v.Sink.detach(t, n.id) })
	}
}

// FrameSink pushes decoded frames into the FrameView it is mounted in.
// Any goroutine may call its methods.
type FrameSink struct {
	mu     sync.Mutex
	tree   *Tree
	viewID NodeID
}

// NewFrameSink returns a sink for a FrameView.
func NewFrameSink() *FrameSink { return &FrameSink{} }

func (s *FrameSink) attach(t *Tree, viewID NodeID) {
	s.mu.Lock()
	s.tree, s.viewID = t, viewID
	s.mu.Unlock()
}

func (s *FrameSink) detach(t *Tree, viewID NodeID) {
	s.mu.Lock()
	if s.tree != t || s.viewID != viewID {
		s.mu.Unlock()
		return
	}
	backend, surfaceID := s.backendLocked()
	s.tree, s.viewID = nil, 0
	s.mu.Unlock()
	if backend != nil {
		backend.ClearFrame(surfaceID, viewID)
	}
}

func (s *FrameSink) backendLocked() (driver.FrameBackend, uint32) {
	if s.tree == nil {
		return nil, 0
	}
	p, ok := s.tree.platform.(driver.FrameBackend)
	if !ok {
		p, ok = unwrapPlatform(s.tree.text).(driver.FrameBackend)
	}
	if !ok || !p.SupportsDMABufFrames() {
		return nil, 0
	}
	return p, s.tree.id
}

// Show shows f in the view, which owns f from then and calls f.Release
// once it no longer reads it. While the sink is not mounted, or where
// SupportsDMABufFrames is false, it releases f at once and reports false.
func (s *FrameSink) Show(f *DMABufFrame) bool {
	if f == nil {
		return false
	}
	s.mu.Lock()
	backend, surfaceID := s.backendLocked()
	viewID := s.viewID
	s.mu.Unlock()
	if backend == nil {
		if f.Release != nil {
			f.Release()
		}
		return false
	}
	backend.ShowFrame(surfaceID, viewID, f)
	return true
}

// Clear takes the frame shown away.
func (s *FrameSink) Clear() {
	s.mu.Lock()
	backend, surfaceID := s.backendLocked()
	viewID := s.viewID
	s.mu.Unlock()
	if backend != nil {
		backend.ClearFrame(surfaceID, viewID)
	}
}
