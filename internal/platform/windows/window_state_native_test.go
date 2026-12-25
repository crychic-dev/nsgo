//go:build windows

package windows

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

// TestMoveReportsTheStateOfItsFrame sends WM_MOVE as Windows does while it maximizes a window or full screen resizes it: the window has its new place, and the app has heard of neither the place nor the state.
func TestMoveReportsTheStateOfItsFrame(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a window")
	}
	hwnd := startApp(t, "nsgo-move-state", func(*core.Scope) core.Node { return core.View{} }, 320, 220)
	onMain(t, hwnd, func(w *window) {
		normal := w.env
		if normal.Maximized || normal.FullScreen {
			t.Errorf("the window opened maximized %v, full screen %v", normal.Maximized, normal.FullScreen)
			return
		}
		check := func(what string, maximized, fullScreen bool) {
			t.Helper()
			w.env = normal
			sendMessageW.Call(hwnd, wmMove, 0, 0)
			if w.env.WindowFrame == normal.WindowFrame {
				t.Errorf("%s: the frame is still %+v", what, normal.WindowFrame)
			}
			if w.env.Maximized != maximized || w.env.FullScreen != fullScreen {
				t.Errorf("%s: maximized %v, full screen %v, want %v, %v", what, w.env.Maximized, w.env.FullScreen, maximized, fullScreen)
			}
		}
		w.toggleMaximize()
		check("maximized", true, false)
		w.toggleMaximize()
		w.updateEnvironment()
		w.setFullScreen(true, "")
		check("full screen", false, true)
		w.setFullScreen(false, "")
	})
}
