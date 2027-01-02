//go:build linux && !android

package linux

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestFixedLineHeightKeepsCJKBaselineAligned(t *testing.T) {
	if err := openCanvasLibs(); err != nil {
		t.Skip(err)
	}
	if pangoAttrLineHeightAbsoluteNew == nil {
		t.Skip("this host's Pango predates 1.50")
	}

	eng := PlatformTextEngine()
	style := driver.TextStyle{
		Font:       driver.Font{Family: "Noto Sans", Size: 14},
		Color:      driver.RGB(0x111111),
		LineHeight: 20,
	}

	prepareAndLayout := func(text string, width driver.Points) (driver.Size, *textLayout, func()) {
		t.Helper()
		p := eng.Prepare(&driver.AttributedText{Text: text, Style: style})
		sz := p.Measure(width)
		l := p.Layout(driver.Size{Width: width, Height: sz.Height}).(*textLayout)
		return sz, l, func() {
			l.Release()
			p.Release()
		}
	}

	latinSz, latinLayout, freeLatin := prepareAndLayout("Message Crychic", 400)
	defer freeLatin()

	mixedSz, mixedLayout, freeMixed := prepareAndLayout("发消息给 Crychic 内测群@震撼美味", 400)
	defer freeMixed()

	cjkSz, cjkLayout, freeCJK := prepareAndLayout("发消息给内测群震撼美味", 400)
	defer freeCJK()

	if math.Abs(float64(latinSz.Height-20)) > 0.01 {
		t.Fatalf("latin height = %v, want 20", latinSz.Height)
	}
	if math.Abs(float64(mixedSz.Height-latinSz.Height)) > 0.01 {
		t.Errorf("mixed CJK+Latin height = %v, want %v (same as Latin)", mixedSz.Height, latinSz.Height)
	}
	if math.Abs(float64(cjkSz.Height-latinSz.Height)) > 0.01 {
		t.Errorf("pure CJK height = %v, want %v (same as Latin)", cjkSz.Height, latinSz.Height)
	}

	latinLines := latinLayout.TextLines()
	mixedLines := mixedLayout.TextLines()
	cjkLines := cjkLayout.TextLines()
	if len(latinLines) != 1 || len(mixedLines) != 1 || len(cjkLines) != 1 {
		t.Fatalf("line counts = (%d, %d, %d), want (1, 1, 1)", len(latinLines), len(mixedLines), len(cjkLines))
	}
	if math.Abs(float64(mixedLines[0].Ascender-latinLines[0].Ascender)) > 0.01 {
		t.Errorf("mixed ascender = %v, want %v", mixedLines[0].Ascender, latinLines[0].Ascender)
	}
	if math.Abs(float64(cjkLines[0].Ascender-latinLines[0].Ascender)) > 0.01 {
		t.Errorf("cjk ascender = %v, want %v", cjkLines[0].Ascender, latinLines[0].Ascender)
	}
	if math.Abs(float64(mixedLines[0].Bounds.Size.Height-20)) > 0.01 {
		t.Errorf("mixed line height = %v, want 20", mixedLines[0].Bounds.Size.Height)
	}

	if len(latinLayout.runs) == 0 || len(mixedLayout.runs) == 0 || len(cjkLayout.runs) == 0 {
		t.Fatalf("runs missing: latin=%d mixed=%d cjk=%d", len(latinLayout.runs), len(mixedLayout.runs), len(cjkLayout.runs))
	}
	wantBase := latinLayout.runs[0].baseline
	for i, run := range mixedLayout.runs {
		if math.Abs(float64(run.baseline-wantBase)) > 0.01 {
			t.Errorf("mixed run[%d] baseline = %v, want %v", i, run.baseline, wantBase)
		}
	}
	for i, run := range cjkLayout.runs {
		if math.Abs(float64(run.baseline-wantBase)) > 0.01 {
			t.Errorf("cjk run[%d] baseline = %v, want %v", i, run.baseline, wantBase)
		}
	}

	// Caret box height must match the fixed LineHeight as well.
	if caretRect, ok := mixedLayout.CaretRect(driver.Caret{Offset: 0}); !ok {
		t.Fatal("CaretRect(0) returned false")
	} else if math.Abs(float64(caretRect.Size.Height-20)) > 0.01 {
		t.Errorf("mixed caret height = %v, want 20", caretRect.Size.Height)
	}
}

func TestFixedLineHeightReflowAndMultiline(t *testing.T) {
	if err := openCanvasLibs(); err != nil {
		t.Skip(err)
	}
	if pangoAttrLineHeightAbsoluteNew == nil {
		t.Skip("this host's Pango predates 1.50")
	}

	eng := PlatformTextEngine()
	style := driver.TextStyle{
		Font:       driver.Font{Family: "Noto Sans", Size: 14},
		Color:      driver.RGB(0x111111),
		LineHeight: 20,
	}

	p := eng.Prepare(&driver.AttributedText{
		Text:  "发消息给 Crychic 内测群@震撼美味 发消息给 Crychic 内测群@震撼美味",
		Style: style,
	})
	defer p.Release()

	// First measure wide, then narrow to trigger the pure-Go textReflow path.
	_ = p.Measure(600)
	narrow := p.Measure(120)
	l := p.Layout(driver.Size{Width: 120, Height: narrow.Height}).(*textLayout)
	defer l.Release()

	lines := l.TextLines()
	if len(lines) < 2 {
		t.Fatalf("expected wrapped lines, got %d", len(lines))
	}
	wantTotal := driver.Points(len(lines)) * 20
	if math.Abs(float64(narrow.Height-wantTotal)) > 0.05 {
		t.Errorf("wrapped height = %v, want %v (%d lines * 20)", narrow.Height, wantTotal, len(lines))
	}
	for i, ln := range lines {
		wantY := driver.Points(i) * 20
		if math.Abs(float64(ln.Bounds.Origin.Y-wantY)) > 0.05 {
			t.Errorf("line[%d] Y = %v, want %v", i, ln.Bounds.Origin.Y, wantY)
		}
		if math.Abs(float64(ln.Bounds.Size.Height-20)) > 0.05 {
			t.Errorf("line[%d] height = %v, want 20", i, ln.Bounds.Size.Height)
		}
	}
}
