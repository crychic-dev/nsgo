package core

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestOverlayOpensAtTranslatedAnchor(t *testing.T) {
	var anchor, field Ref
	var positions []OverlayPosition
	var outside int
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		x := Resist(NewAnimatedValue(cx, -200), -300, 0, 400)
		y := Interpolate(NewAnimatedValue(cx, 4), Interpolation{Input: []float64{0, 4}, Output: []float64{0, -40}})
		return View{Children: []Node{
			View{Style: Style{Position: Absolute, Left: Pt(280), Top: Pt(90),
				Animated: &AnimatedStyle{TranslateX: x, TranslateY: Constant(0)}},
				Children: []Node{View{Ref: &anchor, Style: Style{Width: Pt(60), Height: Pt(20),
					Animated: &AnimatedStyle{TranslateY: y}}}}},
			Overlay{Anchor: &anchor, Placement: PlaceBottom, Align: AlignStart, TestID: "popup",
				OnPosition:     func(p OverlayPosition) { positions = append(positions, p) },
				OnPressOutside: func(Point) { outside++ },
				Children:       []Node{Input{Ref: &field, Style: Style{Width: Pt(80), Height: Pt(30)}}}},
		}}
	})
	first := h.commit()
	popup := h.find("popup")
	if !popup.hidden || len(positions) != 0 {
		t.Fatalf("popup shown before the translations were read: %v, positions %v", popup.frame, positions)
	}
	var replies []driver.Event
	animator := driver.NewAnimator(func(e driver.Event) { replies = append(replies, e) })
	for _, it := range first.Items {
		animator.Apply(it.Animation())
	}
	if len(replies) != 2 {
		t.Fatalf("animation replies = %v, want one for each translated axis", replies)
	}
	field.Focus()
	h.tree.Dispatch(replies[0])
	if b := h.commit(); !popup.hidden || command(b, driver.ItemFocus) != nil || len(positions) != 0 {
		t.Fatal("the first read alone placed the overlay or focused its field")
	}
	h.tree.Dispatch(replies[1])
	b := h.commit()
	if want := (Point{X: 80, Y: 70}); popup.hidden || popup.frame.Origin != want ||
		len(positions) != 1 || positions[0].Bounds.Origin != want {
		t.Fatalf("popup hidden=%t frame=%v positions=%v, want shown at %v", popup.hidden, popup.frame, positions, want)
	}
	if focus := command(b, driver.ItemFocus); focus == nil || focus.ID != field.n.id {
		t.Fatal("the popup's field did not receive focus at placement")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 85, Y: 55}})
	if outside != 0 {
		t.Fatal("a press on the visible anchor counted as outside")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 285, Y: 95}})
	if outside != 1 {
		t.Fatal("a press at the anchor's layout position did not count as outside")
	}
}

func TestOverlayAnchorUsesItsTranslatedHost(t *testing.T) {
	var outside int
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		shift := NewAnimatedValue(cx, 100)
		return View{TestID: "host", Style: Style{Width: Pt(200), Height: Pt(200),
			Animated: &AnimatedStyle{TranslateX: shift}}, Children: []Node{
			Func(func(cx *Scope) Node {
				cx.Confine()
				var anchor Ref
				return Group{
					View{Ref: &anchor, Style: Style{Width: Pt(60), Height: Pt(20)}},
					Overlay{Anchor: &anchor, Placement: PlaceBottom, Align: AlignStart, TestID: "popup",
						Style: Style{Width: Pt(80), Height: Pt(30)}, OnPressOutside: func(Point) { outside++ }},
				}
			}),
		}}
	})
	b := h.commit()
	popup := h.find("popup")
	if popup.hoist.host != h.find("host") {
		t.Fatal("popup was not confined to its translated host")
	}
	replies := 0
	animator := driver.NewAnimator(func(e driver.Event) { replies++; h.tree.Dispatch(e) })
	for _, it := range b.Items {
		animator.Apply(it.Animation())
	}
	h.commit()
	if replies != 1 || popup.hidden || popup.frame.Origin != (Point{Y: 20}) {
		t.Fatalf("replies=%d hidden=%t frame=%v, want one read and placement below the anchor in its host", replies, popup.hidden, popup.frame)
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 105, Y: 5}})
	if outside != 0 {
		t.Fatal("a press on the anchor was outside its translated host")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 170, Y: 5}})
	if outside != 1 {
		t.Fatal("a press to the right of the anchor did not count as outside")
	}
}

func TestHiddenOverlaySamplesAnchorWhenShown(t *testing.T) {
	var anchor Ref
	var shift *AnimatedValue
	var shown *Signal[bool]
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		shift = NewAnimatedValue(cx, 100)
		shown = NewSignal(cx, false)
		return View{Children: []Node{
			View{Style: Style{Width: Pt(60), Height: Pt(20), Animated: &AnimatedStyle{TranslateX: shift}},
				Children: []Node{View{Ref: &anchor, Style: Style{Width: Pt(60), Height: Pt(20)}}}},
			Overlay{Anchor: &anchor, Placement: PlaceBottom, Align: AlignStart, TestID: "tooltip",
				Style: Style{Width: Pt(80), Height: Pt(30)},
				StyleFunc: func() Style {
					if !shown.Get() {
						return Style{Display: DisplayNone}
					}
					return Style{}
				}},
		}}
	})
	var replies []driver.Event
	animator := driver.NewAnimator(func(e driver.Event) { replies = append(replies, e) })
	apply := func(b *driver.MountBatch) int {
		replies = replies[:0]
		if b != nil {
			for _, it := range b.Items {
				animator.Apply(it.Animation())
			}
		}
		for _, e := range replies {
			h.tree.Dispatch(e)
		}
		return len(replies)
	}

	// Hidden at mount: no translation read should be issued.
	if n := apply(h.commit()); n != 0 {
		t.Fatalf("hidden overlay issued %d animation reads at mount, want 0", n)
	}
	tooltip := h.find("tooltip")
	if !tooltip.hidden {
		t.Fatal("hidden overlay was shown at mount")
	}

	// Translation settles to 0 before the overlay is shown.
	shift.Set(0)
	shown.Set(true)
	if n := apply(h.commit()); n != 1 {
		t.Fatalf("showing hidden overlay issued %d animation reads, want 1", n)
	}
	if !tooltip.hidden {
		t.Fatal("overlay became visible before its opening read completed")
	}
	h.commit()
	if want := (Point{X: 0, Y: 20}); tooltip.hidden || tooltip.frame.Origin != want {
		t.Fatalf("tooltip hidden=%t frame=%v, want shown at %v", tooltip.hidden, tooltip.frame, want)
	}

	// Hide, move the anchor again, and reopen: it must read the new offset.
	shown.Set(false)
	if n := apply(h.commit()); n != 0 {
		t.Fatalf("hiding overlay issued %d animation reads, want 0", n)
	}
	shift.Set(60)
	shown.Set(true)
	if n := apply(h.commit()); n != 1 {
		t.Fatalf("reopening overlay issued %d animation reads, want 1", n)
	}
	h.commit()
	if want := (Point{X: 60, Y: 20}); tooltip.hidden || tooltip.frame.Origin != want {
		t.Fatalf("reopened tooltip hidden=%t frame=%v, want shown at %v", tooltip.hidden, tooltip.frame, want)
	}
}

func TestOverlayResamplesAnchorOnRelayout(t *testing.T) {
	var anchor Ref
	var shift *AnimatedValue
	var height *Signal[Points]
	var outside int
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		shift = NewAnimatedValue(cx, 100)
		height = NewSignal(cx, Points(30))
		return View{Children: []Node{
			View{Style: Style{Width: Pt(60), Height: Pt(20), Animated: &AnimatedStyle{TranslateX: shift}},
				Children: []Node{View{Ref: &anchor, Style: Style{Width: Pt(60), Height: Pt(20)}}}},
			Overlay{Anchor: &anchor, Placement: PlaceBottom, Align: AlignStart, TestID: "popup",
				Style:          Style{Width: Pt(80)},
				StyleFunc:      func() Style { return Style{Height: Pt(height.Get())} },
				OnPressOutside: func(Point) { outside++ }},
		}}
	})
	var replies []driver.Event
	animator := driver.NewAnimator(func(e driver.Event) { replies = append(replies, e) })
	apply := func(b *driver.MountBatch) int {
		replies = replies[:0]
		if b != nil {
			for _, it := range b.Items {
				animator.Apply(it.Animation())
			}
		}
		for _, e := range replies {
			h.tree.Dispatch(e)
		}
		return len(replies)
	}

	popup := h.find("popup")
	if n := apply(h.commit()); n != 1 {
		t.Fatalf("opening issued %d reads, want 1", n)
	}
	h.commit()
	if want := (Point{X: 100, Y: 20}); popup.hidden || popup.frame.Origin != want {
		t.Fatalf("initial popup hidden=%t frame=%v, want %v", popup.hidden, popup.frame, want)
	}

	// Anchor finishes sliding to 0, then a relayout occurs while the popup is open.
	shift.Set(0)
	height.Set(40)
	b := h.commit()
	if popup.hidden {
		t.Fatal("open overlay hid itself while refreshing its anchor sample")
	}
	if n := apply(b); n != 1 {
		t.Fatalf("relayout issued %d reads, want 1", n)
	}
	h.commit()
	if want := (Point{X: 0, Y: 20}); popup.hidden || popup.frame.Origin != want {
		t.Fatalf("resampled popup hidden=%t frame=%v, want %v", popup.hidden, popup.frame, want)
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 10, Y: 10}})
	if outside != 0 {
		t.Fatal("press on settled anchor counted as outside")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: popup.id, Point: Point{X: 110, Y: 10}})
	if outside != 1 {
		t.Fatal("press on old translated anchor position did not count as outside")
	}

	// A relayout with no change in translation must not trigger another layout or emit items.
	height.Set(50)
	if n := apply(h.commit()); n != 1 {
		t.Fatalf("second relayout issued %d reads, want 1", n)
	}
	if extra := h.tree.Commit(); extra != nil {
		t.Fatalf("unchanged resample caused an extra commit with %d items", len(extra.Items))
	}
}

func TestAnchoredOverlayFollowsVisibleScrollOffset(t *testing.T) {
	for _, tc := range []struct {
		name     string
		offset   Point
		animated bool
		want     Points
	}{
		{name: "immediate", offset: Point{Y: 20}, want: 100},
		{name: "clamped", offset: Point{X: 800, Y: 800}, want: 80},
		{name: "animated", offset: Point{Y: 40}, animated: true, want: 130},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var scroll, anchor Ref
			var moved *Signal[bool]
			h := newHost(t, Size{Width: 300, Height: 300}, func(cx *Scope) Node {
				moved = NewSignal(cx, false)
				return View{Children: []Node{
					Scroll{Ref: &scroll, Style: Style{Height: Pt(200)}, Children: []Node{
						View{StyleFunc: func() Style {
							if moved.Get() {
								return Style{Height: Pt(110)}
							}
							return Style{Height: Pt(100)}
						}},
						View{Ref: &anchor, Style: Style{Height: Pt(20)}},
						View{Style: Style{Height: Pt(120)}},
					}},
					Overlay{Anchor: &anchor, Placement: PlaceBottom, TestID: "popup",
						Style: Style{Width: Pt(80), Height: Pt(30)}},
				}}
			})
			h.commit()
			popup := h.find("popup")
			x := popup.frame.Origin.X
			scroll.ScrollTo(tc.offset, tc.animated)
			if tc.animated {
				moved.Set(true)
			}
			check := func(batch *driver.MountBatch, want Points) {
				t.Helper()
				i := slices.IndexFunc(batch.Items, func(it driver.MountItem) bool {
					return it.Kind == driver.ItemFrame && it.ID == popup.id
				})
				if i < 0 || batch.Items[i].Frame.Origin != (Point{X: x, Y: want}) {
					t.Fatalf("popup did not move to (%v, %v) in this batch; frame = %v", x, want, popup.frame)
				}
			}
			check(h.commit(), tc.want)
			if tc.animated {
				h.tree.Dispatch(driver.Event{Kind: driver.EventScroll, ID: scroll.n.id, Count: 1, Point: Point{Y: 6}})
				check(h.commit(), 124)
			}
		})
	}
}

func TestAnchoredOverlayFollowsListCompensationInTheSameBatch(t *testing.T) {
	var scroll, anchor Ref
	var keys *Signal[[]int]
	h := newHost(t, Size{Width: 300, Height: 500}, func(cx *Scope) Node {
		initial := make([]int, 100)
		for i := range initial {
			initial[i] = i
		}
		keys = NewSignalFunc(cx, initial, nil)
		return View{Children: []Node{
			List{Ref: &scroll, Style: Style{Height: Pt(400)}, EstimatedSize: 40,
				Count: func() int { return len(keys.Get()) }, Key: func(i int) any { return keys.Get()[i] },
				Row: func(cx *Scope, r ListRow) Node {
					return Dynamic(func(*Scope) Node {
						row := View{Style: Style{Height: Pt(40)}}
						if keys.Get()[r.Index()] == 30 {
							row.Ref = &anchor
						}
						return row
					})
				}},
			Overlay{Anchor: &anchor, Placement: PlaceBottom, TestID: "popup",
				Style: Style{Width: Pt(80), Height: Pt(30)}},
		}}
	})
	h.commit()
	h.tree.Dispatch(driver.Event{Kind: driver.EventScroll, ID: scroll.n.id, Point: Point{Y: 1000}})
	h.commit()
	popup := h.find("popup")
	before := popup.frame.Origin
	keys.Set(slices.Concat([]int{-5, -4, -3, -2, -1}, keys.Get()))
	b := h.commit()
	if !slices.ContainsFunc(b.Items, func(it driver.MountItem) bool {
		return it.Kind == driver.ItemScrollBy && it.ID == scroll.n.id && it.Point.Y == 200
	}) {
		t.Fatal("the prepend did not emit a 200 pt compensation")
	}
	for _, it := range slices.Backward(b.Items) {
		if it.Kind == driver.ItemFrame && it.ID == popup.id {
			if got := it.Frame.Origin; got != before {
				t.Fatalf("popup moved from %v to %v during List compensation", before, got)
			}
			break
		}
	}
}

// newOverlays runs app on a platform that opens no windows, as Android's: the first tree is the app's view, and the surfaces it opens commit on their own.
func newOverlays(t *testing.T, os OS, app func(cx *Scope) Node) *windows {
	w := &windows{t: t, items: map[uint32][]driver.MountItem{}}
	w.root = testRoot(RootOptions{Post: func(func()) {}, Clock: NewManualClock(time.Unix(0, 0))})
	w.app = NewTree(w.root, ApproxTextEngine{})
	w.app.SetEnvironment(Environment{OS: os})
	w.app.Mount(app)
	w.commit()
	return w
}

// denyOverlays is an Access that grants everything but AccessOverlay.
type denyOverlays struct{}

func (denyOverlays) Allows(req AccessRequest) bool { return req.Permission != AccessOverlay }
func (denyOverlays) WebHosts() []string            { return nil }

func TestOverlayPermission(t *testing.T) {
	var cx *Scope
	w := newOverlays(t, OSIOS, func(c *Scope) Node { cx = c; return View{} })
	got := OverlayGranted
	cx.OverlayPermission(func(p OverlayPermission) { got = p })
	w.commit()
	if got != OverlayUnavailable || len(w.take(0, driver.ItemOverlayPermission)) != 0 {
		t.Fatalf("off Android: %v", got)
	}

	w = newOverlays(t, OSAndroid, func(c *Scope) Node { cx = c; return View{} })
	cx.RequestOverlayPermission(func(p OverlayPermission) { got = p })
	w.commit()
	asked := w.take(0, driver.ItemOverlayPermission)
	if len(asked) != 1 || !asked[0].On {
		t.Fatalf("asked %+v", asked)
	}
	w.dispatch(0, driver.Event{Kind: driver.EventOverlayPermission, Count: asked[0].Count, Index: driver.OverlayGranted})
	if got != OverlayGranted {
		t.Fatalf("answered %v", got)
	}

	var denied *Window
	w = newOverlays(t, OSAndroid, func(c *Scope) Node {
		c.ProvideAccess(denyOverlays{})
		c.OverlayPermission(func(p OverlayPermission) { got = p })
		denied = c.OpenOverlay(OverlayOptions{}, nil)
		return View{}
	})
	if got != OverlayUnavailable || denied != nil || len(w.take(0, driver.ItemOverlayPermission)) != 0 {
		t.Errorf("under an Access without overlays: %v, %v", got, denied)
	}
}

func TestOverlaySurface(t *testing.T) {
	var cx *Scope
	var overlay *Window
	w := newOverlays(t, OSAndroid, func(c *Scope) Node {
		cx = c
		overlay = c.OpenOverlay(OverlayOptions{Frame: WindowFrame{X: 12, Y: 18, Move: true, Width: 240, Height: 120},
			Focusable: true, Accessible: true}, func(*Scope) Node { return Text{Content: "floating"} })
		return View{}
	})
	opened := w.take(0, driver.ItemOpenSurface)
	if len(opened) != 1 || opened[0].Surface().Kind != driver.SurfaceOverlay {
		t.Fatalf("opened %+v", opened)
	}
	cfg := opened[0].Surface()
	if cfg.Width != 240 || cfg.Height != 120 || cfg.Frame != (WindowFrame{X: 12, Y: 18, Move: true, Width: 240, Height: 120}) ||
		!cfg.Focusable || cfg.Passive || !cfg.Accessible || cfg.Hidden {
		t.Fatalf("config %+v", cfg)
	}
	if texts := w.texts(cfg.ID); len(texts) != 1 || texts[0] != "floating" {
		t.Fatalf("its tree shows %q", texts)
	}
	if again := cx.OpenOverlay(OverlayOptions{}, nil); again != nil {
		t.Error("a second overlay opened while one is open")
	}

	// Moving, hiding and showing are the window commands every surface takes.
	inside := w.app.Surfaces()[0]
	inside.root.SetWindowFrame(WindowFrame{X: 40, Y: 60, Move: true})
	overlay.Hide()
	overlay.Show()
	w.commit()
	var actions []driver.WindowAction
	for _, it := range w.take(cfg.ID, driver.ItemWindow) {
		actions = append(actions, it.Window().Action)
	}
	if len(actions) != 3 || actions[0] != driver.WindowSetFrame || actions[1] != driver.WindowHide || actions[2] != driver.WindowShow {
		t.Fatalf("window commands %v", actions)
	}

	overlay.Close()
	w.commit()
	if len(w.take(cfg.ID, driver.ItemWindow)) != 1 || !overlay.Closed() {
		t.Fatal("closing it sent no destroy")
	}
	if next := cx.OpenOverlay(OverlayOptions{Passive: true, Focusable: true}, nil); next == nil {
		t.Fatal("no overlay opens after the last closed")
	}
	w.commit()
	if cfg := w.take(0, driver.ItemOpenSurface)[0].Surface(); !cfg.Passive || cfg.Focusable || cfg.Width != 320 || cfg.Height != 180 || cfg.Frame.Move {
		t.Errorf("a passive overlay %+v", cfg)
	}
}

func TestOverlayEnds(t *testing.T) {
	var ends []OverlayEnd
	var overlay *Window
	w := newOverlays(t, OSAndroid, func(c *Scope) Node {
		overlay = c.OpenOverlay(OverlayOptions{OnEnd: func(e OverlayEnd) { ends = append(ends, e) }}, nil)
		return View{}
	})
	id := w.take(0, driver.ItemOpenSurface)[0].Surface().ID
	w.dispatch(id, driver.Event{Kind: driver.EventWindowEnded, Index: driver.OverlayEndRevoked})
	if !overlay.Closed() || len(ends) != 1 || ends[0] != OverlayEndRevoked || ends[0].String() != "revoked" {
		t.Fatalf("revoked: closed %v, ends %v", overlay.Closed(), ends)
	}
	if len(w.take(id, driver.ItemWindow)) != 1 {
		t.Error("the platform heard no destroy")
	}
	if len(w.app.Surfaces()) != 0 {
		t.Error("the engine kept the ended tree")
	}

	// The app closing it, or its owner going, is no end of the platform's.
	ends = nil
	var owner *Scope
	var shown *Signal[bool]
	w = newOverlays(t, OSAndroid, func(c *Scope) Node {
		shown = NewSignal(c, true)
		return Show{When: shown.Get, Then: func(cx *Scope) Node {
			owner = cx
			overlay = cx.OpenOverlay(OverlayOptions{OnEnd: func(e OverlayEnd) { ends = append(ends, e) }}, nil)
			return View{}
		}}
	})
	if overlay == nil || owner == nil {
		t.Fatal("no overlay opened")
	}
	shown.Set(false)
	w.commit()
	if !overlay.Closed() || len(ends) != 0 {
		t.Fatalf("its owner went: closed %v, ends %v", overlay.Closed(), ends)
	}
}

func TestOverlayLifecycle(t *testing.T) {
	var app, inside *Env
	var overlay *Window
	w := newOverlays(t, OSAndroid, func(c *Scope) Node {
		app = c.Env()
		overlay = c.OpenOverlay(OverlayOptions{Hidden: true}, func(cx *Scope) Node {
			inside = cx.Env()
			return View{}
		})
		return View{}
	})
	id := w.take(0, driver.ItemOpenSurface)[0].Surface().ID
	if overlay.Visible() || inside == nil {
		t.Fatalf("a hidden overlay: visible %v, its tree %v", overlay.Visible(), inside)
	}

	// The overlay shows and hides through Visible, and the platform hiding it tells it too.
	overlay.Show()
	w.commit()
	if !overlay.Visible() {
		t.Fatal("shown, it is not visible")
	}
	w.dispatch(id, driver.Event{Kind: driver.EventWindowHidden})
	if overlay.Visible() {
		t.Fatal("hidden by the platform, it is still visible")
	}

	// Its tree's lifecycle is its window's, apart from the app's view's.
	tree := w.app.Surfaces()[0]
	tree.SetEnvironment(Environment{OS: OSAndroid, Lifecycle: LifecycleInactive})
	w.commit()
	if inside.Lifecycle() != LifecycleInactive || app.Lifecycle() != LifecycleActive {
		t.Fatalf("without the focus: overlay %v, app %v", inside.Lifecycle(), app.Lifecycle())
	}
	tree.SetEnvironment(Environment{OS: OSAndroid, Lifecycle: LifecycleActive})
	w.commit()
	if inside.Lifecycle() != LifecycleActive {
		t.Fatalf("with the focus: %v", inside.Lifecycle())
	}
}

func TestExplicitScopeOwnsOverlay(t *testing.T) {
	var appScope *Scope
	var shown *Signal[bool]
	var overlay *Window
	w := newOverlays(t, OSAndroid, func(app *Scope) Node {
		appScope = app
		shown = NewSignal(app, true)
		return Show{When: shown.Get, Then: func(branch *Scope) Node {
			return View{
				TestID: "open",
				Style:  Style{Width: Pt(40), Height: Pt(20)},
				OnPress: func(PressEvent) {
					overlay = app.OpenOverlay(OverlayOptions{}, func(*Scope) Node { return Text{Content: "floating"} })
				},
			}
		}}
	})
	var btn NodeID
	for _, n := range w.app.nodes {
		if n != nil && n.props.TestID == "open" {
			btn = n.id
			break
		}
	}
	w.dispatch(0, driver.Event{Kind: driver.EventPress, ID: btn})
	if overlay == nil || overlay.Closed() {
		t.Fatal("overlay did not open")
	}
	shown.Set(false)
	w.commit()
	if overlay.Closed() {
		t.Fatal("overlay opened with app scope closed when button branch disposed")
	}
	appScope.Dispose()
	w.commit()
	if !overlay.Closed() {
		t.Fatal("overlay survived app scope disposal")
	}
	if appScope.OpenOverlay(OverlayOptions{}, nil) != nil {
		t.Fatal("OpenOverlay on a disposed scope returned a handle")
	}
}

// TestScenesShowTheMainView opens the scenes a platform connects beyond the app's first, as iPadOS does for each window the user opens: each is a tree of its own showing the main view, the scenes share the app's signals, and the platform ends one as the system discards it.
func TestScenesShowTheMainView(t *testing.T) {
	var shared *Signal[string]
	var built int
	root := func(cx *Scope) Node {
		built++
		return Text{ContentFunc: func() string { return shared.Get() }}
	}
	for _, test := range []struct {
		name string
		app  func(cx *Scope) Node
	}{
		{"root view", func(cx *Scope) Node {
			if shared == nil {
				shared = NewSignal(cx, "one")
			}
			return root(cx)
		}},
		{"main view", AppRoot(func(cx *Scope) {
			shared = NewSignal(cx, "one")
			cx.SetMainView(root)
		})},
	} {
		t.Run(test.name, func(t *testing.T) {
			shared, built = nil, 0
			w := newOverlays(t, OSIOS, test.app)
			w.dispatch(0, driver.Event{Kind: driver.EventOpenScene, Count: 7})
			opened := w.take(0, driver.ItemOpenSurface)
			if len(opened) != 1 || opened[0].Surface().Kind != driver.SurfaceScene || opened[0].Surface().Scene != 7 || opened[0].Surface().ID == 0 {
				t.Fatalf("opened %+v", opened)
			}
			id := opened[0].Surface().ID
			if built != 2 {
				t.Fatalf("the main view was built %d times, want once a scene", built)
			}
			if texts := w.texts(id); len(texts) != 1 || texts[0] != "one" {
				t.Fatalf("the scene shows %q", texts)
			}
			shared.Set("two")
			w.commit()
			for _, s := range []uint32{0, id} {
				if texts := w.texts(s); len(texts) == 0 || texts[len(texts)-1] != "two" {
					t.Fatalf("surface %d shows %q after the shared signal changed", s, texts)
				}
			}
			w.dispatch(id, driver.Event{Kind: driver.EventWindowEnded})
			if len(w.take(id, driver.ItemWindow)) != 1 || len(w.app.Surfaces()) != 0 {
				t.Fatal("ending the scene destroyed no tree")
			}
			if texts := w.texts(0); len(texts) == 0 || texts[len(texts)-1] != "two" {
				t.Fatalf("the first scene shows %q after the other ended", texts)
			}
		})
	}
}

// TestScenesOpenNoWindowsOnDesktops checks that a platform that opens the app's windows opens no tree for a scene: the app opens what it shows there.
func TestScenesOpenNoWindowsOnDesktops(t *testing.T) {
	w := newWindows(t, func(cx *Scope) { cx.SetMainView(func(*Scope) Node { return View{} }) })
	before := len(w.app.Surfaces())
	w.take(0, driver.ItemOpenSurface)
	w.dispatch(0, driver.Event{Kind: driver.EventOpenScene, Count: 1})
	if len(w.app.Surfaces()) != before || len(w.take(0, driver.ItemOpenSurface)) != 0 {
		t.Fatal("a scene opened a window where the app opens its own")
	}
}

// TestScenesInheritAppRootContext checks that additional scenes opened on iOS/iPadOS
// inherit Key.Provide values from the AppRoot scope, matching the first scene (#3450).
func TestScenesInheritAppRootContext(t *testing.T) {
	ctxKey := NewKey("scene-ctx", "")
	w := newOverlays(t, OSIOS, AppRoot(func(cx *Scope) {
		ctxKey.Provide(cx, "shared-app")
		cx.SetMainView(func(cx *Scope) Node {
			return Text{Content: ctxKey.Use(cx)}
		})
	}))
	if got := w.texts(0); !slices.Equal(got, []string{"shared-app"}) {
		t.Fatalf("first scene texts = %q, want [shared-app]", got)
	}
	w.dispatch(0, driver.Event{Kind: driver.EventOpenScene, Count: 2})
	opened := w.take(0, driver.ItemOpenSurface)
	if len(opened) != 1 {
		t.Fatalf("opened %d scenes, want 1", len(opened))
	}
	if got := w.texts(opened[0].Surface().ID); !slices.Equal(got, []string{"shared-app"}) {
		t.Fatalf("second scene texts = %q, want [shared-app]", got)
	}
}

// An overlay with no anchor and Centered sits in the middle of its host,
// along each axis its insets leave open.
func TestOverlayCentered(t *testing.T) {
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		return View{Children: []Node{
			Overlay{Centered: true, TestID: "middle", Style: Style{Width: Pt(100), Height: Pt(50)}},
			Overlay{Centered: true, TestID: "top", Style: Style{Top: Pt(10), Width: Pt(100), Height: Pt(50)}},
		}}
	})
	h.commit()
	if got := h.find("middle").frame.Origin; got != (Point{X: 150, Y: 125}) {
		t.Errorf("a centered overlay is at %v, want 150,125", got)
	}
	if got := h.find("top").frame.Origin; got != (Point{X: 150, Y: 10}) {
		t.Errorf("one with a top inset is at %v, want 150,10", got)
	}
}

// AnchorFunc moves an overlay to the anchor it returns, and an anchor
// gone leaves it in place reporting AnchorHidden.
func TestOverlayAnchorFuncAndHiddenAnchor(t *testing.T) {
	var a, b Ref
	var which *Signal[*Ref]
	var shown *Signal[bool]
	var positions []OverlayPosition
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		which, shown = NewSignal(cx, &a), NewSignal(cx, true)
		return View{Children: []Node{
			View{Ref: &a, Style: Style{Position: Absolute, Left: Pt(10), Top: Pt(10), Width: Pt(40), Height: Pt(20)}},
			Show{When: shown.Get, Then: func(*Scope) Node {
				return View{Ref: &b, Style: Style{Position: Absolute, Left: Pt(200), Top: Pt(100), Width: Pt(40), Height: Pt(20)}}
			}},
			Overlay{AnchorFunc: which.Get, Placement: PlaceBottom, Align: AlignStart, AlignOffset: 5, TestID: "popup",
				Style:      Style{Width: Pt(60), Height: Pt(30)},
				OnPosition: func(p OverlayPosition) { positions = append(positions, p) }},
		}}
	})
	h.commit()
	h.drain()
	if got := h.find("popup").frame.Origin; got != (Point{X: 15, Y: 30}) {
		t.Fatalf("against a, the popup is at %v, want 15,30 with its AlignOffset", got)
	}
	which.Set(&b)
	h.commit()
	h.drain()
	if got := h.find("popup").frame.Origin; got != (Point{X: 205, Y: 120}) {
		t.Fatalf("against b, the popup is at %v, want 205,120", got)
	}
	shown.Set(false)
	h.commit()
	h.drain()
	if got := h.find("popup").frame.Origin; got != (Point{X: 205, Y: 120}) {
		t.Errorf("with b gone the popup moved to %v", got)
	}
	if n := len(positions); n == 0 || !positions[n-1].AnchorHidden {
		t.Errorf("positions %+v, want the last to report its anchor hidden", positions)
	}
}

// A focusable overlay is a focus stop that hears keys, as a view is.
func TestOverlayTakesTheFocusAndKeys(t *testing.T) {
	var focused int
	h := newHost(t, Size{Width: 200, Height: 200}, func(cx *Scope) Node {
		return Overlay{TestID: "popup", Focusable: func() bool { return true }, Style: Style{Width: Pt(40), Height: Pt(40)},
			OnFocus: func() { focused++ }, OnKeyDown: func(KeyEvent) bool { return true }}
	})
	h.commit()
	popup := h.find("popup")
	if !popup.props.Focusable || !isNodeFocusStop(popup) {
		t.Fatal("a focusable overlay is no focus stop")
	}
	if !popup.events().Has(driver.EventKeyDown) {
		t.Fatal("an overlay with OnKeyDown does not hear keys")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventFocus, ID: popup.id})
	if focused != 1 {
		t.Errorf("OnFocus ran %d times, want once", focused)
	}
}

// A Cover overlay wider than its anchor aligns horizontally by Align and RTL,
// and stays within its host's margin.
func TestOverlayCoverAlignsWiderPopup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		anchorX Points
		align   Align
		rtl     bool
		wantX   Points
	}{
		{"start fits", 40, AlignStart, false, 40},
		{"start clamps at right edge", 340, AlignStart, false, 192},
		{"end aligns right edges", 300, AlignEnd, false, 150},
		{"end clamps at left edge", 20, AlignEnd, false, 8},
		{"center aligns centers", 175, AlignCenter, false, 100},
		{"rtl start aligns right edges", 300, AlignStart, true, 150},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var anchor, cover Ref
			h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
				shown := NewSignal(cx, false)
				return View{Style: Style{Width: Pt(400), Height: Pt(300)}, Children: []Node{
					View{Ref: &anchor, Style: Style{Position: Absolute, Left: Pt(tc.anchorX), Top: Pt(120), Width: Pt(50), Height: Pt(30), PhysicalEdges: PhysicalEdges{Inset: SideLeft}}},
					Overlay{TestID: "popup", Anchor: &anchor, Align: tc.align, Margin: 8, Cover: &cover, CoverShown: shown.Get,
						Style: Style{Width: Pt(200), Height: Pt(90)},
						Children: []Node{
							View{Ref: &cover, Style: Style{Position: Absolute, Top: Pt(30), Left: Pt(0), Right: Pt(0), Height: Pt(30)},
								OnLayout: func(Bounds) { shown.Set(true) }},
						}},
				}}
			})
			if tc.rtl {
				h.tree.SetEnvironment(Environment{RTL: true})
			}
			h.commit()
			h.drain()
			h.commit()
			got := h.find("popup").frame
			if got.Origin.X != tc.wantX {
				t.Fatalf("popup origin.X = %v (frame %v), want %v", got.Origin.X, got, tc.wantX)
			}
			if got.Origin.X < 8 || got.Origin.X+got.Size.Width > 392 {
				t.Fatalf("popup %v overflows viewport margin [8, 392]", got)
			}
		})
	}
}

func TestOverlayClosingPassesPressOutsideAndCancelThrough(t *testing.T) {
	var closing *Signal[bool]
	var lowerCancel, upperCancel, lowerOutside, upperOutside int
	h := newHost(t, Size{Width: 400, Height: 300}, func(cx *Scope) Node {
		closing = NewSignal(cx, false)
		return View{Style: Style{Width: Pt(400), Height: Pt(300)}, Children: []Node{
			Overlay{
				TestID:         "lower",
				Style:          Style{Position: Absolute, Left: Pt(10), Top: Pt(10), Width: Pt(80), Height: Pt(40)},
				OnCancel:       func() { lowerCancel++ },
				OnPressOutside: func(Point) { lowerOutside++ },
			},
			Overlay{
				TestID:         "upper",
				Closing:        closing.Get,
				Style:          Style{Position: Absolute, Left: Pt(120), Top: Pt(10), Width: Pt(80), Height: Pt(40)},
				OnCancel:       func() { upperCancel++ },
				OnPressOutside: func(Point) { upperOutside++ },
			},
		}}
	})
	h.commit()
	lower, upper := h.find("lower"), h.find("upper")
	if !upper.events().Has(driver.EventPressOutside) {
		t.Fatal("open overlay does not subscribe to EventPressOutside")
	}
	// While open: Escape hits upper, and a press inside upper does not count as outside lower.
	h.tree.Dispatch(driver.Event{Kind: driver.EventBack})
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: lower.id, Point: Point{X: 150, Y: 20}})
	if upperCancel != 1 || lowerCancel != 0 || lowerOutside != 0 {
		t.Fatalf("while open: upperCancel=%d lowerCancel=%d lowerOutside=%d", upperCancel, lowerCancel, lowerOutside)
	}

	// While closing: PointerEventsNone passes presses through, EventPressOutside drops,
	// Escape goes to lower, queued PressOutside is ignored, and presses inside upper's
	// box pass through to lower's OnPressOutside.
	closing.Set(true)
	h.commit()
	if upper.props.PointerEvents != PointerEventsNone {
		t.Fatalf("closing overlay PointerEvents = %v, want PointerEventsNone", upper.props.PointerEvents)
	}
	if upper.events().Has(driver.EventPressOutside) {
		t.Fatal("closing overlay still subscribes to EventPressOutside")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventBack})
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: upper.id, Point: Point{X: 300, Y: 200}})
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: lower.id, Point: Point{X: 150, Y: 20}})
	if upperCancel != 1 || lowerCancel != 1 || upperOutside != 0 || lowerOutside != 1 {
		t.Fatalf("while closing: upperCancel=%d lowerCancel=%d upperOutside=%d lowerOutside=%d",
			upperCancel, lowerCancel, upperOutside, lowerOutside)
	}

	// Clearing closing restores both.
	closing.Set(false)
	h.commit()
	if upper.props.PointerEvents != PointerEventsAuto {
		t.Fatalf("reopened overlay PointerEvents = %v, want PointerEventsAuto", upper.props.PointerEvents)
	}
	if !upper.events().Has(driver.EventPressOutside) {
		t.Fatal("reopened overlay did not restore EventPressOutside")
	}
	h.tree.Dispatch(driver.Event{Kind: driver.EventBack})
	h.tree.Dispatch(driver.Event{Kind: driver.EventPressOutside, ID: upper.id, Point: Point{X: 300, Y: 200}})
	if upperCancel != 2 || upperOutside != 1 {
		t.Fatalf("after clearing closing: upperCancel=%d upperOutside=%d", upperCancel, upperOutside)
	}
}

// An anchored overlay counts the software keyboard height at the bottom of the
// window, flipping to PlaceTop instead of opening downward under the keyboard.
func TestOverlayFlipsAboveSoftwareKeyboard(t *testing.T) {
	var anchor Ref
	var placed Placement
	h := newHost(t, Size{Width: 390, Height: 800}, func(cx *Scope) Node {
		return View{Style: Style{Width: Pt(390), Height: Pt(800)}, Children: []Node{
			// Anchor sits just above a 300pt keyboard (y = 460..492).
			View{Ref: &anchor, Style: Style{Position: Absolute, Left: Pt(12), Top: Pt(460), Width: Pt(32), Height: Pt(32)}},
			Overlay{
				TestID:     "menu",
				Anchor:     &anchor,
				Placement:  PlaceBottom,
				Align:      AlignStart,
				Offset:     4,
				Margin:     8,
				OnPosition: func(p OverlayPosition) { placed = p.Placement },
				Style:      Style{Width: Pt(160), Height: Pt(100)},
			},
		}}
	})
	h.commit()
	h.drain()
	if placed != PlaceBottom {
		t.Fatalf("without keyboard: placement = %v, want PlaceBottom", placed)
	}

	h.tree.SetEnvironment(Environment{KeyboardHeight: 300})
	h.commit()
	h.drain()
	if placed != PlaceTop {
		t.Fatalf("with 300pt keyboard: placement = %v, want PlaceTop", placed)
	}
	if got := h.find("menu").frame; got.Origin.Y+got.Size.Height > 460 {
		t.Fatalf("menu frame %v overlaps anchor/keyboard, want above y=460", got)
	}
}
