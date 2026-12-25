//go:build linux && !android

package linux

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestLargeContinuousShapeDrawsThroughOneMask checks that a continuous box
// longer than GSK's path cache keeps one mask texture for its fill, border
// and clip across snapshots, and that each draws as the path GSK would
// raster again every frame.
func TestLargeContinuousShapeDrawsThroughOneMask(t *testing.T) {
	if err := openLibs(); err != nil {
		t.Skip(err)
	}
	defer continuousPaths.clear(gskPathUnref)
	defer shapeMasks.clear(gObjectUnref)

	const w, h = 600, 400
	s := driver.DefaultViewStyle
	s.CornerRadius = 24
	s.ContinuousCorners = true
	red, blue := driver.RGB(0xff0000), driver.RGB(0x0000ff)
	draws := []struct {
		name string
		draw func(sh *shape, snap uintptr)
	}{
		{"fill", func(sh *shape, snap uintptr) { sh.fill(snap, red) }},
		{"border", func(sh *shape, snap uintptr) { sh.stroke(snap, 1, 2, blue, driver.BorderSolid) }},
		{"dashed border", func(sh *shape, snap uintptr) { sh.stroke(snap, 2, 4, blue, driver.BorderDashed) }},
		{"clip", func(sh *shape, snap uintptr) {
			sh.pushClip(snap)
			c := rgba(red)
			gtkSnapshotAppendColor(snap, &c, &grapheneRect{-10, -10, w + 20, h + 20})
			gtkSnapshotPop(snap)
		}},
	}
	render := func(scale float32, draw func(*shape, uintptr)) []byte {
		sh := newShape(&s, w, h)
		sh.scale = scale
		snap := gtkSnapshotNew()
		draw(&sh, snap)
		node := gtkSnapshotFreeToNode(snap)
		if node == 0 {
			t.Fatal("no node")
		}
		defer gskRenderNodeUnref(node)
		pix, _ := renderNodePixels(t, node, w, h)
		return pix
	}
	for _, d := range draws {
		t.Run(d.name, func(t *testing.T) {
			shapeMasks.clear(gObjectUnref)
			masked := render(1, d.draw)
			if len(shapeMasks.entries) != 1 {
				t.Fatalf("masks after one snapshot = %d, want 1", len(shapeMasks.entries))
			}
			tex := shapeMasks.entries[0].handle
			render(1, d.draw)
			if len(shapeMasks.entries) != 1 || shapeMasks.entries[0].handle != tex {
				t.Fatal("a second snapshot made a new mask")
			}
			// At one pixel per point the mask lands on the pixel grid, where
			// Cairo rasters it as it rasters the path.
			path := render(0, d.draw)
			worst := 0
			for i := range masked {
				diff := int(masked[i]) - int(path[i])
				worst = max(worst, diff, -diff)
			}
			if worst != 0 {
				t.Fatalf("masked pixels differ from the path's by up to %d", worst)
			}
		})
	}
}

// TestSmallShapeKeepsPathsToGSK checks that a box GSK caches the paths of
// draws no mask.
func TestSmallShapeKeepsPathsToGSK(t *testing.T) {
	if err := openLibs(); err != nil {
		t.Skip(err)
	}
	defer continuousPaths.clear(gskPathUnref)
	defer shapeMasks.clear(gObjectUnref)
	shapeMasks.clear(gObjectUnref)

	s := driver.DefaultViewStyle
	s.CornerRadius = 12
	s.ContinuousCorners = true
	sh := newShape(&s, 120, 200)
	sh.scale = 1.25
	snap := gtkSnapshotNew()
	sh.fill(snap, driver.RGB(0xff0000))
	if node := gtkSnapshotFreeToNode(snap); node != 0 {
		gskRenderNodeUnref(node)
	}
	if len(shapeMasks.entries) != 0 {
		t.Fatalf("masks = %d, want 0", len(shapeMasks.entries))
	}
}
