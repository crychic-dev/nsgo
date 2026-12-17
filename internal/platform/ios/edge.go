//go:build ios

package ios

import (
	"sync"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// A scroll view's edge effects are drawn as on macOS: a Core Animation
// backdrop layer over the content, with the tint and a hard edge's hairline
// over it (apple.ScrollEdge), in a holder that follows the offset. A soft
// edge's blur is Core Animation's variable blur. As on macOS, each shows
// only as far as the content has scrolled under it (driver.EdgeStrength),
// as UIKit's own do, and over a background that is not opaque the content
// fades into it, through a mask on the view's container (apple.FadeHolder),
// in place of the tint. UIScrollEdgeEffect is not
// used, even where UIKit has it: its reach does not follow the bars, or a
// header that is not a navigation controller's, so it stops short of a tall
// bar's end. CABackdropLayer and CAFilter are private; UIKit's blurs cannot
// vary across a view.

// nativeEdges reports whether UIKit has scroll edge effects to hide.
var (
	nativeEdgesOnce sync.Once
	nativeEdgesVal  bool
)

func nativeEdges() bool {
	nativeEdgesOnce.Do(func() {
		nativeEdgesVal = func() bool {
			return objc.Send[bool](objc.ID(apple.Class("UIScrollView")), sel("instancesRespondToSelector:"), sel("topEdgeEffect"))
		}()
	})
	return nativeEdgesVal
}

// edgeEffectSels are the UIScrollEdgeEffects of each side.
var edgeEffectSels = [4]objc.SEL{sel("topEdgeEffect"), sel("rightEdgeEffect"), sel("bottomEdgeEffect"), sel("leftEdgeEffect")}

// edgeView is one side's effect: a holder that takes no touches, whose layer
// holds the backdrop and, over it, the tint and hairline.
type edgeView struct {
	holder, backdrop objc.ID
	// blur is the effect the backdrop's filter draws, soft or hard, and
	// shown the strength it shows at (driver.EdgeStrength), -1 for none
	// set yet.
	blur  driver.EdgeEffect
	shown float32
	band  driver.Bounds
	paint apple.ScrollEdge
}

// placeEdges shows the scroll view's edge effects.
func (v *view) placeEdges() {
	s := v.sc
	for side := range s.edges {
		if nativeEdges() {
			v.native.Send(edgeEffectSels[side]).Send(selSetHidden, true)
		}
		e := &s.config.Edges[side]
		ev := &s.edges[side]
		band := e.Band()
		if band <= 0 {
			if ev.holder != 0 {
				ev.release()
			}
			continue
		}
		if ev.holder == 0 {
			ev.holder = objc.ID(apple.Class("UIView")).Send(selNew)
			ev.holder.Send(sel("setUserInteractionEnabled:"), false)
			// Above the content, which goes in the same view.
			ev.holder.Send(selLayer).Send(sel("setZPosition:"), 1000.0)
			ev.backdrop = objc.ID(apple.Class("CABackdropLayer")).Send(selNew)
			ev.holder.Send(selLayer).Send(sel("addSublayer:"), ev.backdrop)
			ev.backdrop.Send(selRelease)
			v.native.Send(selAddSubview, ev.holder)
			ev.holder.Send(selRelease)
		}
		ev.band = driver.BandRect(driver.Side(side), v.frame.Size, band)
		w, h := float64(ev.band.Size.Width), float64(ev.band.Size.Height)
		apple.WithoutAnimation(func() {
			ev.backdrop.Send(selSetFrame, apple.Rect(0, 0, w, h))
			if d := e.Drawn(); d != ev.blur {
				ev.backdrop.Send(sel("setFilters:"), apple.EdgeBlur(driver.Side(side), d))
				ev.blur, ev.shown = d, -1
			}
			fresh := ev.paint.Tint == 0
			ev.paint.Paint(e, driver.Side(side), w, h)
			if fresh {
				layer := ev.holder.Send(selLayer)
				layer.Send(sel("addSublayer:"), ev.paint.Tint)
				layer.Send(sel("addSublayer:"), ev.paint.Line)
				ev.shown = -1
			}
		})
		if e.FadesContent() && v.container == 0 {
			// The content fades in a view of its own, which the effects
			// stay over.
			v.surface.container(v)
			clip := *v.drawnStyle()
			clip.Clip = v.clipHeld
			v.fitHolder(&clip)
		}
	}
	v.followEdges()
}

// followEdges keeps the effects over the part of the content that shows,
// as it scrolls, as strong as the content under them, and the content's
// fade over the viewport.
func (v *view) followEdges() {
	s := v.sc
	at := objc.Send[apple.CGPoint](v.native, selContentOffset)
	apple.WithoutAnimation(func() {
		for i := range s.edges {
			if ev := &s.edges[i]; ev.holder != 0 {
				b := ev.band
				ev.holder.Send(selSetFrame, apple.Rect(at.X+float64(b.Origin.X), at.Y+float64(b.Origin.Y),
					float64(b.Size.Width), float64(b.Size.Height)))
			}
		}
	})
	v.showEdges()
	v.fadeContent()
}

// edgeUnder returns how far the content has scrolled under side's bars
// past where it rests, by UIKit's offset, insets and content size: along
// the cross axis of a view that does not zoom, which does not move, the
// content stays under them.
func (v *view) edgeUnder(side driver.Side) driver.Points {
	c := &v.sc.config
	horizontal := side == driver.SideLeft || side == driver.SideRight
	if horizontal != c.Horizontal && !c.Zooms() && v.sc.zoom == 0 {
		return driver.SoftEdgeTail
	}
	n := v.native
	at := objc.Send[apple.CGPoint](n, selContentOffset)
	size := objc.Send[apple.CGSize](n, sel("contentSize"))
	in := objc.Send[edgeInsets](n, sel("adjustedContentInset"))
	seen := objc.Send[apple.CGRect](n, selBounds).Size
	pos, lead, end := at.Y, in.Top, size.Height+in.Bottom-seen.Height
	if horizontal {
		pos, lead, end = at.X, in.Left, size.Width+in.Right-seen.Width
	}
	lo := -lead
	if side == driver.SideTop || side == driver.SideLeft {
		return driver.Points(pos - lo)
	}
	return driver.Points(max(end, lo) - pos)
}

// showEdges shows each side's effect as far as the content has scrolled
// under it, and reports whether any changed.
func (v *view) showEdges() bool {
	s := v.sc
	changed := false
	for side := range s.edges {
		ev := &s.edges[side]
		if ev.holder == 0 {
			continue
		}
		k := driver.EdgeStrength(v.edgeUnder(driver.Side(side)))
		if k == ev.shown {
			continue
		}
		ev.shown, changed = k, true
		apple.WithoutAnimation(func() {
			ev.holder.Send(selSetHidden, k == 0)
			apple.SetEdgeBlur(ev.backdrop, ev.blur, k)
			ev.paint.Show(k)
		})
	}
	return changed
}

// fadeContent fades the content in the container where the effects shown
// fade it, over the viewport its bounds show: where the background it
// scrolls over is not opaque, so no tint can match it.
func (v *view) fadeContent() {
	if v.container == 0 {
		return
	}
	s := v.sc
	var k [4]float32
	for side := range s.edges {
		k[side] = max(s.edges[side].shown, 0)
	}
	length := v.frame.Size.Height
	if s.config.Horizontal {
		length = v.frame.Size.Width
	}
	stops := driver.FadeStops(&s.config.Edges, k, length, s.config.Horizontal)
	apple.FadeHolder(v.container.Send(selLayer), stops, s.config.Horizontal, objc.Send[apple.CGRect](v.container, selBounds))
}

// hasEdges reports whether the scroll view draws effects of its own that
// follow its offset.
func (v *view) hasEdges() bool {
	for i := range v.sc.edges {
		if v.sc.edges[i].holder != 0 {
			return true
		}
	}
	return false
}

// release takes the side's effect away.
func (ev *edgeView) release() {
	ev.paint.Release()
	ev.holder.Send(sel("removeFromSuperview"))
	*ev = edgeView{}
}
