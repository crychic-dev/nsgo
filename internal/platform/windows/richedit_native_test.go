//go:build windows

package windows

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestRichEditGUIDs verifies the windowless RichEdit interface GUIDs against Windows' CLSIDFromString parser.
func TestRichEditGUIDs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		id         *guid
		documented string
	}{
		{"IID_ITextServices", &iidTextServices, "{8D33F740-CF58-11CE-A89D-00AA006CADC5}"},
		{"IID_ITextServices2", &iidTextServices2, "{8D33F741-CF58-11CE-A89D-00AA006CADC5}"},
		{"IID_ITextHost", &iidTextHost, "{13E670F4-1A5A-11CF-ABEB-00AA00B65EA1}"},
		{"IID_ITextHost2", &iidTextHost2, "{13E670F5-1A5A-11CF-ABEB-00AA00B65EA1}"},
		{"IID_ITextDocument", &iidTextDocument, "{8CC497C0-A1DF-11CE-8098-00AA0047BE5D}"},
	} {
		var want guid
		if hr, _, _ := clsidFromString.Call(uintptr(unsafe.Pointer(wide(tc.documented))), uintptr(unsafe.Pointer(&want))); failed(hr) {
			t.Fatalf("CLSIDFromString(%s): HRESULT %#x", tc.documented, uint32(hr))
		}
		if *tc.id != want {
			t.Errorf("%s = %s, want %s", tc.name, formatGUID(*tc.id), tc.documented)
		}
	}
}

func TestRichEditResumesTypingAfterReadonly(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	const title = "nsgo-richedit-readonly"
	hwnd := startApp(t, title, func(cx *core.Scope) core.Node {
		value := core.NewSignal(cx, "0")
		cx.Effect(func() { cx.SetTitle(title + "|" + value.Get()) })
		return core.Input{Value: value.Get, OnChange: value.Set, Readonly: true, AutoFocus: true,
			Style: core.Style{Width: driver.Pt(160), Height: driver.Pt(32)}}
	}, 200, 100)
	waitForTitle(t, hwnd, title+"|0", 5*time.Second)

	onMain(t, hwnd, func(w *window) {
		in := w.focusedField()
		if in == nil || in.re == nil {
			t.Error("the windowless RichEdit input did not take focus")
			return
		}
		in.selectAll()
		w.fieldChar('9')
		if got := in.model.text; got != "0" {
			t.Errorf("typing in a read-only input changed the text to %q", got)
		}

		config := in.config
		config.Readonly = false
		in.configure(&config)
		in.selectAll()
		w.fieldChar('4')
		w.fieldChar('1')
		if got := in.model.text; got != "41" {
			t.Errorf("typing after clearing read-only gave %q, want 41", got)
		}
	})
}

// TestRichEditNativeEditingUndoMaskingScrollAndDraw exercises windowless RichEdit (ITextServices2 + ITextHost2) end to end on a real Windows surface: editing, selection, native undo/redo, password masking, spell-checking options, multiline vertical scrolling, and Direct2D TxDrawD2D rendering.
func TestRichEditNativeEditingUndoMaskingScrollAndDraw(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	title := "nsgo-richedit"
	app := func(cx *core.Scope) core.Node {
		plain := core.NewSignal(cx, "")
		secret := core.NewSignal(cx, "")
		multi := core.NewSignal(cx, strings.Repeat("line of text for scrolling\n", 14))
		cx.Effect(func() {
			cx.SetTitle(fmt.Sprintf("%s|%s|%s|%d", title, plain.Get(), secret.Get(), len(multi.Get())))
		})
		return core.View{
			Style: core.Style{Width: driver.Pt(340), Height: driver.Pt(260), Padding: driver.All(10), Gap: 8,
				Background: driver.RGB(0xffffff)},
			Children: []core.Node{
				core.Input{
					TestID: "plain", Value: plain.Get, OnChange: plain.Set, AutoFocus: true,
					Style: core.Style{Width: driver.Pt(300), Height: driver.Pt(32), FontSize: 16},
				},
				core.Input{
					TestID: "secret", Value: secret.Get, OnChange: secret.Set, Masked: true,
					Style: core.Style{Width: driver.Pt(300), Height: driver.Pt(32), FontSize: 16},
				},
				core.Input{
					TestID: "multi", Value: multi.Get, OnChange: multi.Set, Multiline: true, NoAutoCorrect: true,
					Style: core.Style{Width: driver.Pt(300), Height: driver.Pt(80), FontSize: 16},
				},
			},
		}
	}

	hwnd := startApp(t, title, app, 340, 260)

	findField := func(w *window, testID string) *textInput {
		for _, v := range w.views {
			if v != nil && v.viewProps().TestID == testID && v.field != nil {
				return v.field
			}
		}
		return nil
	}

	// 1. Plain input: verify ITextServices2 is active, spell checking enabled, editing, selection, and native undo/redo work.
	typeText(hwnd, "hello")
	waitForTitle(t, hwnd, title+"|hello||", 5*time.Second)

	onMain(t, hwnd, func(w *window) {
		in := findField(w, "plain")
		if in == nil || in.re == nil || in.re.ts2 == nil {
			t.Fatalf("plain field did not initialize windowless RichEdit ITextServices2")
		}
		if got := in.re.getText(); got != "hello" {
			t.Fatalf("RichEdit text = %q, want %q", got, "hello")
		}
		// Spell checking option enabled on editable unmasked field.
		if opts, ok := in.re.sendMessage(emGetLangOptions, 0, 0); !ok || uint32(opts)&imfSpellChecking == 0 {
			t.Errorf("plain field EM_GETLANGOPTIONS = %#x (ok=%v), want IMF_SPELLCHECKING", opts, ok)
		}
		// Replace selection "ell" -> "i", then undo and redo via RichEdit.
		in.selectRange(driver.TextRange{Start: 1, End: 4})
		if s, e := in.re.getSel(); s != 1 || e != 4 {
			t.Fatalf("RichEdit selection = %d..%d, want 1..4", s, e)
		}
		in.insert("i")
		if got := in.re.getText(); got != "hio" {
			t.Fatalf("after replacement text = %q, want %q", got, "hio")
		}
		if !in.canUndo() {
			t.Fatal("expected RichEdit EM_CANUNDO to be true after edit")
		}
		w.editKey('Z', true, false, false)
		if got := in.re.getText(); got != "hello" {
			t.Fatalf("after undo text = %q, want %q", got, "hello")
		}
		w.editKey('Y', true, false, false)
		if got := in.re.getText(); got != "hio" {
			t.Fatalf("after redo text = %q, want %q", got, "hio")
		}
	})

	// 2. Password input: verify TXTBIT_USEPASSWORD, bullet password char, spell checking disabled, and copy blocked.
	onMain(t, hwnd, func(w *window) {
		in := findField(w, "secret")
		if in == nil {
			t.Fatal("missing secret field")
		}
		w.setFocus(in)
		re := in.ensureRichEdit()
		if re == nil {
			t.Fatal("secret field missing RichEdit host")
		}
		// Windowless RichEdit answers EM_GETPASSWORDCHAR with 0 whatever the host's TxGetPasswordChar says, so check what it lays out: masked, narrow and wide letters end at the same place, as bullets do.
		end := func(text string) int32 {
			re.setText(text)
			var pt point
			re.sendMessage(emPosFromChar, uintptr(unsafe.Pointer(&pt)), uintptr(len(text)))
			return pt.X
		}
		if narrow, wide := end("iiiiii"), end("WWWWWW"); narrow != wide || narrow <= 0 {
			t.Errorf("secret text ends at %d for iiiiii and %d for WWWWWW, want the same bullets' width", narrow, wide)
		}
		re.setText("")
		if opts, ok := re.sendMessage(emGetLangOptions, 0, 0); !ok || uint32(opts)&imfSpellChecking != 0 {
			t.Errorf("secret EM_GETLANGOPTIONS = %#x, must not enable spell checking", opts)
		}
		in.insert("s3cr3t")
		in.selectAll()
		w.setClipboard("keep-me")
		w.copySelection(in)
		if got := w.clipboard(); got != "keep-me" {
			t.Errorf("password copy overwrote clipboard with %q", got)
		}
	})

	// 3. Multiline input: NoAutoCorrect disables spell checking, scrolling works, and TxDrawD2D renders cleanly during paint.
	onMain(t, hwnd, func(w *window) {
		in := findField(w, "multi")
		if in == nil {
			t.Fatal("missing multi field")
		}
		re := in.ensureRichEdit()
		if re == nil {
			t.Fatal("multi field missing RichEdit host")
		}
		if opts, ok := re.sendMessage(emGetLangOptions, 0, 0); !ok || uint32(opts)&imfSpellChecking != 0 {
			t.Errorf("NoAutoCorrect EM_GETLANGOPTIONS = %#x, must not enable spell checking", opts)
		}
		// Ensure a full Direct2D frame paints every RichEdit field via TxDrawD2D.
		w.redrawAll()
		w.paint()
		if !in.wheelScroll(-2) || in.scroll <= 0 {
			t.Errorf("multiline RichEdit wheelScroll(-2) did not advance scroll offset (scroll=%v, contentHeight=%v)",
				in.scroll, in.contentHeight)
		}
	})
}

// TestRichEditMultiInputFocusAndIMEHandoff verifies that switching directly
// between two simultaneously mounted windowless RichEdit inputs hands off
// UI-activation, focus, and IME context cleanly without losing input on the
// second field (#3411).
// UI Automation measures a field's ranges where RichEdit lays them out, a box a line.
func TestRichEditRangeRects(t *testing.T) {
	const title = "nsgo-richedit-ranges"
	app := func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{FlexGrow: 1, Padding: core.Edges{Top: 10, Left: 10}, Gap: 8}, Children: []core.Node{
			core.Input{TestID: "plain", DefaultValue: "hello", Style: core.Style{Width: driver.Pt(300), Height: driver.Pt(32), FontSize: 16}},
			core.Input{TestID: "multi", DefaultValue: "one\ntwo", Multiline: true, Style: core.Style{Width: driver.Pt(300), Height: driver.Pt(80), FontSize: 16}},
		}}
	}
	hwnd := startApp(t, title, app, 340, 200)
	var plain, multi *textInput
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		onMain(t, hwnd, func(w *window) {
			for _, v := range w.views {
				if v != nil && v.field != nil && v.field.model.text != "" {
					switch v.viewProps().TestID {
					case "plain":
						plain = v.field
					case "multi":
						multi = v.field
					}
				}
			}
		})
		if plain != nil && multi != nil {
			break
		}
	}
	onMain(t, hwnd, func(w *window) {
		if plain == nil || multi == nil || plain.ensureRichEdit() == nil || multi.ensureRichEdit() == nil {
			t.Fatal("the fields have no RichEdit")
		}
		word, part, caret := plain.re.rangeRects(0, 5), plain.re.rangeRects(1, 3), plain.re.rangeRects(5, 5)
		if len(word) != 1 || len(part) != 1 || len(caret) != 1 || word[0].Size.Width <= part[0].Size.Width || part[0].Origin.X <= word[0].Origin.X ||
			part[0].Origin.X+part[0].Size.Width >= word[0].Origin.X+word[0].Size.Width || caret[0].Size.Width != 1 || caret[0].Origin.X < word[0].Origin.X+word[0].Size.Width-1 {
			t.Errorf("hello %+v, el %+v, its end %+v", word, part, caret)
		}
		lines := multi.re.rangeRects(0, 7)
		if len(lines) != 2 || lines[1].Origin.Y <= lines[0].Origin.Y || lines[0].Size.Width <= 0 {
			t.Errorf("two lines %+v", lines)
		}
	})
}

func TestRichEditMultiInputFocusAndIMEHandoff(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	const title = "nsgo-richedit-multi"
	app := func(cx *core.Scope) core.Node {
		from := core.NewSignal(cx, "")
		to := core.NewSignal(cx, "")
		secret := core.NewSignal(cx, "")
		cx.Effect(func() {
			cx.SetTitle(fmt.Sprintf("%s|%s|%s|%s", title, from.Get(), to.Get(), secret.Get()))
		})
		return core.View{
			Style: core.Style{Width: driver.Pt(320), Height: driver.Pt(200), Padding: driver.All(10), Gap: 8,
				Background: driver.RGB(0xffffff)},
			Children: []core.Node{
				core.Input{
					TestID: "from", Value: from.Get, OnChange: from.Set,
					Style: core.Style{Width: driver.Pt(280), Height: driver.Pt(32), FontSize: 14},
				},
				core.Input{
					TestID: "to", Value: to.Get, OnChange: to.Set,
					Style: core.Style{Width: driver.Pt(280), Height: driver.Pt(32), FontSize: 14},
				},
				core.Input{
					TestID: "secret", Value: secret.Get, OnChange: secret.Set, Masked: true,
					Style: core.Style{Width: driver.Pt(280), Height: driver.Pt(32), FontSize: 14},
				},
			},
		}
	}

	hwnd := startApp(t, title, app, 320, 200)
	waitForTitle(t, hwnd, title+"|||", 5*time.Second)

	findField := func(w *window, testID string) *textInput {
		for _, v := range w.views {
			if v != nil && v.viewProps().TestID == testID && v.field != nil {
				return v.field
			}
		}
		return nil
	}

	clickField := func(testID string) {
		var x, y int32
		onMain(t, hwnd, func(w *window) {
			in := findField(w, testID)
			if in == nil || in.v == nil {
				t.Fatalf("missing field %q", testID)
			}
			b, ok := w.surfaceBounds(in.v)
			if !ok {
				t.Fatalf("field %q has no bounds", testID)
			}
			x = w.px(b.Origin.X + b.Size.Width/2)
			y = w.px(b.Origin.Y + b.Size.Height/2)
		})
		click(t, hwnd, x, y)
	}

	// 1. Click the first input and type CJK text via WM_IME_CHAR.
	clickField("from")
	onMain(t, hwnd, func(w *window) {
		from, to := findField(w, "from"), findField(w, "to")
		if w.focusedField() != from || from.re == nil || !from.re.focused || !from.re.imeActive {
			t.Fatalf("from focus state = focusedField:%v reFocused:%v imeActive:%v",
				w.focusedField() == from, from.re != nil && from.re.focused, from.re != nil && from.re.imeActive)
		}
		if to.re != nil && (to.re.focused || to.re.imeActive) {
			t.Fatalf("to should not be focused yet: focused=%v imeActive=%v", to.re.focused, to.re.imeActive)
		}
		if !w.imeState.synced || !w.imeState.enabled {
			t.Fatalf("imeState = %+v, want synced & enabled", w.imeState)
		}
		for _, r := range "广州南" {
			w.ime(wmImeChar, uintptr(r), 1)
		}
	})
	waitForTitle(t, hwnd, title+"|广州南||", 5*time.Second)

	// 2. Click the second input directly while the first is focused and type CJK text.
	clickField("to")
	onMain(t, hwnd, func(w *window) {
		from, to := findField(w, "from"), findField(w, "to")
		if w.focusedField() != to {
			t.Fatalf("focusedField = %v, want to", w.focusedField())
		}
		if from.re.focused || from.re.imeActive {
			t.Fatalf("from retained focus/IME after switch: focused=%v imeActive=%v", from.re.focused, from.re.imeActive)
		}
		if to.re == nil || !to.re.focused || !to.re.imeActive {
			t.Fatalf("to did not acquire RichEdit focus/IME: re=%v focused=%v imeActive=%v",
				to.re != nil, to.re != nil && to.re.focused, to.re != nil && to.re.imeActive)
		}
		if !w.imeState.enabled {
			t.Fatalf("imeState disabled after switching between editable fields")
		}
		for _, r := range "上海虹桥" {
			w.ime(wmImeChar, uintptr(r), 1)
		}
	})
	waitForTitle(t, hwnd, title+"|广州南|上海虹桥|", 5*time.Second)

	// 3. Switch to a masked field (detaches IME), then back to "from" (re-attaches IME) and type.
	clickField("secret")
	onMain(t, hwnd, func(w *window) {
		to, secret := findField(w, "to"), findField(w, "secret")
		if w.focusedField() != secret || secret.re == nil || !secret.re.focused || secret.re.imeActive {
			t.Fatalf("secret focus state = focusedField:%v reFocused:%v imeActive:%v",
				w.focusedField() == secret, secret.re != nil && secret.re.focused, secret.re != nil && secret.re.imeActive)
		}
		if to.re.focused || to.re.imeActive {
			t.Fatalf("to retained focus/IME after switching to secret")
		}
		if w.imeState.enabled {
			t.Fatal("imeState remained enabled on masked field")
		}
	})

	clickField("from")
	onMain(t, hwnd, func(w *window) {
		from := findField(w, "from")
		if w.focusedField() != from || from.re == nil || !from.re.focused || !from.re.imeActive || !w.imeState.enabled {
			t.Fatalf("from did not regain focus/IME after secret: focusedField:%v reFocused:%v imeActive:%v imeEnabled:%v",
				w.focusedField() == from, from.re != nil && from.re.focused, from.re != nil && from.re.imeActive, w.imeState.enabled)
		}
		w.editKey(vkEnd, false, false, false)
	})
	typeText(hwnd, "!")
	waitForTitle(t, hwnd, title+"|广州南!|上海虹桥|", 5*time.Second)
}

// TestRichEditReportsTSFEditAcrossSelChangeAndSubmit verifies that TSF IME
// commits written directly into RichEdit report EventChangeText even when
// EN_SELCHANGE mirrors RichEdit's text before EN_CHANGE fires (or before Enter
// submits the controlled input).
func TestRichEditReportsTSFEditAcrossSelChangeAndSubmit(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	const title = "nsgo-richedit-tsf-commit"
	app := func(cx *core.Scope) core.Node {
		draft := core.NewSignal(cx, "")
		sent := core.NewSignal(cx, "")
		cx.Effect(func() {
			cx.SetTitle(fmt.Sprintf("%s|%s|%s", title, draft.Get(), sent.Get()))
		})
		return core.Input{
			Value:          draft.Get,
			OnChange:       draft.Set,
			Multiline:      true,
			AutoFocus:      true,
			SubmitBehavior: core.SubmitBehaviorSubmit,
			OnSubmit: func(string) {
				text := strings.TrimSpace(draft.Get())
				if text == "" {
					return
				}
				sent.Set(text)
				draft.Set("")
			},
			Style: core.Style{Width: driver.Pt(280), Height: driver.Pt(40), FontSize: 14},
		}
	}

	hwnd := startApp(t, title, app, 320, 120)
	waitForTitle(t, hwnd, title+"||", 5*time.Second)

	// 1. Simulate TSF commit where EN_SELCHANGE fires before EN_CHANGE.
	onMain(t, hwnd, func(w *window) {
		in := w.focusedField()
		if in == nil || in.ensureRichEdit() == nil {
			t.Fatal("focused field did not initialize RichEdit")
		}
		beforeCount := in.fs.Count
		in.re.suppressNotify++
		in.re.replaceSel("我的世界", true)
		in.re.suppressNotify--
		in.onRichEditSelChange()
		in.onRichEditChange()
		if got := in.fs.Count - beforeCount; got != 1 {
			t.Errorf("EN_SELCHANGE + EN_CHANGE advanced edit count by %d, want 1", got)
		}
	})
	waitForTitle(t, hwnd, title+"|我的世界|", 5*time.Second)

	onMain(t, hwnd, func(w *window) {
		w.editKey(vkReturn, false, false, false)
	})
	waitForTitle(t, hwnd, title+"||我的世界", 5*time.Second)

	// 2. Type English first, then simulate TSF Chinese commit via EN_SELCHANGE only, then submit.
	typeText(hwnd, "hello")
	waitForTitle(t, hwnd, title+"|hello|我的世界", 5*time.Second)

	onMain(t, hwnd, func(w *window) {
		in := w.focusedField()
		if in == nil || in.re == nil {
			t.Fatal("focused field lost RichEdit")
		}
		in.re.suppressNotify++
		in.re.replaceSel("我的世界", true)
		in.re.suppressNotify--
		in.onRichEditSelChange()
		w.editKey(vkReturn, false, false, false)
	})
	waitForTitle(t, hwnd, title+"||hello我的世界", 5*time.Second)

	// 3. Even if neither EN_SELCHANGE nor EN_CHANGE fired before Enter, richEditKey flushes the edit before submit.
	onMain(t, hwnd, func(w *window) {
		in := w.focusedField()
		if in == nil || in.re == nil {
			t.Fatal("focused field lost RichEdit")
		}
		in.re.suppressNotify++
		in.re.replaceSel("你好", true)
		in.re.suppressNotify--
		w.editKey(vkReturn, false, false, false)
	})
	waitForTitle(t, hwnd, title+"||你好", 5*time.Second)
}

// TestRichEditNormalizedValueDoesNotReportEdits verifies that a value RichEdit
// normalizes (CRLF to LF) is not reported back as the user's edit when the
// field only syncs on a selection change, a caret key or Select All, editable
// or read-only, while a real edit still is.
func TestRichEditNormalizedValueDoesNotReportEdits(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	const title = "nsgo-richedit-normalized"
	app := func(cx *core.Scope) core.Node {
		edits := core.NewSignal(cx, 0)
		readonlyEdits := core.NewSignal(cx, 0)
		value := core.NewSignal(cx, "a\r\nb")
		cx.Effect(func() {
			cx.SetTitle(fmt.Sprintf("%s|%d|%d|%q", title, edits.Get(), readonlyEdits.Get(), value.Get()))
		})
		return core.View{
			Style: core.Style{Width: driver.Pt(320), Height: driver.Pt(160)},
			Children: []core.Node{
				core.Input{
					TestID: "editable", Value: value.Get, Multiline: true, AutoFocus: true,
					OnChange: func(v string) { edits.Set(edits.Get() + 1); value.Set(v) },
					Style:    core.Style{Width: driver.Pt(280), Height: driver.Pt(50)},
				},
				core.Input{
					TestID: "readonly", Value: func() string { return "x\r\ny" }, Multiline: true, Readonly: true,
					OnChange: func(string) { readonlyEdits.Set(readonlyEdits.Get() + 1) },
					Style:    core.Style{Width: driver.Pt(280), Height: driver.Pt(50)},
				},
			},
		}
	}

	hwnd := startApp(t, title, app, 320, 160)
	waitForTitle(t, hwnd, title+`|0|0|"a\r\nb"`, 5*time.Second)

	findField := func(w *window, testID string) *textInput {
		for _, v := range w.views {
			if v != nil && v.viewProps().TestID == testID && v.field != nil {
				return v.field
			}
		}
		return nil
	}
	syncOnly := func(w *window, in *textInput) {
		in.onRichEditSelChange()
		w.editKey(vkLeft, false, false, false)
		w.editKey('A', true, false, false)
	}

	onMain(t, hwnd, func(w *window) {
		editable, readonly := findField(w, "editable"), findField(w, "readonly")
		if editable == nil || readonly == nil || editable.ensureRichEdit() == nil || readonly.ensureRichEdit() == nil {
			t.Fatal("the fields did not initialize RichEdit")
		}
		if got := editable.re.getText(); got != "a\nb" {
			t.Fatalf("RichEdit text = %q, want the normalized %q", got, "a\nb")
		}
		if editable.re.isEmpty() {
			t.Error("isEmpty() = true for a RichEdit holding text")
		}

		before := editable.fs.Count
		syncOnly(w, editable)
		if editable.fs.Count != before {
			t.Errorf("syncing the editable field advanced its edit count from %d to %d", before, editable.fs.Count)
		}

		w.setFocus(readonly)
		before = readonly.fs.Count
		syncOnly(w, readonly)
		if readonly.fs.Count != before {
			t.Errorf("syncing the read-only field advanced its edit count from %d to %d", before, readonly.fs.Count)
		}

		w.setFocus(editable)
		w.editKey(vkEnd, true, false, false)
	})
	typeText(hwnd, "!")
	waitForTitle(t, hwnd, title+`|1|0|"a\nb!"`, 5*time.Second)

	onMain(t, hwnd, func(w *window) {
		editable := findField(w, "editable")
		editable.setText("")
		if !editable.re.isEmpty() {
			t.Error("isEmpty() = false after clearing RichEdit")
		}
	})
}

// TestRichEditFirstLineMatchesTextBaseline verifies that a windowless RichEdit
// input places its first line's ink at the same baseline as core.Text with the
// same style (multiline) and stays centered without clipping (single-line) (#3261).
func TestRichEditFirstLineMatchesTextBaseline(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}

	const (
		rowHeight = 64.0
		padTop    = 8.0
		padLeft   = 8.0
		title     = "nsgo-richedit-baseline"
	)
	ink := core.RGB(0x000000)
	textStyle := core.Style{FontFamily: "Segoe UI", FontSize: 16, LineHeight: 23.68, Color: ink}
	mk := func(child core.Node) core.Node {
		return core.View{
			Style:    core.Style{Height: core.Pt(rowHeight), Padding: core.Edges{Top: padTop, Left: padLeft}},
			Children: []core.Node{child},
		}
	}
	app := func(*core.Scope) core.Node {
		return core.View{
			Style: core.Style{
				Direction:  core.Column,
				Width:      core.Pt(320),
				Height:     core.Pt(3 * rowHeight),
				Background: core.RGB(0xffffff),
			},
			Children: []core.Node{
				mk(core.Text{Content: "H", Style: textStyle}),
				mk(core.Input{
					TestID: "multi", Multiline: true, DefaultValue: "H", AutoFocus: true,
					Style: core.Style{FontFamily: "Segoe UI", FontSize: 16, LineHeight: 23.68, Height: core.Pt(48), Color: ink},
				}),
				mk(core.Input{
					TestID: "single", Multiline: false, DefaultValue: "H",
					Style: core.Style{FontFamily: "Segoe UI", FontSize: 13, LineHeight: 20, Height: core.Pt(32), Color: ink},
				}),
			},
		}
	}

	hwnd := startApp(t, title, app, 320, 3*rowHeight)
	var scale float64
	onMain(t, hwnd, func(w *window) {
		scale = float64(w.scale)
		w.redrawAll()
		w.paint()
	})

	img, err := captureClient(hwnd)
	if err != nil {
		t.Fatalf("captureClient: %v", err)
	}
	firstInk := func(row int) (top, bottom float64) {
		top, bottom = -1, -1
		y0 := float64(row) * rowHeight
		yStart := max(int(y0*scale)+1, 0)
		yEnd := min(int((y0+rowHeight)*scale), img.Bounds().Dy())
		xStart := max(int(padLeft*scale)-2, 0)
		xEnd := min(int((padLeft+60)*scale), img.Bounds().Dx())
		for py := yStart; py < yEnd; py++ {
			for px := xStart; px < xEnd; px++ {
				c := img.RGBAAt(px, py)
				if c.R < 128 && c.G < 128 && c.B < 128 {
					y := float64(py)/scale - y0
					if top < 0 {
						top = y
					}
					bottom = y
					break
				}
			}
		}
		return top, bottom
	}

	textTop, _ := firstInk(0)
	multiTop, _ := firstInk(1)
	singleTop, singleBottom := firstInk(2)
	if textTop < 0 || multiTop < 0 || singleTop < 0 {
		t.Fatalf("missing ink in capture: text=%.2f multi=%.2f single=%.2f", textTop, multiTop, singleTop)
	}
	if diff := multiTop - textTop; diff < -1.0 || diff > 1.0 {
		t.Errorf("multiline Input ink top = %.2f, Text ink top = %.2f (diff = %.2f, want within 1.0 pt)", multiTop, textTop, diff)
	}
	if singleTop < padTop || singleBottom > padTop+32 {
		t.Errorf("single-line Input ink [%.2f..%.2f] escaped its 32 pt content box [%.2f..%.2f]",
			singleTop, singleBottom, padTop, padTop+32)
	}
}

// RichEdit can place the insertion point on the exclusive right edge
// of an empty right-aligned field and after its last character (#5063).
func TestRichEditCaretAtRightEdge(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	if !richEditAvailable() {
		t.Skip("msftedit.dll windowless RichEdit unavailable on this architecture")
	}
	const title = "nsgo-richedit-end-caret"
	hwnd := startApp(t, title, func(cx *core.Scope) core.Node {
		return core.View{
			Style: core.Style{Padding: core.All(16), Background: core.RGB(0xeeeeee)},
			Children: []core.Node{core.Input{
				AutoFocus: true, NoAutoCorrect: true, OnFocus: func() { cx.SetTitle(title + "|focused") },
				Style: core.Style{
					Width: core.Pt(240), Height: core.Pt(32), TextAlign: core.TextAlignEnd,
					Background: core.RGB(0xffffff), Color: core.RGB(0), CaretColor: core.RGB(0xff00ff),
				},
			}},
		}
	}, 272, 64)
	waitForTitle(t, hwnd, title+"|focused", 5*time.Second)

	for _, text := range []string{"", "1234567890"} {
		var left, right int
		onMain(t, hwnd, func(w *window) {
			in := w.focusedField()
			if in == nil || in.re == nil {
				t.Error("missing focused RichEdit field")
				return
			}
			if text != "" {
				in.insertText(text)
			}
			if in.model.text != text {
				t.Errorf("field contains %q, want %q", in.model.text, text)
			}
			// Hold the visible phase while capturing the client area.
			killTimer.Call(hwnd, caretTimer)
			in.caretOn = true
			right = int(w.px(16 + 240))
			left = right - int(math.Ceil(float64(caretWidth())*w.scale))
			w.redrawAll()
			w.paint()
		})
		img, err := captureClient(hwnd)
		if err != nil {
			t.Fatal(err)
		}
		rightmost := -1
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				c := img.RGBAAt(x, y)
				if c.R > 160 && c.B > 160 && c.G < 100 {
					rightmost = max(rightmost, x)
				}
			}
		}
		if rightmost < left || rightmost >= right {
			t.Errorf("text %q: rightmost caret pixel at x=%d, want [%d,%d)", text, rightmost, left, right)
		}
	}
}
