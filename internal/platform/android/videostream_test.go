package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/testhost"
)

func TestJavaVideoStreamConstantsMatchGo(t *testing.T) {
	testhost.RequireSource(t)
	javaSrc, err := os.ReadFile(filepath.Join("java", "dev", "oneo", "nsgo", "Protocol.java"))
	if err != nil {
		t.Fatal(err)
	}
	java := string(javaSrc)
	check := func(name string, want int) {
		t.Helper()
		re := regexp.MustCompile(`static final int ` + name + ` = (\d+);`)
		m := re.FindStringSubmatch(java)
		if m == nil {
			t.Fatalf("Protocol.java missing %s", name)
		}
		got, err := strconv.Atoi(m[1])
		if err != nil || got != want {
			t.Errorf("Protocol.java %s = %q, want %d", name, m[1], want)
		}
	}
	check("VS_OP_CONFIGURE", vsOpConfigure)
	check("VS_OP_PACKET", vsOpPacket)
	check("VS_OP_PRESENT", vsOpPresent)
	check("VS_OP_FLUSH", vsOpFlush)
	check("VS_OP_CLOSE", vsOpClose)
	check("VS_REP_CONFIGURED", vsRepConfigured)
	check("VS_REP_CREDIT", vsRepCredit)
	check("VS_REP_ERROR", vsRepError)
	check("VS_PACKET_KEYFRAME", int(vsPacketKeyframe))
	check("VS_CODEC_H264", int(driver.VideoCodecH264))
	check("VS_CODEC_HEVC", int(driver.VideoCodecHEVC))
	check("VS_CODEC_VP8", int(driver.VideoCodecVP8))
	check("VS_CODEC_VP9", int(driver.VideoCodecVP9))
	check("VS_CODEC_AV1", int(driver.VideoCodecAV1))
	check("KIND_VIDEO_STREAM", int(driver.KindVideoStream))
	check("ITEM_VIDEO_STREAM", int(driver.ItemVideoStream))
}

func TestVideoStreamWireEncoding(t *testing.T) {
	var w writer
	encodeVideoStreamConfigure(&w, 7, 42, 3, 1, driver.VideoStreamDecoderConfig{
		Codec:  driver.VideoCodecHEVC,
		Width:  3840,
		Height: 2160,
		CSD:    [][]byte{{0, 0, 0, 1, 0x40}, {0, 0, 0, 1, 0x42}},
	})
	r := reader{buf: w.buf}
	if got := r.u32(); got != 7 {
		t.Fatalf("surfaceID = %d, want 7", got)
	}
	if got := r.u32(); got != 42 {
		t.Fatalf("viewID = %d, want 42", got)
	}
	if got := r.byte(); got != vsOpConfigure {
		t.Fatalf("op = %d, want %d", got, vsOpConfigure)
	}
	if got := r.u32(); got != 3 {
		t.Fatalf("reqID = %d, want 3", got)
	}
	if got := r.u32(); got != 1 {
		t.Fatalf("epoch = %d, want 1", got)
	}
	if got := driver.VideoCodec(r.byte()); got != driver.VideoCodecHEVC {
		t.Fatalf("codec = %v, want hevc", got)
	}
	if gotW, gotH := r.u32(), r.u32(); gotW != 3840 || gotH != 2160 {
		t.Fatalf("size = %dx%d, want 3840x2160", gotW, gotH)
	}
	if n := r.u32(); n != 2 {
		t.Fatalf("csd count = %d, want 2", n)
	}
	l0 := r.u32()
	c0 := r.buf[:l0]
	r.buf = r.buf[l0:]
	l1 := r.u32()
	c1 := r.buf[:l1]
	r.buf = r.buf[l1:]
	if !bytes.Equal(c0, []byte{0, 0, 0, 1, 0x40}) || !bytes.Equal(c1, []byte{0, 0, 0, 1, 0x42}) || len(r.buf) != 0 {
		t.Fatalf("decoded CSD mismatch: %x, %x, rem=%d", c0, c1, len(r.buf))
	}

	head := encodeVideoStreamPacketHead(33, 7, 42, 5, 1234*time.Microsecond, true, 99)
	if len(head) != 27 || head[0] != 33 || head[9] != vsOpPacket || head[22] != vsPacketKeyframe {
		t.Fatalf("packet head malformed: %x", head)
	}
	if got := binary.BigEndian.Uint32(head[10:]); got != 5 {
		t.Fatalf("packet epoch = %d, want 5", got)
	}
	if got := binary.BigEndian.Uint64(head[14:]); got != 1234 {
		t.Fatalf("packet ptsUs = %d, want 1234", got)
	}
	if got := binary.BigEndian.Uint32(head[23:]); got != 99 {
		t.Fatalf("packet len = %d, want 99", got)
	}
}

func TestVideoStreamUnsupportedRuntime(t *testing.T) {
	var m videoStreamManager
	m.init(33, func() bool { return false }, nil, nil, nil)
	err := m.configure(context.Background(), 0, 1, 1, driver.VideoStreamDecoderConfig{Codec: driver.VideoCodecH264, Width: 640, Height: 360})
	if !errors.Is(err, driver.ErrVideoStreamUnsupported) {
		t.Fatalf("configure = %v, want ErrVideoStreamUnsupported", err)
	}
	err = m.submitPacket(context.Background(), 0, 1, 1, []byte{1}, 0, true)
	if !errors.Is(err, driver.ErrVideoStreamUnsupported) {
		t.Fatalf("submitPacket = %v, want ErrVideoStreamUnsupported", err)
	}
}

func TestVideoStreamBackpressureFlushAndBulkPacket(t *testing.T) {
	var m videoStreamManager
	var mu sync.Mutex
	var packets [][]byte
	var bulk bulkWriter
	var bulkChunks [][]byte
	var asyncErr string

	m.init(
		33,
		func() bool { return true },
		func(body func(*writer)) error {
			var w writer
			body(&w)
			r := reader{buf: w.buf}
			surfID := r.u32()
			viewID := r.u32()
			op := r.byte()
			if op == vsOpConfigure {
				reqID := r.u32()
				epoch := r.u32()
				// Reply with a 2-packet credit window so backpressure triggers immediately.
				go func() {
					var rep writer
					rep.u32(surfID)
					rep.u32(viewID)
					rep.byte(vsRepConfigured)
					rep.u32(reqID)
					rep.u32(epoch)
					rep.u32(2)
					rep.str("")
					m.handleReport(&reader{buf: rep.buf})
				}()
			}
			return nil
		},
		func(head, body []byte) error {
			mu.Lock()
			defer mu.Unlock()
			if len(head)+len(body) > bulkChunk {
				return bulk.write(31, head, body, func(part []byte) error {
					bulkChunks = append(bulkChunks, bytes.Clone(part))
					return nil
				})
			}
			packets = append(packets, append(bytes.Clone(head), body...))
			return nil
		},
		func(_ uint32, _ driver.NodeID, msg string) {
			mu.Lock()
			asyncErr = msg
			mu.Unlock()
		},
	)

	cfg := driver.VideoStreamDecoderConfig{Codec: driver.VideoCodecH264, Width: 1280, Height: 720}
	if err := m.configure(context.Background(), 0, 10, 1, cfg); err != nil {
		t.Fatalf("configure: %v", err)
	}

	// Send 2 packets (exhausting the 2-credit window), including one > bulkChunk.
	bigFrame := bytes.Repeat([]byte{0xab}, bulkChunk+128)
	if err := m.submitPacket(context.Background(), 0, 10, 1, bigFrame, 0, true); err != nil {
		t.Fatalf("submitPacket 1 (bulk): %v", err)
	}
	if err := m.submitPacket(context.Background(), 0, 10, 1, []byte{0, 0, 0, 1, 0x41}, 33*time.Millisecond, false); err != nil {
		t.Fatalf("submitPacket 2: %v", err)
	}

	// Verify the large packet fragmented over bulkWriter and reassembles cleanly as msgExtended (31).
	mu.Lock()
	chunks := bulkChunks
	mu.Unlock()
	if len(chunks) < 2 {
		t.Fatalf("bulkChunks = %d, want >= 2", len(chunks))
	}
	br := bulkReader{accept: func(kind byte) bool { return kind == 31 }}
	var reassembled []byte
	for _, c := range chunks {
		kind, data, err := br.add(c)
		if err != nil {
			t.Fatalf("bulkReader.add: %v", err)
		}
		if data != nil {
			if kind != 31 {
				t.Fatalf("reassembled kind = %d, want 31", kind)
			}
			reassembled = data
		}
	}
	if len(reassembled) != 27+len(bigFrame) || !bytes.Equal(reassembled[27:], bigFrame) {
		t.Fatalf("reassembled payload length = %d, want %d", len(reassembled), 27+len(bigFrame))
	}

	// 3rd packet must block when credits == 0, then unblock when a matching-epoch credit arrives.
	blockedDone := make(chan error, 1)
	go func() {
		blockedDone <- m.submitPacket(context.Background(), 0, 10, 1, []byte{1, 2, 3}, 66*time.Millisecond, false)
	}()
	select {
	case err := <-blockedDone:
		t.Fatalf("submitPacket 3 returned early without credit: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	// Stale-epoch credit must be ignored.
	var staleCredit writer
	staleCredit.u32(0)
	staleCredit.u32(10)
	staleCredit.byte(vsRepCredit)
	staleCredit.u32(99)
	staleCredit.u32(1)
	m.handleReport(&reader{buf: staleCredit.buf})
	select {
	case err := <-blockedDone:
		t.Fatalf("submitPacket 3 unblocked on stale epoch credit: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	// Valid epoch-1 credit unblocks packet 3.
	var okCredit writer
	okCredit.u32(0)
	okCredit.u32(10)
	okCredit.byte(vsRepCredit)
	okCredit.u32(1)
	okCredit.u32(1)
	m.handleReport(&reader{buf: okCredit.buf})
	select {
	case err := <-blockedDone:
		if err != nil {
			t.Fatalf("submitPacket 3 failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("submitPacket 3 did not unblock after credit")
	}

	// 4th packet blocks (credits == 0 again); Flush to epoch 2 unblocks it with ErrVideoStreamFlushed.
	flushDone := make(chan error, 1)
	go func() {
		flushDone <- m.submitPacket(context.Background(), 0, 10, 1, []byte{4, 5}, 100*time.Millisecond, false)
	}()
	time.Sleep(20 * time.Millisecond)
	if err := m.flush(0, 10, 2); err != nil {
		t.Fatalf("flush: %v", err)
	}
	select {
	case err := <-flushDone:
		if !errors.Is(err, driver.ErrVideoStreamFlushed) {
			t.Fatalf("blocked submitPacket on flush = %v, want ErrVideoStreamFlushed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked submitPacket did not wake on flush")
	}

	// Async error report surfaces via callback and fails subsequent SubmitPacket.
	var errRep writer
	errRep.u32(0)
	errRep.u32(10)
	errRep.byte(vsRepError)
	errRep.u32(2)
	errRep.str("codec crashed")
	m.handleReport(&reader{buf: errRep.buf})
	mu.Lock()
	gotErr := asyncErr
	mu.Unlock()
	if gotErr != "codec crashed" {
		t.Fatalf("asyncErr = %q, want %q", gotErr, "codec crashed")
	}
	if err := m.submitPacket(context.Background(), 0, 10, 2, []byte{9}, 0, true); err == nil {
		t.Fatal("submitPacket after async error = nil, want error")
	}

	if err := m.closeStream(0, 10); err != nil {
		t.Fatalf("closeStream: %v", err)
	}
}
