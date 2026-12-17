//go:build ios && nsgotest

package ios

import (
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// A soft edge shows only over content scrolled under its bars, as on
// macOS and as UIKit's own do, and over a see-through background fades the
// content, in a container the effect stays over, rather than tinting it.
func TestEdgesShowOverContentScrolledUnder(t *testing.T) {
	onMainSync(func() {
		host := objc.ID(apple.Class("UIView")).Send(selNew)
		defer host.Send(selRelease)
		s := &surface{native: host, animator: driver.NewAnimator(nil), accessories: map[driver.NodeID]*view{}}
		v := s.create(driver.KindScroll, 1)
		s.views, s.root = []*view{nil, v}, 1
		defer s.delete(v, false)
		host.Send(selAddSubview, v.native)
		v.frame = driver.Bounds{Size: driver.Size{Width: 100, Height: 200}}
		v.native.Send(selSetFrame, apple.Rect(0, 0, 100, 200))
		v.native.Send(selSetContentSize, apple.CGSize{Width: 100, Height: 1000})
		var c driver.ScrollConfig
		c.Edges[driver.SideTop] = driver.ScrollEdge{Effect: driver.EdgeEffectSoft, Extent: 40}
		v.configureScroll(&c)
		top := &v.sc.edges[driver.SideTop]
		if top.holder == 0 {
			t.Fatal("no effect at the top")
		}
		if v.container == 0 {
			t.Fatal("no container for the content to fade in")
		}
		if up := top.holder.Send(sel("superview")); up != v.native {
			t.Fatalf("effect in %v, want over the content in the scroll view %v", up, v.native)
		}
		layer := v.container.Send(selLayer)
		scrollTo := func(y float64) {
			v.native.Send(sel("setContentOffset:"), apple.CGPoint{Y: y})
			v.followEdges()
		}
		check := func(what string, shown bool, k float32, fades bool) {
			t.Helper()
			if hidden := objc.Send[bool](top.holder, sel("isHidden")); hidden == shown {
				t.Errorf("%s: effect hidden %v, want %v", what, hidden, !shown)
			}
			if top.shown != k {
				t.Errorf("%s: strength %v, want %v", what, top.shown, k)
			}
			m := layer.Send(sel("mask"))
			if (m != 0) != fades {
				t.Errorf("%s: content masked %v, want %v", what, m != 0, fades)
			}
			if m != 0 {
				if f, b := objc.Send[apple.CGRect](m, sel("frame")), objc.Send[apple.CGRect](v.container, selBounds); f != b {
					t.Errorf("%s: fade over %v, want the viewport %v", what, f, b)
				}
			}
		}
		check("at rest", false, 0, false)
		scrollTo(float64(driver.SoftEdgeTail) / 2)
		check("half under", true, 0.5, true)
		scrollTo(300)
		check("well under", true, 1, true)
		scrollTo(0)
		check("back at rest", false, 0, false)

		c.Edges[driver.SideTop].Tint = driver.RGB(0xf0f0f0)
		v.configureScroll(&c)
		scrollTo(300)
		check("over an opaque background", true, 1, false)
	})
}

// A scroll view's edge effects refresh when its content size, its bars'
// extent, or its viewport changes, not only on scroll.
func TestEdgesRefreshWhenContentSizeChanges(t *testing.T) {
	onMainSync(func() {
		host := objc.ID(apple.Class("UIView")).Send(selNew)
		defer host.Send(selRelease)
		s := &surface{native: host, animator: driver.NewAnimator(nil), accessories: map[driver.NodeID]*view{}}
		v := s.create(driver.KindScroll, 1)
		s.views, s.root = []*view{nil, v}, 1
		defer s.delete(v, false)
		host.Send(selAddSubview, v.native)
		v.frame = driver.Bounds{Size: driver.Size{Width: 100, Height: 200}}
		v.native.Send(selSetFrame, apple.Rect(0, 0, 100, 200))

		var c driver.ScrollConfig
		c.Edges[driver.SideBottom] = driver.ScrollEdge{Effect: driver.EdgeEffectSoft, Extent: 40}
		v.configureScroll(&c)
		bottom := &v.sc.edges[driver.SideBottom]
		if bottom.holder == 0 {
			t.Fatal("no effect at the bottom")
		}
		if v.container == 0 {
			t.Fatal("no container for the content to fade in")
		}
		layer := v.container.Send(selLayer)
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

		c.Edges[driver.SideBottom].Extent = 64
		v.configureScroll(&c)
		check("bar extent grew", true, 1, true)
		if got, want := objc.Send[apple.CGRect](bottom.holder, sel("frame")).Size.Height, float64(64+driver.SoftEdgeTail); got != want {
			t.Errorf("bar extent grew: band height %v, want %v", got, want)
		}

		v.setContent(driver.Size{Width: 100, Height: 150})
		check("content shrank to fit", false, 0, false)

		v.setContent(driver.Size{Width: 100, Height: 300})
		check("content overflows again", true, 1, true)
		v.frame.Size.Height = 350
		v.native.Send(selSetFrame, apple.Rect(0, 0, 100, 350))
		v.placeEdges()
		check("viewport grew to fit", false, 0, false)
	})
}
