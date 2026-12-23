//go:build darwin

package apple

import (
	"sync"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/qrpayload"
)

// metadataTypes are AVFoundation's AVMetadataObjectType values of each kind of code driver.ScanRequest asks for; an UPC-A code reads as an EAN-13 with a leading 0.
var metadataTypes = map[driver.CodeKind]string{
	driver.CodeQR:         "org.iso.QRCode",
	driver.CodeAztec:      "org.iso.Aztec",
	driver.CodeDataMatrix: "org.iso.DataMatrix",
	driver.CodePDF417:     "org.iso.PDF417",
	driver.CodeEAN13:      "org.gs1.EAN-13",
	driver.CodeEAN8:       "org.gs1.EAN-8",
	driver.CodeUPCE:       "org.gs1.UPC-E",
	driver.CodeCode128:    "org.iso.Code128",
	driver.CodeCode39:     "org.iso.Code39",
	driver.CodeCode93:     "com.intermec.Code93",
	driver.CodeITF:        "org.ansi.Interleaved2of5",
}

// MetadataTypes are the AVMetadataObjectTypes r reads.
func MetadataTypes(r driver.ScanRequest) []string {
	var types []string
	for k := driver.CodeQR; k <= driver.CodeITF; k++ {
		if r.Wants(k) {
			types = append(types, metadataTypes[k])
		}
	}
	return types
}

// MetadataKind is the kind of code of an AVMetadataObjectType, and whether it is one.
func MetadataKind(t string) (driver.CodeKind, bool) {
	for k, v := range metadataTypes {
		if v == t {
			return k, true
		}
	}
	return 0, false
}

// MainQueue is the main dispatch queue, as AVFoundation's delegates take it.
func MainQueue() objc.ID { return objc.ID(mainQueue) }

var (
	loadScanCaptureOnce sync.Once
	loadScanCaptureVal  bool
)

func loadScanCapture() bool {
	loadScanCaptureOnce.Do(func() {
		loadScanCaptureVal = func() bool {
			const path = "/System/Library/Frameworks/AVFoundation.framework/AVFoundation"
			_, err := loadOptional(path)
			return err == nil && Class("AVCaptureMetadataOutput") != 0
		}()
	})
	return loadScanCaptureVal
}

// ScanCamera returns the default video capture device, when available.
func ScanCamera() objc.ID {
	if !loadScanCapture() {
		return 0
	}
	return objc.ID(Class("AVCaptureDevice")).Send(sel("defaultDeviceWithMediaType:"), NSString("vide"))
}

// Cameras lists the built-in and external video capture devices, in AVFoundation's order: the default device alone where AVCaptureDeviceDiscoverySession is missing, and none without AVFoundation.
func Cameras() []driver.CameraDevice {
	if !loadScanCapture() {
		return nil
	}
	const path = "/System/Library/Frameworks/AVFoundation.framework/AVFoundation"
	types := objc.ID(Class("NSMutableArray")).Send(sel("array"))
	external := Global(path, "AVCaptureDeviceTypeExternal")
	if external == 0 {
		// Before macOS 14 external cameras are this type, deprecated since.
		external = Global(path, "AVCaptureDeviceTypeExternalUnknown")
	}
	for _, t := range []objc.ID{Global(path, "AVCaptureDeviceTypeBuiltInWideAngleCamera"), external} {
		if t != 0 {
			types.Send(sel("addObject:"), t)
		}
	}
	device := func(d objc.ID) driver.CameraDevice {
		return driver.CameraDevice{ID: GoString(d.Send(sel("uniqueID"))), Name: GoString(d.Send(sel("localizedName")))}
	}
	discovery := Class("AVCaptureDeviceDiscoverySession")
	if discovery == 0 || objc.Send[uint](types, sel("count")) == 0 {
		if d := ScanCamera(); d != 0 {
			return []driver.CameraDevice{device(d)}
		}
		return nil
	}
	const positionUnspecified = 0
	session := objc.ID(discovery).Send(sel("discoverySessionWithDeviceTypes:mediaType:position:"), types, NSString("vide"), positionUnspecified)
	var cameras []driver.CameraDevice
	ForEach(session.Send(sel("devices")), func(d objc.ID) { cameras = append(cameras, device(d)) })
	return cameras
}

// CameraDevice returns the connected video capture device whose uniqueID is id, the default one for "", or 0 when none is connected, such as an unplugged camera's or a microphone's ID.
func CameraDevice(id string) objc.ID {
	if id == "" || !loadScanCapture() {
		return ScanCamera()
	}
	d := objc.ID(Class("AVCaptureDevice")).Send(sel("deviceWithUniqueID:"), NSString(id))
	if d == 0 || !objc.Send[bool](d, sel("isConnected")) || !objc.Send[bool](d, sel("hasMediaType:"), NSString("vide")) {
		return 0
	}
	return d
}

// CaptureLoaded loads AVFoundation's capture classes, and reports whether they are there.
func CaptureLoaded() bool { return loadScanCapture() }

// NewPreviewCapture configures a session that only shows device, for a camera preview's AVCaptureVideoPreviewLayer. The caller owns the returned session.
func NewPreviewCapture(device objc.ID) (session objc.ID, why string) {
	input := objc.ID(Class("AVCaptureDeviceInput")).Send(sel("deviceInputWithDevice:error:"), device, objc.ID(0))
	session = objc.ID(Class("AVCaptureSession")).Send(sel("new"))
	if input == 0 || !objc.Send[bool](session, sel("canAddInput:"), input) {
		session.Send(sel("release"))
		return 0, "the camera cannot be used"
	}
	session.Send(sel("addInput:"), input)
	return session, ""
}

// NewScanCapture configures a session to read the requested metadata
// types. The caller owns the returned session and metadata output.
func NewScanCapture(device objc.ID, r driver.ScanRequest) (session, output objc.ID, why string) {
	input := objc.ID(Class("AVCaptureDeviceInput")).Send(sel("deviceInputWithDevice:error:"), device, objc.ID(0))
	session = objc.ID(Class("AVCaptureSession")).Send(sel("new"))
	if input == 0 || !objc.Send[bool](session, sel("canAddInput:"), input) {
		session.Send(sel("release"))
		return 0, 0, "the camera cannot be used"
	}
	session.Send(sel("addInput:"), input)
	output = objc.ID(Class("AVCaptureMetadataOutput")).Send(sel("new"))
	if !objc.Send[bool](session, sel("canAddOutput:"), output) {
		output.Send(sel("release"))
		session.Send(sel("release"))
		return 0, 0, "the camera cannot read codes"
	}
	session.Send(sel("addOutput:"), output)

	available := map[string]bool{}
	ForEach(output.Send(sel("availableMetadataObjectTypes")), func(t objc.ID) { available[GoString(t)] = true })
	types := objc.ID(Class("NSMutableArray")).Send(sel("array"))
	for _, t := range MetadataTypes(r) {
		if available[t] {
			types.Send(sel("addObject:"), NSString(t))
		}
	}
	if objc.Send[uint](types, sel("count")) == 0 {
		output.Send(sel("release"))
		session.Send(sel("release"))
		return 0, 0, "the camera reads none of the codes asked for"
	}
	output.Send(sel("setMetadataObjectTypes:"), types)
	return session, output, ""
}

// CodeFromMetadata returns the first requested code with a text value or, for a QR code, byte-mode data.
func CodeFromMetadata(objects objc.ID, r driver.ScanRequest) *driver.ScannedCode {
	var code *driver.ScannedCode
	ForEach(objects, func(o objc.ID) {
		if code != nil || !objc.Send[bool](o, sel("respondsToSelector:"), sel("stringValue")) {
			return
		}
		kind, ok := MetadataKind(GoString(o.Send(sel("type"))))
		if !ok || !r.Wants(kind) {
			return
		}
		c := driver.ScannedCode{Kind: kind}
		if text := o.Send(sel("stringValue")); text != 0 {
			c.Text = GoString(text)
		}
		if kind == driver.CodeQR {
			c.Bytes = qrBytes(o)
		}
		if c.Text != "" || c.Bytes != nil {
			code = &c
		}
	})
	return code
}

// qrBytes returns the byte-mode data of o, an AVMetadataMachineReadableCodeObject of a QR code, from its CIQRCodeDescriptor, as stringValue is nil for binary data.
func qrBytes(o objc.ID) []byte {
	if !objc.Send[bool](o, sel("respondsToSelector:"), sel("descriptor")) {
		return nil
	}
	d := o.Send(sel("descriptor"))
	if d == 0 || !objc.Send[bool](d, sel("respondsToSelector:"), sel("errorCorrectedPayload")) {
		return nil
	}
	return qrpayload.Bytes(Bytes(d.Send(sel("errorCorrectedPayload"))), objc.Send[int](d, sel("symbolVersion")))
}

// NewPhotoCapture configures a session to take photos with device, for macOS's TakePhoto, which shows the scanner's camera. The caller owns the returned session and photo output.
func NewPhotoCapture(device objc.ID) (session, output objc.ID, why string) {
	if Class("AVCapturePhotoOutput") == 0 {
		return 0, 0, "the camera cannot take photos"
	}
	input := objc.ID(Class("AVCaptureDeviceInput")).Send(sel("deviceInputWithDevice:error:"), device, objc.ID(0))
	session = objc.ID(Class("AVCaptureSession")).Send(sel("new"))
	if input == 0 || !objc.Send[bool](session, sel("canAddInput:"), input) {
		session.Send(sel("release"))
		return 0, 0, "the camera cannot be used"
	}
	if preset := NSString("AVCaptureSessionPresetPhoto"); objc.Send[bool](session, sel("canSetSessionPreset:"), preset) {
		session.Send(sel("setSessionPreset:"), preset)
	}
	session.Send(sel("addInput:"), input)
	output = objc.ID(Class("AVCapturePhotoOutput")).Send(sel("new"))
	if !objc.Send[bool](session, sel("canAddOutput:"), output) {
		output.Send(sel("release"))
		session.Send(sel("release"))
		return 0, 0, "the camera cannot take photos"
	}
	session.Send(sel("addOutput:"), output)
	return session, output, ""
}

// StartScanCapture takes ownership of session and starts it off the main
// thread. Stop releases the session after startup returns, so a quick
// cancellation cannot leave the camera running. Failed runs on main.
func StartScanCapture(session objc.ID, failed func()) (stop func()) {
	return StartCapture(session, nil, failed)
}

// StartCapture is StartScanCapture that also runs running on main once the session runs.
func StartCapture(session objc.ID, running, failed func()) (stop func()) {
	started := make(chan struct{})
	go withPool(func() {
		session.Send(sel("startRunning"))
		ok := objc.Send[bool](session, sel("isRunning"))
		close(started)
		switch {
		case !ok && failed != nil:
			OnMain(failed)
		case ok && running != nil:
			OnMain(running)
		}
	})
	return func() {
		go func() {
			<-started
			withPool(func() {
				session.Send(sel("stopRunning"))
				session.Send(sel("release"))
			})
		}()
	}
}
