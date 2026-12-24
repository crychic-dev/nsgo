//go:build windows

package windows

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/logging"
)

var (
	enumClipboardFormats   = user32.NewProc("EnumClipboardFormats")
	getClipboardFormatName = user32.NewProc("GetClipboardFormatNameW")
	getClipboardSequence   = user32.NewProc("GetClipboardSequenceNumber")
	globalFlags            = kernel32.NewProc("GlobalFlags")
	setLastError           = kernel32.NewProc("SetLastError")
)

// Clipboard formats with byte payloads or native handles. Only the byte
// formats can be written back from a snapshot.
var standardClipboardFormats = map[uintptr]struct {
	name  string
	bytes bool
}{
	1:             {"CF_TEXT", true},
	2:             {"CF_BITMAP", false},
	3:             {"CF_METAFILEPICT", false},
	4:             {"CF_SYLK", true},
	5:             {"CF_DIF", true},
	6:             {"CF_TIFF", true},
	7:             {"CF_OEMTEXT", true},
	cfDIB:         {"CF_DIB", true},
	9:             {"CF_PALETTE", false},
	10:            {"CF_PENDATA", false},
	11:            {"CF_RIFF", true},
	12:            {"CF_WAVE", true},
	cfUnicodeText: {"CF_UNICODETEXT", true},
	14:            {"CF_ENHMETAFILE", false},
	cfHDrop:       {"CF_HDROP", true},
	16:            {"CF_LOCALE", true},
	17:            {"CF_DIBV5", true},
	0x80:          {"CF_OWNERDISPLAY", false},
	0x81:          {"CF_DSPTEXT", true},
	0x82:          {"CF_DSPBITMAP", false},
	0x83:          {"CF_DSPMETAFILEPICT", false},
	0x8e:          {"CF_DSPENHMETAFILE", false},
}

func clipboardFormatName(format uintptr) string {
	if standard, ok := standardClipboardFormats[format]; ok && standard.bytes {
		return standard.name
	}
	if format < 0xc000 || format > 0xffff {
		return ""
	}
	var name [256]uint16
	n, _, _ := getClipboardFormatName.Call(format, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	return syscall.UTF16ToString(name[:n])
}

func clipboardFormatID(name string) (uintptr, error) {
	for id, standard := range standardClipboardFormats {
		if standard.name != name {
			continue
		}
		if !standard.bytes {
			return 0, fmt.Errorf("clipboard format %q holds a native handle", name)
		}
		return id, nil
	}
	native, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	id, _, err := registerClipboardFormatW.Call(uintptr(unsafe.Pointer(native)))
	if id == 0 {
		return 0, fmt.Errorf("register clipboard format %q: %w", name, err)
	}
	return id, nil
}

// clipboardWrite is the text the app last put on the clipboard with ItemSetClipboard and the sequence number that left, so an expiry clears only that; on the UI thread, shared by every window as the clipboard is.
var clipboardWrite struct {
	text  string
	count int64
}

// sensitiveClipboardItem is text with the formats Windows reads as a secret's: ExcludeClipboardContentFromMonitorProcessing keeps clipboard monitors and the history from it, and CanIncludeInClipboardHistory and CanUploadToCloudClipboard set to a DWORD 0 keep it out of the history (Win+V) and the cloud clipboard.
func sensitiveClipboardItem(text string) driver.ClipboardItem {
	never := make([]byte, 4)
	return driver.ClipboardItem{Representations: []driver.ClipboardRepresentation{
		{Type: "text/plain", Data: []byte(text)},
		{Type: "ExcludeClipboardContentFromMonitorProcessing"},
		{Type: "CanIncludeInClipboardHistory", Data: never},
		{Type: "CanUploadToCloudClipboard", Data: never},
	}}
}

// writeClipboardText answers an ItemSetClipboard, sensitive or not. Only a write that happened is recorded: one that failed, as when another app holds the clipboard open, forgets the last, so an expiry never empties what the clipboard holds instead.
func (w *window) writeClipboardText(text string, sensitive bool) {
	clipboardWrite.text = ""
	if !sensitive {
		if !w.setClipboard(text) {
			return
		}
	} else if err := w.writeClipboardItems([]driver.ClipboardItem{sensitiveClipboardItem(text)}); err != nil {
		// A secret is never written without its formats, which would put it in the history.
		logging.Errorf("nsgo: sensitive clipboard text: %v", err)
		return
	}
	clipboardWrite.text, clipboardWrite.count = text, clipboardChangeCount()
}

// clearClipboard answers an ItemClearClipboard: it empties the clipboard if nothing changed it since writeClipboardText put text there.
func (w *window) clearClipboard(text string) {
	if text == "" || clipboardWrite.text != text || clipboardWrite.count != clipboardChangeCount() {
		return
	}
	if w.openClipboard() != nil {
		return
	}
	defer closeClipboard.Call()
	// Re-check under the clipboard lock so a copy from another app between the check above and OpenClipboard stays.
	if clipboardWrite.count == clipboardChangeCount() {
		emptyClipboard.Call()
	}
	clipboardWrite.text = ""
}

func clipboardChangeCount() int64 {
	count, _, _ := getClipboardSequence.Call()
	if count == 0 {
		return -1
	}
	return int64(uint32(count))
}

func (w *window) readClipboardItems() ([]driver.ClipboardItem, error) {
	if err := w.openClipboard(); err != nil {
		return nil, fmt.Errorf("open clipboard: %w", err)
	}
	defer closeClipboard.Call()

	var formats []uintptr
	for format := uintptr(0); ; {
		setLastError.Call(0)
		next, _, err := enumClipboardFormats.Call(format)
		if next == 0 {
			if err != syscall.Errno(0) {
				return nil, fmt.Errorf("enumerate clipboard formats: %w", err)
			}
			break
		}
		format = next
		formats = append(formats, format)
	}

	var reps []driver.ClipboardRepresentation
	remaining := uintptr(driver.MaxClipboardImage)
	for _, format := range formats {
		name := clipboardFormatName(format)
		if name == "" {
			continue
		}
		h, _, _ := getClipboardData.Call(format)
		if h == 0 {
			reps = append(reps, driver.ClipboardRepresentation{Type: name})
			continue // retain presence-only and delayed-rendered format markers
		}
		const gmemInvalidHandle = 0x8000
		if flags, _, _ := globalFlags.Call(h); flags == gmemInvalidHandle {
			continue // a registered format can be a native handle
		}
		n, _, _ := globalSize.Call(h)
		if n > remaining {
			return nil, driver.ErrClipboardQuota
		}
		remaining -= n
		data := globalBytes(h)
		if n > 0 && len(data) == 0 {
			return nil, fmt.Errorf("the clipboard's memory for %q cannot be read", name)
		}
		reps = append(reps, driver.ClipboardRepresentation{Type: name, Data: data})
	}
	if len(reps) == 0 {
		return nil, nil
	}
	return []driver.ClipboardItem{{Representations: reps}}, nil
}

func (w *window) clipboardFormats() ([]string, error) {
	if err := w.openClipboard(); err != nil {
		return nil, fmt.Errorf("open clipboard: %w", err)
	}
	defer closeClipboard.Call()
	var formats []string
	for format := uintptr(0); ; {
		setLastError.Call(0)
		next, _, err := enumClipboardFormats.Call(format)
		if next == 0 {
			if err != syscall.Errno(0) {
				return nil, fmt.Errorf("enumerate clipboard formats: %w", err)
			}
			break
		}
		format = next
		if name := clipboardFormatName(format); name != "" {
			formats = append(formats, name)
		}
	}
	return formats, nil
}

func (w *window) writeClipboardItems(items []driver.ClipboardItem) error {
	type entry struct {
		format, handle uintptr
	}
	var entries []entry
	defer func() {
		for _, e := range entries {
			if e.handle != 0 {
				globalFree.Call(e.handle)
			}
		}
	}()

	// Prepare all formats and buffers before clearing the system clipboard.
	formats := map[uintptr]bool{}
	for _, rep := range expandWindowsClipboardReps(items) {
		format, err := clipboardFormatID(rep.Type)
		if err != nil {
			return err
		}
		if formats[format] {
			return fmt.Errorf("Windows clipboard items repeat format %q", rep.Type)
		}
		formats[format] = true
		const gmemZeroInit = 0x0040
		// GlobalAlloc(0) returns a discarded handle that
		// SetClipboardData rejects. Presence-only formats use a zero byte.
		size := max(1, len(rep.Data))
		h, _, err := globalAlloc.Call(gmemMoveable|gmemZeroInit, uintptr(size))
		if h == 0 {
			return fmt.Errorf("allocate clipboard format %q: %w", rep.Type, err)
		}
		entries = append(entries, entry{format, h})
		if len(rep.Data) > 0 {
			p, _, err := globalLock.Call(h)
			if p == 0 {
				return fmt.Errorf("lock clipboard format %q: %w", rep.Type, err)
			}
			rtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&rep.Data[0])), uintptr(len(rep.Data)))
			globalUnlock.Call(h)
		}
	}

	if err := w.openClipboard(); err != nil {
		return fmt.Errorf("open clipboard: %w", err)
	}
	defer closeClipboard.Call()
	if ok, _, err := emptyClipboard.Call(); ok == 0 {
		return fmt.Errorf("empty clipboard: %w", err)
	}
	for i := range entries {
		e := &entries[i]
		if ok, _, err := setClipboardData.Call(e.format, e.handle); ok == 0 {
			return fmt.Errorf("write clipboard format %q: %w", clipboardFormatName(e.format), err)
		}
		e.handle = 0 // Windows owns the buffer from here.
	}
	return nil
}

// expandWindowsClipboardReps maps portable MIME representations to Windows
// clipboard formats without duplicating formats already named explicitly in
// items (such as when restoring a snapshot read back from the clipboard).
func expandWindowsClipboardReps(items []driver.ClipboardItem) []driver.ClipboardRepresentation {
	explicit := map[string]bool{}
	total := 0
	for _, item := range items {
		total += len(item.Representations)
		for _, rep := range item.Representations {
			explicit[strings.ToLower(rep.Type)] = true
		}
	}
	added := map[string]bool{}
	out := make([]driver.ClipboardRepresentation, 0, total)
	addAlias := func(name string, data []byte) {
		key := strings.ToLower(name)
		if explicit[key] || added[key] {
			return
		}
		added[key] = true
		out = append(out, driver.ClipboardRepresentation{Type: name, Data: data})
	}
	for _, item := range items {
		for _, rep := range item.Representations {
			base := strings.TrimSpace(strings.ToLower(rep.Type))
			if semi := strings.IndexByte(base, ';'); semi >= 0 {
				base = strings.TrimSpace(base[:semi])
			}
			switch base {
			case "text/plain":
				addAlias("CF_UNICODETEXT", encodeWindowsClipboardText(string(rep.Data)))
			case "application/mathml+xml":
				addAlias("MathML", rep.Data)
				addAlias("MathML Presentation", rep.Data)
				out = append(out, rep)
			default:
				out = append(out, rep)
			}
		}
	}
	return out
}

func encodeWindowsClipboardText(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, (len(units)+1)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}

// clipboardFiles is the clipboard item Explorer writes when it copies the files at paths: CF_HDROP, a DROPFILES header followed by the wide, double-NUL-terminated paths, and Preferred DropEffect set to DROPEFFECT_COPY, so a paste copies them rather than moving them.
func clipboardFiles(paths []string) driver.ClipboardItem {
	const dropFilesSize = 20 // DROPFILES: pFiles, pt, fNC, fWide
	drop := make([]byte, dropFilesSize, dropFilesSize+64*len(paths))
	binary.LittleEndian.PutUint32(drop, dropFilesSize)
	binary.LittleEndian.PutUint32(drop[16:], 1)
	for _, path := range paths {
		for _, unit := range utf16.Encode([]rune(path)) {
			drop = binary.LittleEndian.AppendUint16(drop, unit)
		}
		drop = binary.LittleEndian.AppendUint16(drop, 0)
	}
	drop = binary.LittleEndian.AppendUint16(drop, 0)
	const dropEffectCopy = 1
	effect := binary.LittleEndian.AppendUint32(nil, dropEffectCopy)
	return driver.ClipboardItem{Representations: []driver.ClipboardRepresentation{
		{Type: "CF_HDROP", Data: drop},
		{Type: "Preferred DropEffect", Data: effect},
	}}
}
