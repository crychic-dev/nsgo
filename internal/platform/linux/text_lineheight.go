//go:build linux && !android

package linux

// fixedLineBox holds the primary font's vertical line box for an explicit
// LineHeight, in Pango units: above is the baseline offset from the line's
// top, below is the remainder so above + below == height.
type fixedLineBox struct {
	above, below, height int32
}

// hasFixedLineHeight reports whether s's lines share one explicit LineHeight
// that fallback fonts (such as CJK faces with taller natural ascent) must not
// expand or push the baseline down beyond, matching CSS and CoreText struts.
func (s *textSource) hasFixedLineHeight() bool {
	if !(s.style.LineHeight > 0) || pangoAttrLineHeightAbsoluteNew == nil || len(s.atts) > 0 {
		return false
	}
	for _, sp := range s.spans {
		if sp.Style.LineHeight > 0 && sp.Style.LineHeight != s.style.LineHeight {
			return false
		}
		if sp.Style.Font.Size > 0 && sp.Style.Font.Size != s.style.Font.Size {
			return false
		}
	}
	return true
}

// fixedLineBoxLocked returns the primary font's fixed line box in Pango units,
// distributing half-leading around the primary font's natural ascent and
// descent so pure primary-font lines keep Pango's exact baseline and height
// while fallback-only or mixed-script lines stay aligned to the same strut.
// Callers must hold the Pango lock (GTK main thread or headlessPangoMu).
func (s *textSource) fixedLineBoxLocked(w *window) (fixedLineBox, bool) {
	if !s.hasFixedLineHeight() || w == nil {
		return fixedLineBox{}, false
	}
	ext := w.fontExtentLocked(s.style.Font, s.ui)
	ascent := toPango(ext.Ascent)
	descent := toPango(ext.Descent)
	lh := toPango(s.style.LineHeight)
	if lh <= 0 {
		return fixedLineBox{}, false
	}
	leading := lh - (ascent + descent)
	above := ascent + leading/2
	return fixedLineBox{above: above, below: lh - above, height: lh}, true
}

// lineY returns the top of the 0-based line index i, in Pango units.
func (b fixedLineBox) lineY(i int) int32 {
	return int32(i) * b.height
}

// lineBaseline returns the baseline of the 0-based line index i, in Pango units.
func (b fixedLineBox) lineBaseline(i int) int32 {
	return int32(i)*b.height + b.above
}

// pangoYForFixedY maps a y coordinate in fixed-line space into l.layout's
// native Pango y space for hit-testing.
func (l *textLayout) pangoYForFixedY(py int32) int32 {
	if !l.hasFixedLine || l.fixedLine.height <= 0 || l.layout == 0 {
		return py
	}
	if py < 0 {
		return py
	}
	target := int(py / l.fixedLine.height)
	iter := pangoLayoutGetIter(l.layout)
	defer pangoLayoutIterFree(iter)
	for i := 0; ; i++ {
		var ink, logical pangoRectangle
		pangoLayoutIterGetLineExtents(iter, &ink, &logical)
		if i == target || pangoLayoutIterNextLine(iter) == 0 {
			if i == target {
				return logical.Y + logical.Height/2
			}
			return logical.Y + logical.Height + (py - l.fixedLine.lineY(i+1))
		}
	}
}
