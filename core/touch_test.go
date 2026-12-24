package core

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// finger reports finger 0 at p in phase at time ms.
func finger(phase GesturePhase, p Point, ms int) driver.Event {
	return driver.Event{Kind: driver.EventTouch, Phase: phase, Time: time.Duration(ms) * time.Millisecond,
		Touches: []Touch{{ID: 0, PagePosition: p, Changed: true}}}
}

func TestTouchesReachTheViewsAroundTheFinger(t *testing.T) {
	var heard []string
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{TestID: "outer", Style: Style{Padding: All(20)},
			OnTouch: func(e TouchEvent) {
				heard = append(heard, fmt.Sprintf("outer %v %v", e.Phase, e.Touches[0].Position))
			},
			Children: []Node{View{TestID: "inner", Style: Style{Height: Pt(50)},
				OnTouch: func(e TouchEvent) {
					heard = append(heard, fmt.Sprintf("inner %v %v", e.Phase, e.Touches[0].Position))
				}}}}
	})
	h.commit()
	if !h.find("inner").events().Has(driver.EventTouch) {
		t.Fatal("a view with OnTouch does not report touches")
	}
	h.tree.Dispatch(finger(GestureBegan, Point{X: 30, Y: 40}, 0))
	h.tree.Dispatch(finger(GestureEnded, Point{X: 35, Y: 40}, 10))
	want := []string{"inner 1 {10 20}", "outer 1 {30 40}", "inner 3 {15 20}", "outer 3 {35 40}"}
	if !slices.Equal(heard, want) {
		t.Fatalf("heard %q, want %q", heard, want)
	}
	if !(driver.Event{Kind: driver.EventTouch, Phase: GestureChanged}).Mergeable() || (driver.Event{Kind: driver.EventTouch, Phase: GestureEnded}).Mergeable() {
		t.Fatal("only touch moves merge")
	}
}

func TestViewPropsReportTouchResponders(t *testing.T) {
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{Children: []Node{
			View{TestID: "responder", Responder: &Responder{Claims: []TouchClaim{{}}}},
			View{TestID: "observer", OnTouch: func(TouchEvent) {}},
			View{TestID: "empty", Responder: &Responder{}},
		}}
	})
	h.commit()
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"responder", true},
		{"observer", false},
		{"empty", false},
	} {
		if got := h.find(tc.id).props.TouchResponder; got != tc.want {
			t.Errorf("%s TouchResponder = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestTheResponderIsNegotiatedAsReactNativeDoes(t *testing.T) {
	var log []string
	responder := func(name string, claims []TouchClaim) *Responder {
		say := func(what string) func(ResponderEvent) {
			return func(e ResponderEvent) { log = append(log, fmt.Sprintf("%s %s %v", name, what, e.Gesture.Delta)) }
		}
		return &Responder{Claims: claims, OnGrant: say("grant"), OnReject: say("reject"), OnMove: say("move"),
			OnRelease: say("release"), OnTerminate: say("terminate")}
	}
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		// The list claims a move of more than 10 points before the row
		// inside it, which claims the touches as they start.
		far := func(e ResponderEvent) bool { return e.Gesture.Delta.Y > 10 }
		return View{TestID: "list", Responder: responder("list", []TouchClaim{{OnMove: true, Capture: true, Ask: far}}),
			Children: []Node{View{TestID: "row", Style: Style{Height: Pt(50), Active: &Style{Opacity: Alpha(0.5)}},
				Responder: responder("row", []TouchClaim{{}})}}}
	})
	h.commit()
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	if h.find("row").states&statePressed == 0 {
		t.Error("the responder is not held pressed")
	}
	h.tree.Dispatch(finger(GestureChanged, Point{X: 20, Y: 25}, 16))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 20, Y: 40}, 32))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 20, Y: 50}, 48))
	h.tree.Dispatch(finger(GestureEnded, Point{X: 20, Y: 50}, 64))
	want := []string{
		"row grant {0 0}", "row move {0 5}",
		"row terminate {0 20}", "list grant {0 0}", "list move {0 0}",
		"list move {0 10}", "list release {0 10}",
	}
	if !slices.Equal(log, want) {
		t.Fatalf("log %q\nwant %q", log, want)
	}
	b := h.commit()
	var blocks []NodeID
	for _, it := range b.Items {
		if it.Kind == driver.ItemBlockNative {
			blocks = append(blocks, it.ID)
		}
	}
	if !slices.Equal(blocks, []NodeID{h.find("row").id, h.find("list").id, 0}) {
		t.Fatalf("blocks %v", blocks)
	}
	if h.find("row").states&statePressed != 0 || h.find("list").states&statePressed != 0 {
		t.Error("a view stays pressed after the touches ended")
	}
}

func TestAResponderThatKeepsTheTouchesRejectsAClaim(t *testing.T) {
	var log []string
	say := func(what string) func(ResponderEvent) { return func(ResponderEvent) { log = append(log, what) } }
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{Responder: &Responder{Claims: []TouchClaim{{OnMove: true, Capture: true}}, OnGrant: say("outer grant"),
			OnReject: say("outer reject")},
			Children: []Node{View{Style: Style{Height: Pt(50)}, Responder: &Responder{Claims: []TouchClaim{{}}, Keep: true,
				OnGrant: say("inner grant"), OnTerminate: say("inner terminate")}}}}
	})
	h.commit()
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 20, Y: 40}, 16))
	if want := []string{"inner grant", "outer reject"}; !slices.Equal(log, want) {
		t.Fatalf("log %q, want %q", log, want)
	}
}

// A platform may lose the end of a touch, such as a button let go outside the
// window: the next press is a touch of its own and ends nothing.
func TestAPressEndsAResponderWhoseReleaseWasLost(t *testing.T) {
	var log []string
	say := func(what string) func(ResponderEvent) {
		return func(ResponderEvent) { log = append(log, what) }
	}
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{Children: []Node{
			View{TestID: "handle", Style: Style{Height: Pt(50)}, Responder: &Responder{Claims: []TouchClaim{{OnMove: true}}, Keep: true,
				OnGrant: say("grant"), OnStart: say("start"), OnMove: say("move"), OnRelease: say("release"), OnTerminate: say("terminate")}},
			View{Style: Style{Height: Pt(50)}, OnTouch: func(e TouchEvent) { log = append(log, fmt.Sprintf("below %v", e.Phase)) }}}}
	})
	h.commit()
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 20, Y: 60}, 16))
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 70}, 900))
	h.tree.Dispatch(finger(GestureEnded, Point{X: 20, Y: 70}, 950))
	if want := []string{"grant", "move", "terminate", "below 1", "below 3"}; !slices.Equal(log, want) {
		t.Fatalf("log = %q, want %q", log, want)
	}
	if h.find("handle").states&statePressed != 0 {
		t.Fatal("the handle is still held pressed")
	}
}

func TestAViewWhosePanActivatesBecomesTheResponder(t *testing.T) {
	var log []string
	say := func(what string) func(ResponderEvent) { return func(ResponderEvent) { log = append(log, what) } }
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{Responder: &Responder{Claims: []TouchClaim{{}}, OnGrant: say("outer grant"), OnTerminate: say("outer terminate")},
			Children: []Node{View{TestID: "slider", Style: Style{Height: Pt(50)},
				PanActivation: PanActivation{ActiveOffsetX: 10, FailOffsetY: 10},
				Responder: &Responder{Claims: []TouchClaim{{OnPan: true}, {}}, OnGrant: say("slider grant"),
					OnRelease: say("slider release")}}}}
	})
	h.commit()
	slider := h.find("slider")
	if !slider.events().Has(driver.EventPan) || slider.props.PanActivation.ActiveOffsetX != 10 {
		t.Fatal("a view claiming on its pan does not follow pans")
	}
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 35, Y: 20}, 16))
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureBegan, Point: Point{X: 15, Y: 0}})
	h.tree.Dispatch(finger(GestureEnded, Point{X: 40, Y: 20}, 32))
	want := []string{"outer grant", "outer terminate", "slider grant", "slider release"}
	if !slices.Equal(log, want) {
		t.Fatalf("log %q, want %q", log, want)
	}
}

func TestCaptureRunsFirstAndAResponderMayLetNativeDragsGo(t *testing.T) {
	var heard []string
	note := func(s string, stop bool) func(TouchEvent) {
		return func(e TouchEvent) {
			heard = append(heard, s)
			if stop {
				e.StopPropagation()
			}
		}
	}
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{OnTouchCapture: note("outer capture", false), OnTouch: note("outer", false),
			Children: []Node{View{TestID: "inner", Style: Style{Height: Pt(50)}, OnTouchCapture: note("inner capture", false),
				OnTouch:   note("inner", true),
				Responder: &Responder{Claims: []TouchClaim{{}}, BlockNative: func(ResponderEvent) bool { return false }}}}}
	})
	h.commit()
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	if want := []string{"outer capture", "inner capture", "inner"}; !slices.Equal(heard, want) {
		t.Errorf("heard %q, want %q", heard, want)
	}
	for _, it := range h.commit().Items {
		if it.Kind == driver.ItemBlockNative && it.ID != 0 {
			t.Error("a responder whose BlockNative says no blocked the scroll views")
		}
	}
}

func blockNativeIDs(b *driver.MountBatch) []NodeID {
	var ids []NodeID
	for _, it := range b.Items {
		if it.Kind == driver.ItemBlockNative {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func TestResponderDiscardMidDragClearsStateAndEmitsUnblock(t *testing.T) {
	for _, finish := range []struct {
		name   string
		events []driver.Event
	}{
		{
			name: "move_then_end",
			events: []driver.Event{
				finger(GestureChanged, Point{X: 25, Y: 25}, 16),
				finger(GestureEnded, Point{X: 30, Y: 25}, 32),
			},
		},
		{
			name: "cancel",
			events: []driver.Event{
				finger(GestureCancelled, Point{X: 25, Y: 25}, 16),
			},
		},
	} {
		t.Run(finish.name, func(t *testing.T) {
			var visible *Signal[bool]
			var log []string
			var outerPhases []TouchPhase
			say := func(what string) func(ResponderEvent) {
				return func(ResponderEvent) { log = append(log, what) }
			}
			h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
				visible = NewSignal(cx, true)
				return View{
					TestID: "outer",
					OnTouch: func(e TouchEvent) {
						outerPhases = append(outerPhases, e.Phase)
					},
					Children: []Node{
						Show{When: visible.Get, Then: func(*Scope) Node {
							return View{
								TestID: "child",
								Style:  Style{Height: Pt(50)},
								Responder: &Responder{
									Claims:      []TouchClaim{{}},
									OnGrant:     say("grant"),
									OnStart:     say("start"),
									OnMove:      say("move"),
									OnEnd:       say("end"),
									OnRelease:   say("release"),
									OnTerminate: say("terminate"),
								},
							}
						}},
					},
				}
			})
			h.commit()
			child := h.find("child")
			outer := h.find("outer")

			h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
			if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{child.id}) {
				t.Fatalf("blocks after grant = %v, want [%d]", got, child.id)
			}
			if h.tree.touches.responder != child || h.tree.touches.blocking != child {
				t.Fatalf("expected child as active responder and blocking node")
			}

			// Unmount and commit the active responder mid-drag.
			visible.Set(false)
			discardBatch := h.commit()
			if got := blockNativeIDs(discardBatch); !slices.Equal(got, []NodeID{0}) {
				t.Fatalf("blocks on discard commit = %v, want [0]", got)
			}
			if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
				t.Fatalf("responder=%v blocking=%v after discard, want nil", h.tree.touches.responder, h.tree.touches.blocking)
			}
			if got := h.tree.touches.paths[0]; !slices.Equal(got, []*node{outer}) {
				t.Fatalf("touch path after discard = %v, want [outer]", got)
			}

			// Subsequent touch events must not panic or invoke discarded responder callbacks.
			logBefore := len(log)
			for _, ev := range finish.events {
				h.tree.Dispatch(ev)
			}
			if len(log) != logBefore {
				t.Fatalf("discarded responder received callbacks: %v", log[logBefore:])
			}
			if len(h.tree.touches.last.Touches) != 0 {
				t.Fatalf("s.last was not cleared after touch finished: %+v", h.tree.touches.last)
			}
			if len(outerPhases) != 1+len(finish.events) {
				t.Fatalf("outer heard %v, want %d touch phases", outerPhases, 1+len(finish.events))
			}
		})
	}
}

func TestTouchResponderDeadOwnerGuardReleasesWithoutPanic(t *testing.T) {
	var childScope *Scope
	var log []string
	say := func(what string) func(ResponderEvent) {
		return func(ResponderEvent) { log = append(log, what) }
	}
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{TestID: "outer", Children: []Node{
			Show{When: func() bool { return true }, Then: func(inner *Scope) Node {
				childScope = inner
				return View{
					TestID: "child",
					Style:  Style{Height: Pt(50)},
					Responder: &Responder{
						Claims:      []TouchClaim{{}},
						OnGrant:     say("grant"),
						OnMove:      say("move"),
						OnEnd:       say("end"),
						OnRelease:   say("release"),
						OnTerminate: say("terminate"),
					},
				}
			}},
		}}
	})
	h.commit()
	child := h.find("child")

	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{child.id}) {
		t.Fatalf("blocks after grant = %v, want [%d]", got, child.id)
	}

	// Dispose the child's scope directly (without discard): alive() becomes false
	// so touched()'s guard must release responder and emit ItemBlockNative{ID: 0}.
	childScope.Dispose()

	h.tree.Dispatch(finger(GestureChanged, Point{X: 25, Y: 20}, 16))
	if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
		t.Fatalf("dead responder was not released: responder=%v blocking=%v", h.tree.touches.responder, h.tree.touches.blocking)
	}
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{0}) {
		t.Fatalf("blocks after dead responder guard = %v, want [0]", got)
	}
	h.tree.Dispatch(finger(GestureEnded, Point{X: 30, Y: 20}, 32))
	h.tree.Dispatch(finger(GestureCancelled, Point{X: 30, Y: 20}, 48))
	if !slices.Equal(log, []string{"grant"}) {
		t.Fatalf("log = %v, want [grant]", log)
	}

	// Also verify the nil r.responder guard directly on a released node.
	released := &node{deleted: true, nodeExtra: &zeroExtra}
	h.tree.touches.responder = released
	h.tree.touches.blocking = released
	h.tree.Dispatch(finger(GestureChanged, Point{X: 25, Y: 20}, 64))
	if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
		t.Fatalf("released responder was not cleared: responder=%v blocking=%v", h.tree.touches.responder, h.tree.touches.blocking)
	}
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{0}) {
		t.Fatalf("blocks after released responder guard = %v, want [0]", got)
	}
}

func TestPanClaimAfterEndedTouchAndOnPanFinishDoesNotStick(t *testing.T) {
	var log []string
	say := func(what string) func(ResponderEvent) {
		return func(ResponderEvent) { log = append(log, what) }
	}
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return View{
			TestID:        "slider",
			Style:         Style{Height: Pt(50)},
			PanActivation: PanActivation{ActiveOffsetX: 10, FailOffsetY: 10},
			Responder: &Responder{
				Claims:      []TouchClaim{{OnPan: true}},
				OnGrant:     say("grant"),
				OnRelease:   say("release"),
				OnTerminate: say("terminate"),
			},
		}
	})
	h.commit()
	slider := h.find("slider")

	// 1. A touch ends, then EventPan arrives: s.last was cleared so pan must not claim or stick.
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 0))
	h.tree.Dispatch(finger(GestureEnded, Point{X: 25, Y: 20}, 16))
	if len(h.tree.touches.last.Touches) != 0 {
		t.Fatalf("s.last not cleared after TouchEnd: %+v", h.tree.touches.last)
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureBegan, Point: Point{X: 15, Y: 0}})
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureEnded, Point: Point{X: 25, Y: 0}})
	if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
		t.Fatalf("pan after ended touch stuck state: responder=%v blocking=%v", h.tree.touches.responder, h.tree.touches.blocking)
	}
	if got := blockNativeIDs(h.commit()); len(got) != 0 {
		t.Fatalf("unexpected ItemBlockNative after pan on ended touch: %v", got)
	}
	if len(log) != 0 {
		t.Fatalf("unexpected responder callbacks after ended touch: %v", log)
	}

	// 2. Active touch + EventPan(GestureBegan) -> EventPan(GestureEnded) without trailing TouchEnd releases responder and blocking.
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 32))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 35, Y: 20}, 48))
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureBegan, Point: Point{X: 15, Y: 0}})
	if h.tree.touches.responder != slider || h.tree.touches.blocking != slider {
		t.Fatalf("pan activation did not grant responder/blocking")
	}
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{slider.id}) {
		t.Fatalf("blocks after pan grant = %v, want [%d]", got, slider.id)
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureEnded, Point: Point{X: 40, Y: 20}})
	if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
		t.Fatalf("responder/blocking stuck after EventPan(GestureEnded): responder=%v blocking=%v", h.tree.touches.responder, h.tree.touches.blocking)
	}
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{0}) {
		t.Fatalf("blocks after pan GestureEnded = %v, want [0]", got)
	}
	// A trailing TouchEnd after pan already ended must not double-fire OnRelease.
	h.tree.Dispatch(finger(GestureEnded, Point{X: 40, Y: 20}, 64))
	if want := []string{"grant", "release"}; !slices.Equal(log, want) {
		t.Fatalf("log after GestureEnded = %v, want %v", log, want)
	}

	// 3. EventPan(GestureCancelled) releases responder/blocking and invokes OnTerminate.
	log = log[:0]
	h.tree.Dispatch(finger(GestureBegan, Point{X: 20, Y: 20}, 80))
	h.tree.Dispatch(finger(GestureChanged, Point{X: 35, Y: 20}, 96))
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureBegan, Point: Point{X: 15, Y: 0}})
	h.commit()
	h.tree.Dispatch(driver.Event{Kind: driver.EventPan, ID: slider.id, Phase: GestureCancelled, Point: Point{X: 35, Y: 20}})
	if h.tree.touches.responder != nil || h.tree.touches.blocking != nil {
		t.Fatalf("responder/blocking stuck after EventPan(GestureCancelled): responder=%v blocking=%v", h.tree.touches.responder, h.tree.touches.blocking)
	}
	if got := blockNativeIDs(h.commit()); !slices.Equal(got, []NodeID{0}) {
		t.Fatalf("blocks after pan GestureCancelled = %v, want [0]", got)
	}
	if want := []string{"grant", "terminate"}; !slices.Equal(log, want) {
		t.Fatalf("log after GestureCancelled = %v, want %v", log, want)
	}
}
