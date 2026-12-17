//go:build darwin && !ios

package macos

import (
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// A soft edge shows only over content scrolled under its bars, as
// AppKit's does, and over a see-through background fades the content
// rather than tinting it.
func TestEdgesShowOverContentScrolledUnder(t *testing.T) {
	onMain(func() {
		loadAppKit()
		s := &surface{native: objc.ID(classView).Send(selNew), animator: driver.NewAnimator(nil)}
		defer s.native.Send(selRelease)
		defer func() { s.closed = true }()
		v := s.create(driver.KindScroll, 1)
		defer v.native.Send(selRelease)
		defer delete(views, v.native)
		defer s.forgetScroll(v)
		s.views = []*view{nil, v}
		v.frame = driver.Bounds{Size: driver.Size{Width: 100, Height: 200}}
		v.sc.content = driver.Size{Width: 100, Height: 1000}
		v.sc.ticking = true
		layer := objc.ID(apple.Msg(v.content, selLayer))
		defer apple.ForgetHolder(layer)
		var c driver.ScrollConfig
		c.Edges[driver.SideTop] = driver.ScrollEdge{Effect: driver.EdgeEffectSoft, Extent: 40}
		v.configureScroll(&c)
		top := &v.sc.edges[driver.SideTop]
		if top.holder == 0 {
			t.Fatal("no effect at the top")
		}
		check := func(what string, shown bool, k float32, fades bool) {
			t.Helper()
			if hidden := objc.Send[bool](top.holder, sel("isHidden")); hidden == shown {
				t.Errorf("%s: effect hidden %v, want %v", what, hidden, !shown)
			}
			if top.shown != k {
				t.Errorf("%s: strength %v, want %v", what, top.shown, k)
			}
			if m := layer.Send(sel("mask")); (m != 0) != fades {
				t.Errorf("%s: content masked %v, want %v", what, m != 0, fades)
			}
		}
		// Until the bounds take an offset, the container's translation
		// shows it, which Core Animation applies to the container's mask as
		// to its content: the fade has to stay over the viewport.
		overViewport := func(what string) {
			t.Helper()
			f := objc.Send[apple.CGRect](layer.Send(sel("mask")), sel("frame"))
			f.Origin.X += float64(v.sc.shift.X)
			f.Origin.Y += float64(v.sc.shift.Y)
			if want := v.contentBounds(); f != want {
				t.Errorf("%s: fade shows over %v, want the viewport %v", what, f, want)
			}
		}
		check("at rest", false, 0, false)
		v.scrollTo(driver.Point{Y: driver.SoftEdgeTail / 2}, false)
		check("half under", true, 0.5, true)
		overViewport("half under")
		v.scrollTo(driver.Point{Y: 300}, false)
		check("well under", true, 1, true)
		overViewport("well under")
		v.scrollTo(driver.Point{Y: 420}, false)
		if v.sc.shift == (driver.Point{}) {
			t.Fatal("scrolled on: the offset was committed, not translated")
		}
		overViewport("scrolled on")
		v.commit()
		if f := objc.Send[apple.CGRect](layer.Send(sel("mask")), sel("frame")); f != v.contentBounds() {
			t.Errorf("committed: fade over %v, want the viewport %v", f, v.contentBounds())
		}
		v.scrollTo(driver.Point{}, false)
		check("back at rest", false, 0, false)

		c.Edges[driver.SideTop].Tint = driver.RGB(0xf0f0f0)
		v.configureScroll(&c)
		v.scrollTo(driver.Point{Y: 300}, false)
		check("over an opaque background", true, 1, false)
	})
}

// A scroll view's edge effects refresh when its content size, its bars'
// extent, or its viewport changes, not only on scroll or window resize.
func TestEdgesRefreshWhenContentSizeChanges(t *testing.T) {
	onMain(func() {
		loadAppKit()
		s := &surface{native: objc.ID(classView).Send(selNew), animator: driver.NewAnimator(nil)}
		defer s.native.Send(selRelease)
		defer func() { s.closed = true }()
		v := s.create(driver.KindScroll, 1)
		defer v.native.Send(selRelease)
		defer delete(views, v.native)
		defer s.forgetScroll(v)
		s.views = []*view{nil, v}
		v.frame = driver.Bounds{Size: driver.Size{Width: 100, Height: 200}}
		v.sizeScroll()
		v.sc.ticking = true
		layer := objc.ID(apple.Msg(v.content, selLayer))
		defer apple.ForgetHolder(layer)

		// Mount order: ItemScrollConfig arrives before ItemScrollContent,
		// or a List mounts empty and its items arrive asynchronously.
		var c driver.ScrollConfig
		c.Edges[driver.SideBottom] = driver.ScrollEdge{Effect: driver.EdgeEffectSoft, Extent: 40}
		v.configureScroll(&c)
		bottom := &v.sc.edges[driver.SideBottom]
		if bottom.holder == 0 {
			t.Fatal("no effect at the bottom")
		}
		check := func(what string, shown bool, k float32, fades bool) {
			t.Helper()
			if hidden := objc.Send[bool](bottom.holder, sel("isHidden")); hidden == shown {
				t.Errorf("%s: effect hidden %v, want %v", what, hidden, !shown)
			}
			if bottom.shown != k {
				t.Errorf("%s: strength %v, want %v", what, bottom.shown, k)
			}
			if m := layer.Send(sel("mask")); (m != 0) != fades {
				t.Errorf("%s: content masked %v, want %v", what, m != 0, fades)
			}
		}

		check("before content", false, 0, false)

		v.setContent(driver.Size{Width: 100, Height: 150})
		check("content fits", false, 0, false)

		v.setContent(driver.Size{Width: 100, Height: 200 + driver.SoftEdgeTail/2})
		check("content grows half a tail past viewport", true, 0.5, true)

		v.setContent(driver.Size{Width: 100, Height: 1000})
		check("content overflows", true, 1, true)

		// Changing the bar's extent updates the band height while keeping
		// the effect visible.
		c.Edges[driver.SideBottom].Extent = 64
		v.configureScroll(&c)
		check("bar extent grew", true, 1, true)
		if got, want := objc.Send[apple.CGRect](bottom.holder, sel("frame")).Size.Height, float64(64+driver.SoftEdgeTail); got != want {
			t.Errorf("bar extent grew: band height %v, want %v", got, want)
		}

		// Shrinking content back below the viewport hides the effect again.
		v.setContent(driver.Size{Width: 100, Height: 150})
		check("content shrank to fit", false, 0, false)

		// Growing content again, then enlarging the viewport past it hides it.
		v.setContent(driver.Size{Width: 100, Height: 300})
		check("content overflows again", true, 1, true)
		v.frame.Size.Height = 350
		v.sizeScroll()
		check("viewport grew to fit", false, 0, false)
	})
}
