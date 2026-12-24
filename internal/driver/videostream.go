package driver

import (
	"context"
	"errors"
	"time"
)

// VideoCodec identifies a compressed video codec accepted by a KindVideoStream view.
type VideoCodec uint8

const (
	// VideoCodecH264 is H.264 / AVC (video/avc), framed with Annex-B start codes.
	VideoCodecH264 VideoCodec = 1
	// VideoCodecHEVC is H.265 / HEVC (video/hevc), framed with Annex-B start codes.
	VideoCodecHEVC VideoCodec = 2
	// VideoCodecVP8 is VP8 (video/x-vnd.on2.vp8), raw frames.
	VideoCodecVP8 VideoCodec = 3
	// VideoCodecVP9 is VP9 (video/x-vnd.on2.vp9), raw frames.
	VideoCodecVP9 VideoCodec = 4
	// VideoCodecAV1 is AV1 (video/av01), raw OBU frames.
	VideoCodecAV1 VideoCodec = 5
)

// Valid reports whether c is a recognized compressed video codec.
func (c VideoCodec) Valid() bool {
	return c >= VideoCodecH264 && c <= VideoCodecAV1
}

// String names c for logs and diagnostics.
func (c VideoCodec) String() string {
	switch c {
	case VideoCodecH264:
		return "h264"
	case VideoCodecHEVC:
		return "hevc"
	case VideoCodecVP8:
		return "vp8"
	case VideoCodecVP9:
		return "vp9"
	case VideoCodecAV1:
		return "av1"
	default:
		return "unknown"
	}
}

// MIME returns the Android MediaFormat MIME type for c, or "" when unknown.
func (c VideoCodec) MIME() string {
	switch c {
	case VideoCodecH264:
		return "video/avc"
	case VideoCodecHEVC:
		return "video/hevc"
	case VideoCodecVP8:
		return "video/x-vnd.on2.vp8"
	case VideoCodecVP9:
		return "video/x-vnd.on2.vp9"
	case VideoCodecAV1:
		return "video/av01"
	default:
		return ""
	}
}

// VideoStreamConfig configures a KindVideoStream view's display geometry (ItemVideoStream).
type VideoStreamConfig struct {
	ResizeMode ResizeMode
}

// VideoStreamDecoderConfig configures the platform hardware decoder attached to a KindVideoStream view.
type VideoStreamDecoderConfig struct {
	Codec  VideoCodec
	Width  int
	Height int
	// CSD holds codec-specific data buffers (csd-0, csd-1, ...) such as Annex-B SPS/PPS for H.264
	// or VPS+SPS+PPS in csd-0 for HEVC.
	CSD [][]byte
}

// Sentinel errors returned by VideoStreamSink operations.
var (
	ErrVideoStreamUnsupported   = errors.New("nsgo: video stream is not supported on this platform")
	ErrVideoStreamClosed        = errors.New("nsgo: video stream is closed")
	ErrVideoStreamFlushed       = errors.New("nsgo: video stream was flushed")
	ErrVideoStreamNotConfigured = errors.New("nsgo: video stream is not configured")
	ErrVideoStreamNotMounted    = errors.New("nsgo: video stream view is not mounted")
)

// VideoStreamSupporter is implemented by backends that report process-wide compressed video stream support.
type VideoStreamSupporter interface {
	SupportsVideoStream() bool
}

// VideoStreamHost is set by backends that implement VideoStreamSupporter so core.SupportsVideoStream
// can report capability outside a Scope without linking the backend unconditionally.
var VideoStreamHost any

// VideoStreamBackend is implemented by platform surfaces that decode compressed video packets
// directly into a KindVideoStream view off-commit.
type VideoStreamBackend interface {
	SupportsVideoStream() bool
	ConfigureVideoStream(ctx context.Context, surfaceID uint32, viewID NodeID, epoch uint32, cfg VideoStreamDecoderConfig, onError func(error)) error
	SubmitVideoPacket(ctx context.Context, surfaceID uint32, viewID NodeID, epoch uint32, data []byte, pts time.Duration, keyframe bool) error
	PresentVideoStream(surfaceID uint32, viewID NodeID, epoch uint32, mediaTime time.Duration) error
	FlushVideoStream(surfaceID uint32, viewID NodeID, epoch uint32) error
	CloseVideoStream(surfaceID uint32, viewID NodeID) error
}
