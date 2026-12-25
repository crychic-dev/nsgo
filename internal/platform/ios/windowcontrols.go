//go:build ios

package ios

import (
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// minimalControls is Options.MinimalControls.
var minimalControls bool

// sceneControlStyle answers preferredWindowingControlStyleForScene:, by which
// iPadOS 26 and later place a window's close, minimize and resize controls.
// tvOS asks as well, but has no minimal style.
func sceneControlStyle(objc.ID, objc.SEL, objc.ID) objc.ID {
	style := sel("automaticStyle")
	if minimalControls && !onTV() {
		style = sel("minimalStyle")
	}
	return objc.ID(apple.Class("UISceneWindowingControlStyle")).Send(style)
}
