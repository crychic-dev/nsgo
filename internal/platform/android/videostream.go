package android

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// Wire constants for extVideoStream / msgVideoStreamReport, kept in sync with
// Protocol.java's VS_* constants (checked by TestJavaVideoStreamConstantsMatchGo).
const (
	vsOpConfigure = 1
	vsOpPacket    = 2
	vsOpPresent   = 3
	vsOpFlush     = 4
	vsOpClose     = 5

	vsRepConfigured = 1
	vsRepCredit     = 2
	vsRepError      = 3

	vsPacketKeyframe byte = 1 << 0
	vsDefaultCredits      = 16
)

// writeVideoStreamViewConfig writes an ItemVideoStream payload as NsgoView.apply reads it.
func writeVideoStreamViewConfig(w *writer, c *driver.VideoStreamConfig) {
	if c == nil {
		w.byte(0)
		return
	}
	w.byte(byte(c.ResizeMode))
}

func encodeVideoStreamConfigure(w *writer, surfaceID uint32, viewID driver.NodeID, reqID, epoch uint32, cfg driver.VideoStreamDecoderConfig) {
	w.u32(surfaceID)
	w.u32(uint32(viewID))
	w.byte(vsOpConfigure)
	w.u32(reqID)
	w.u32(epoch)
	w.byte(byte(cfg.Codec))
	w.u32(uint32(cfg.Width))
	w.u32(uint32(cfg.Height))
	w.u32(uint32(len(cfg.CSD)))
	for _, buf := range cfg.CSD {
		w.u32(uint32(len(buf)))
		w.buf = append(w.buf, buf...)
	}
}

func encodeVideoStreamPacketHead(ext byte, surfaceID uint32, viewID driver.NodeID, epoch uint32, pts time.Duration, keyframe bool, dataLen int) []byte {
	// 1(ext) + 4(surface) + 4(view) + 1(op) + 4(epoch) + 8(ptsUs) + 1(flags) + 4(len) = 27 bytes.
	var head [27]byte
	head[0] = ext
	binary.BigEndian.PutUint32(head[1:], surfaceID)
	binary.BigEndian.PutUint32(head[5:], uint32(viewID))
	head[9] = vsOpPacket
	binary.BigEndian.PutUint32(head[10:], epoch)
	binary.BigEndian.PutUint64(head[14:], uint64(pts/time.Microsecond))
	if keyframe {
		head[22] = vsPacketKeyframe
	}
	binary.BigEndian.PutUint32(head[23:], uint32(dataLen))
	return head[:]
}

func encodeVideoStreamPresent(w *writer, surfaceID uint32, viewID driver.NodeID, epoch uint32, mediaTime time.Duration) {
	w.u32(surfaceID)
	w.u32(uint32(viewID))
	w.byte(vsOpPresent)
	w.u32(epoch)
	w.u64(uint64(mediaTime / time.Microsecond))
}

func encodeVideoStreamFlush(w *writer, surfaceID uint32, viewID driver.NodeID, epoch uint32) {
	w.u32(surfaceID)
	w.u32(uint32(viewID))
	w.byte(vsOpFlush)
	w.u32(epoch)
}

func encodeVideoStreamClose(w *writer, surfaceID uint32, viewID driver.NodeID) {
	w.u32(surfaceID)
	w.u32(uint32(viewID))
	w.byte(vsOpClose)
}

type vsKey struct {
	surfaceID uint32
	viewID    driver.NodeID
}

type vsConfigReply struct {
	epoch          uint32
	initialCredits int
	err            string
}

type vsStreamState struct {
	epoch          uint32
	credits        int
	initialCredits int
	closed         bool
	lastErr        error
	notify         chan struct{}
}

func (st *vsStreamState) wakeLocked() {
	if st.notify != nil {
		close(st.notify)
	}
	st.notify = make(chan struct{})
}

// videoStreamManager coordinates compressed video stream sessions over the Android pipe,
// enforcing bounded credit-based backpressure and epoch fencing across seeks.
type videoStreamManager struct {
	supported  func() bool
	send       func(body func(*writer)) error
	sendPacket func(head, body []byte) error
	onError    func(surfaceID uint32, viewID driver.NodeID, msg string)
	extKind    byte

	mu      sync.Mutex
	closed  bool
	nextReq uint32
	streams map[vsKey]*vsStreamState
	waiting map[uint32]chan vsConfigReply
}

func (m *videoStreamManager) init(
	extKind byte,
	supported func() bool,
	send func(body func(*writer)) error,
	sendPacket func(head, body []byte) error,
	onError func(surfaceID uint32, viewID driver.NodeID, msg string),
) {
	m.mu.Lock()
	m.extKind = extKind
	m.supported = supported
	m.send = send
	m.sendPacket = sendPacket
	m.onError = onError
	m.mu.Unlock()
}

func (m *videoStreamManager) isSupported() bool {
	m.mu.Lock()
	fn := m.supported
	closed := m.closed
	m.mu.Unlock()
	return !closed && fn != nil && fn()
}

func (m *videoStreamManager) configure(ctx context.Context, surfaceID uint32, viewID driver.NodeID, epoch uint32, cfg driver.VideoStreamDecoderConfig) error {
	if !m.isSupported() {
		return driver.ErrVideoStreamUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ch := make(chan vsConfigReply, 1)
	m.mu.Lock()
	if m.closed || m.send == nil {
		m.mu.Unlock()
		return driver.ErrVideoStreamClosed
	}
	m.nextReq++
	reqID := m.nextReq
	if m.waiting == nil {
		m.waiting = map[uint32]chan vsConfigReply{}
	}
	m.waiting[reqID] = ch
	send := m.send
	m.mu.Unlock()

	if err := send(func(w *writer) {
		encodeVideoStreamConfigure(w, surfaceID, viewID, reqID, epoch, cfg)
	}); err != nil {
		m.mu.Lock()
		delete(m.waiting, reqID)
		m.mu.Unlock()
		return err
	}

	select {
	case rep := <-ch:
		if rep.err != "" {
			return errors.New("nsgo: video stream: " + rep.err)
		}
		credits := rep.initialCredits
		if credits <= 0 {
			credits = vsDefaultCredits
		}
		key := vsKey{surfaceID: surfaceID, viewID: viewID}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return driver.ErrVideoStreamClosed
		}
		if m.streams == nil {
			m.streams = map[vsKey]*vsStreamState{}
		}
		if prev := m.streams[key]; prev != nil {
			prev.closed = true
			prev.wakeLocked()
		}
		m.streams[key] = &vsStreamState{
			epoch:          epoch,
			credits:        credits,
			initialCredits: credits,
			notify:         make(chan struct{}),
		}
		m.mu.Unlock()
		return nil
	case <-ctx.Done():
		m.mu.Lock()
		delete(m.waiting, reqID)
		m.mu.Unlock()
		return ctx.Err()
	}
}

func (m *videoStreamManager) submitPacket(ctx context.Context, surfaceID uint32, viewID driver.NodeID, epoch uint32, data []byte, pts time.Duration, keyframe bool) error {
	if !m.isSupported() {
		return driver.ErrVideoStreamUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := vsKey{surfaceID: surfaceID, viewID: viewID}
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return driver.ErrVideoStreamClosed
		}
		st := m.streams[key]
		if st == nil || st.closed {
			m.mu.Unlock()
			return driver.ErrVideoStreamClosed
		}
		if st.epoch != epoch {
			m.mu.Unlock()
			return driver.ErrVideoStreamFlushed
		}
		if st.lastErr != nil {
			err := st.lastErr
			m.mu.Unlock()
			return err
		}
		if st.credits > 0 {
			st.credits--
			sendPacket := m.sendPacket
			extKind := m.extKind
			m.mu.Unlock()
			if sendPacket == nil {
				return driver.ErrVideoStreamClosed
			}
			head := encodeVideoStreamPacketHead(extKind, surfaceID, viewID, epoch, pts, keyframe, len(data))
			return sendPacket(head, data)
		}
		waitCh := st.notify
		m.mu.Unlock()

		select {
		case <-waitCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (m *videoStreamManager) present(surfaceID uint32, viewID driver.NodeID, epoch uint32, mediaTime time.Duration) error {
	if !m.isSupported() {
		return driver.ErrVideoStreamUnsupported
	}
	m.mu.Lock()
	send := m.send
	closed := m.closed
	m.mu.Unlock()
	if closed || send == nil {
		return driver.ErrVideoStreamClosed
	}
	return send(func(w *writer) {
		encodeVideoStreamPresent(w, surfaceID, viewID, epoch, mediaTime)
	})
}

func (m *videoStreamManager) flush(surfaceID uint32, viewID driver.NodeID, epoch uint32) error {
	if !m.isSupported() {
		return driver.ErrVideoStreamUnsupported
	}
	key := vsKey{surfaceID: surfaceID, viewID: viewID}
	m.mu.Lock()
	if m.closed || m.send == nil {
		m.mu.Unlock()
		return driver.ErrVideoStreamClosed
	}
	if st := m.streams[key]; st != nil && !st.closed {
		st.epoch = epoch
		st.credits = st.initialCredits
		st.lastErr = nil
		st.wakeLocked()
	}
	send := m.send
	m.mu.Unlock()
	return send(func(w *writer) {
		encodeVideoStreamFlush(w, surfaceID, viewID, epoch)
	})
}

func (m *videoStreamManager) closeStream(surfaceID uint32, viewID driver.NodeID) error {
	key := vsKey{surfaceID: surfaceID, viewID: viewID}
	m.mu.Lock()
	if st := m.streams[key]; st != nil {
		st.closed = true
		st.wakeLocked()
		delete(m.streams, key)
	}
	send := m.send
	closed := m.closed
	fn := m.supported
	m.mu.Unlock()
	if closed || send == nil || fn == nil || !fn() {
		return nil
	}
	return send(func(w *writer) {
		encodeVideoStreamClose(w, surfaceID, viewID)
	})
}

func (m *videoStreamManager) handleReport(r *reader) {
	if len(r.buf) < 9 {
		return
	}
	surfaceID := r.u32()
	viewID := driver.NodeID(r.u32())
	kind := r.byte()
	key := vsKey{surfaceID: surfaceID, viewID: viewID}

	switch kind {
	case vsRepConfigured:
		if len(r.buf) < 12 {
			return
		}
		reqID := r.u32()
		epoch := r.u32()
		credits := int(r.u32())
		errMsg := r.str()
		m.mu.Lock()
		ch := m.waiting[reqID]
		delete(m.waiting, reqID)
		m.mu.Unlock()
		if ch != nil {
			ch <- vsConfigReply{epoch: epoch, initialCredits: credits, err: errMsg}
		}
	case vsRepCredit:
		if len(r.buf) < 8 {
			return
		}
		epoch := r.u32()
		count := int(r.u32())
		if count <= 0 {
			return
		}
		m.mu.Lock()
		if st := m.streams[key]; st != nil && !st.closed && st.epoch == epoch {
			st.credits = min(st.credits+count, st.initialCredits)
			st.wakeLocked()
		}
		m.mu.Unlock()
	case vsRepError:
		if len(r.buf) < 4 {
			return
		}
		epoch := r.u32()
		errMsg := r.str()
		if errMsg == "" {
			errMsg = fmt.Sprintf("decoder error (epoch %d)", epoch)
		}
		m.mu.Lock()
		if st := m.streams[key]; st != nil && !st.closed && (epoch == 0 || st.epoch == epoch) {
			st.lastErr = errors.New("nsgo: video stream: " + errMsg)
			st.wakeLocked()
		}
		onErr := m.onError
		m.mu.Unlock()
		if onErr != nil {
			onErr(surfaceID, viewID, errMsg)
		}
	}
}

func (m *videoStreamManager) closeAll() {
	m.mu.Lock()
	m.closed = true
	for id, ch := range m.waiting {
		ch <- vsConfigReply{err: "Android runtime disconnected"}
		delete(m.waiting, id)
	}
	for key, st := range m.streams {
		st.closed = true
		st.wakeLocked()
		delete(m.streams, key)
	}
	m.mu.Unlock()
}
