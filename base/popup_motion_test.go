package base_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDialogEntersWhenOpenIsComputedAgain(t *testing.T) {
	const closed, first, second = 0, 1, 2
	for _, tt := range []struct {
		name  string
		steps []int
	}{
		{"open once", []int{first}},
		{"still open", []int{first, second}},
		{"closed and open again", []int{first, closed, second}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var step *core.Signal[int]
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				step = core.NewSignal(cx, closed)
				return base.Dialog{
					Open:          func() bool { return step.Get() != closed },
					TestID:        "popup",
					PopupStyle:    core.Style{Transition: core.Transition{Duration: 200 * time.Millisecond, Properties: core.TransitionOpacity}},
					StartingStyle: core.Style{Opacity: core.Alpha(0)},
					EndingStyle:   core.Style{Opacity: core.Alpha(0)},
					Children:      []core.Node{core.Text{Content: "Hello"}},
				}
			}, nsgotest.ManualFrames())
			for _, s := range tt.steps {
				app.Post(func() { step.Set(s) })
				app.Settle()
			}
			if got := app.Find("id:popup").Style.Opacity; got != 0 {
				t.Errorf("starts at opacity %v, want 0", got)
			}
			app.Advance(60 * time.Millisecond)
			if got := app.Find("id:popup").Style.Opacity; got != 1 {
				t.Errorf("past its first frame: opacity %v, want 1", got)
			}
		})
	}
}

func TestDialogClosedInItsFirstFrameLeaves(t *testing.T) {
	var open *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		open = core.NewSignal(cx, false)
		return base.Dialog{
			Open:          open.Get,
			TestID:        "popup",
			PopupStyle:    core.Style{Transition: core.Transition{Duration: 200 * time.Millisecond, Properties: core.TransitionOpacity}},
			StartingStyle: core.Style{Opacity: core.Alpha(0)},
			EndingStyle:   core.Style{Opacity: core.Alpha(0)},
			Children:      []core.Node{core.Text{Content: "Hello"}},
		}
	}, nsgotest.ManualFrames())
	app.Post(func() { open.Set(true) })
	app.Settle()
	app.Post(func() { open.Set(false) })
	app.Settle()
	app.Advance(time.Second)
	if app.Exists("id:popup") {
		t.Error("stays in the tree")
	}
}
