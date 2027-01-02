package base_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A hidden scrollbar in hover mode takes no presses: with nothing to
// scroll it must not stand between the pointer and what is under it.
func TestHoverScrollbarWithoutContentTakesNoPresses(t *testing.T) {
	var presses string
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		fill := core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0)}
		return core.View{Style: core.Style{Width: core.Pt(200), Height: core.Pt(200)}, Children: []core.Node{
			core.View{TestID: "under", Style: fill, OnPress: func(core.PressEvent) { presses += "under" }},
			base.Scrollbar{TestID: "bar", Mode: func() base.ScrollbarMode { return base.ScrollbarHover }, Style: fill},
		}}
	}, nsgotest.Size(200, 200), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	app.PressAt("id:bar", core.Point{X: 100, Y: 100})
	if presses != "under" {
		t.Fatalf("presses = %q, want under", presses)
	}
	if p := app.Find("id:bar").Props.PointerEvents; p != core.PointerEventsNone {
		t.Fatalf("the hidden bar takes pointer input: %v", p)
	}
}

func TestHoverScrollbarReappearsAtEdge(t *testing.T) {
	scroll := new(core.Ref)
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return core.View{TestID: "pane", Style: core.Style{Width: core.Pt(200), Height: core.Pt(200)}, Children: []core.Node{
			core.Scroll{Ref: scroll, TestID: "content", HideIndicator: true, Style: core.Style{FlexGrow: 1},
				Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(1000)}}}},
			base.Scrollbar{TestID: "bar", Scroll: func() *core.Ref { return scroll },
				Mode:   func() base.ScrollbarMode { return base.ScrollbarHover },
				Motion: func() base.ScrollbarMotion { return base.ScrollbarMotion{Idle: 800, Enter: 120, Exit: 240} },
				Style:  core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Right: core.Pt(0), Width: core.Pt(12)}},
		}}
	}, nsgotest.Size(200, 200), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop}))
	check := func(want float32) {
		t.Helper()
		if got := app.Find("id:bar").Animated.Opacity; got != want {
			t.Fatalf("scrollbar opacity = %v, want %v", got, want)
		}
	}
	app.Settle()
	check(0)
	edge := core.Point{X: 194, Y: 20}
	app.HoverAt("pane", edge)
	app.Advance(200 * time.Millisecond)
	check(1)
	app.Hover("pane")
	app.Advance(1200 * time.Millisecond)
	check(0)
	app.HoverAt("pane", edge)
	app.Advance(200 * time.Millisecond)
	check(1)
	app.DragAt("pane", edge, core.Point{Y: 100})
	if got := app.Find("content").Offset.Y; got <= 400 {
		t.Fatalf("thumb drag scrolled to %v, want past 400", got)
	}
}

func TestHoverScrollbarPinnedTrack(t *testing.T) {
	var presses int
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		base.SetScrollbarTheme(cx, &base.ScrollbarTheme{
			Mode:   base.ScrollbarHover,
			Motion: base.ScrollbarMotion{Idle: 200},
			Horizontal: &base.ScrollbarLook{Label: "Horizontal bar", Style: core.Style{
				Position: core.Absolute, Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Height: core.Pt(12),
			}},
		})
		return core.Scroll{TestID: "list", Horizontal: true,
			Style:    core.Style{Width: core.Pt(200), Height: core.Pt(200)},
			Behavior: core.ScrollBehavior{ScrollbarInset: core.Edges{Left: 30, Top: 20, Bottom: 10}},
			Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(1000), Height: core.Pt(200)},
				OnPress: func(core.PressEvent) { presses++ }}},
		}
	}, nsgotest.Size(200, 200), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop}))
	app.Scroll("list", 500)
	app.Advance(time.Second)
	edge := core.Point{X: 160, Y: 184}
	app.PressAt("list", edge)
	if presses != 1 {
		t.Fatal("a faded bar intercepted a press on the content")
	}
	app.HoverAt("list", core.Point{X: 20, Y: 184})
	bar := app.Find("label:Horizontal bar")
	if bar.Animated.Opacity != 0 {
		t.Fatal("hover in the inset revealed the bar")
	}
	app.HoverAt("list", edge)
	app.Advance(time.Second)
	if bar.Animated.Opacity != 1 {
		t.Fatal("the pinned bar did not stay visible under the pointer")
	}
	app.HoverOut()
	app.Advance(time.Second)
	if bar.Animated.Opacity != 0 {
		t.Fatal("the bar stayed visible after the pointer left the window")
	}
}
