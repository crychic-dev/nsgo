//go:build android || nsgoandroidhost

package android

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// SupportsVideoStream reports whether the connected Android runtime negotiated featVideoStream.
func (s *surface) SupportsVideoStream() bool {
	return s != nil && s.protocolFeatures.Load()&featVideoStream != 0
}

func (s *surface) ConfigureVideoStream(ctx context.Context, surfaceID uint32, viewID driver.NodeID, epoch uint32, cfg driver.VideoStreamDecoderConfig, _ func(error)) error {
	return s.videoStreams.configure(ctx, surfaceID, viewID, epoch, cfg)
}

func (s *surface) SubmitVideoPacket(ctx context.Context, surfaceID uint32, viewID driver.NodeID, epoch uint32, data []byte, pts time.Duration, keyframe bool) error {
	return s.videoStreams.submitPacket(ctx, surfaceID, viewID, epoch, data, pts, keyframe)
}

func (s *surface) PresentVideoStream(surfaceID uint32, viewID driver.NodeID, epoch uint32, mediaTime time.Duration) error {
	return s.videoStreams.present(surfaceID, viewID, epoch, mediaTime)
}

func (s *surface) FlushVideoStream(surfaceID uint32, viewID driver.NodeID, epoch uint32) error {
	return s.videoStreams.flush(surfaceID, viewID, epoch)
}

func (s *surface) CloseVideoStream(surfaceID uint32, viewID driver.NodeID) error {
	return s.videoStreams.closeStream(surfaceID, viewID)
}
