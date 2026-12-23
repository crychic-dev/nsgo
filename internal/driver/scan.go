package driver

import "slices"

// CodeKind is a kind of code ItemScanCode reads: a QR code by default.
type CodeKind uint8

const (
	CodeQR CodeKind = iota
	CodeAztec
	CodeDataMatrix
	CodePDF417
	// CodeEAN13 is also a UPC-A code, which is an EAN-13 with a leading 0.
	CodeEAN13
	CodeEAN8
	CodeUPCE
	CodeCode128
	CodeCode39
	CodeCode93
	CodeITF
)

// NoScanCamera says that the camera became unavailable before scanning.
const NoScanCamera = "this device has no camera to scan a code with"

// ScanRequest is ItemScanCode's request: the kinds of code to read, a QR code alone when empty.
type ScanRequest struct {
	Kinds []CodeKind
}

// Wants reports whether r reads codes of kind k.
func (r ScanRequest) Wants(k CodeKind) bool {
	if len(r.Kinds) == 0 {
		return k == CodeQR
	}
	return slices.Contains(r.Kinds, k)
}

// ScannedCode is a code ItemScanCode read: its kind, the text it holds, and a QR code's bytes.
type ScannedCode struct {
	Kind CodeKind
	// Text is the code's text, empty for a code that holds no text, such as binary data.
	Text string
	// Bytes are the data of a QR code's byte-mode segments, in order and exactly as encoded, which Text may not keep intact when they are binary: nil for other kinds, for a QR code without byte-mode segments, and on the web, whose BarcodeDetector reads text only.
	Bytes []byte
}
