//go:build linux && !android

package linux

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestTouchResponderBlocksSelection(t *testing.T) {
	visible := driver.ViewStyle{Opacity: 1}
	root := &view{
		id: 1, kind: driver.KindView,
		frame: driver.Bounds{Size: driver.Size{Width: 400, Height: 200}},
		style: visible, props: driver.ViewProps{SelectionArea: true},
	}
	text := &view{
		id: 2, kind: driver.KindText, parent: root,
		frame: driver.Bounds{Size: driver.Size{Width: 380, Height: 200}},
		style: visible, props: driver.ViewProps{Selectable: driver.SelectableOn},
	}
	responder := &view{
		id: 3, kind: driver.KindView, parent: root,
		frame: driver.Bounds{Origin: driver.Point{X: 380}, Size: driver.Size{Width: 20, Height: 200}},
		style: visible, props: driver.ViewProps{TouchResponder: true},
	}
	root.children = []*view{text, responder}
	w := &window{root: 1, views: []*view{nil, root, text, responder}}

	if area, _ := w.areaAt(driver.Point{X: 390, Y: 100}); area != nil {
		t.Fatalf("areaAt over touch responder = %v, want nil", area)
	}
	if area, _ := w.areaAt(driver.Point{X: 100, Y: 100}); area != root {
		t.Fatalf("areaAt over text = %v, want root %v", area, root)
	}

	panel := &view{id: 5, kind: driver.KindView, style: visible, props: driver.ViewProps{TouchResponder: true}}
	label := &view{id: 6, kind: driver.KindText, parent: panel, style: visible, props: driver.ViewProps{Selectable: driver.SelectableOn}}
	if label.selects() {
		t.Fatal("selectable text inside a touch responder selects")
	}
	panel.props.TouchResponder = false
	if !label.selects() {
		t.Fatal("selectable text outside a touch responder does not select")
	}
}

func TestTouchResponderBlocksWindowDrag(t *testing.T) {
	visible := driver.ViewStyle{Opacity: 1}
	root := &view{
		id: 1, kind: driver.KindView,
		frame: driver.Bounds{Size: driver.Size{Width: 400, Height: 200}},
		style: visible, props: driver.ViewProps{WindowDrag: driver.WindowDragOn},
	}
	responder := &view{
		id: 2, kind: driver.KindView, parent: root,
		frame: driver.Bounds{Origin: driver.Point{X: 380}, Size: driver.Size{Width: 20, Height: 200}},
		style: visible, props: driver.ViewProps{TouchResponder: true},
	}
	root.children = []*view{responder}
	w := &window{root: 1, views: []*view{nil, root, responder}}

	if w.beginWindowDrag(1, 0, driver.Point{X: 390, Y: 100}) {
		t.Fatal("beginWindowDrag over touch responder = true, want false")
	}
}
