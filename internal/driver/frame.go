package driver

// DMABufFrame is a decoded picture in DMA-BUF memory, which a FrameView
// shows without copying it.
type DMABufFrame struct {
	// Width and Height are the picture's size in pixels, from the planes'
	// origin; the planes may hold more rows and columns.
	Width, Height int
	// FourCC is the frame's multi-plane DRM format, such as DRM_FORMAT_NV12.
	FourCC uint32
	// Modifier is the DRM format modifier of every plane.
	Modifier uint64
	// Planes are the frame's planes in the order FourCC names them.
	Planes []DMABufFramePlane
	// Matrix and FullRange say how the frame's YUV samples map to RGB.
	Matrix    YUVMatrix
	FullRange bool
	// Rotation turns the picture clockwise by 0, 90, 180 or 270 degrees;
	// Mirror then flips what shows horizontally.
	Rotation int
	Mirror   bool
	// Release gives the memory back. The platform calls it once, after it
	// last reads the frame.
	Release func()
}

// DMABufFramePlane is one plane of a DMABufFrame.
type DMABufFramePlane struct {
	FD             int
	Offset, Stride uint32
}

// YUVMatrix names the matrix a YUV picture's samples were encoded with.
type YUVMatrix uint8

const (
	// YUVMatrixBT709 is ITU-R BT.709, which HD video uses.
	YUVMatrixBT709 YUVMatrix = iota
	// YUVMatrixBT601 is ITU-R BT.601, which SD video uses.
	YUVMatrixBT601
)

// FrameBackend is implemented by platform surfaces that show decoded
// frames in a FrameView off-commit.
type FrameBackend interface {
	// SupportsDMABufFrames reports whether ShowFrame draws DMA-BUF frames.
	SupportsDMABufFrames() bool
	// ShowFrame shows f in the view viewID names, which owns f from then
	// and calls its Release once it no longer reads it, at once when there
	// is no such view.
	ShowFrame(surfaceID uint32, viewID NodeID, f *DMABufFrame)
	// ClearFrame takes the frame shown in the view away.
	ClearFrame(surfaceID uint32, viewID NodeID)
}

// FrameHost is set by backends that implement FrameBackend, so
// core.SupportsDMABufFrames can answer outside a Scope.
var FrameHost FrameBackend
