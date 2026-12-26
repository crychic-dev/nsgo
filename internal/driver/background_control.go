package driver

import (
	"errors"
	"sync"
	"sync/atomic"
)

// ErrBackgroundControlUnavailable reports that Android background restriction
// status and settings controls are unavailable on this platform or runtime.
var ErrBackgroundControlUnavailable = errors.New("background control is unavailable")

// BackgroundStatus is core's BackgroundStatus.
type BackgroundStatus struct {
	IgnoringBatteryOptimizations bool `json:"ignoring_battery_optimizations"`
	BackgroundRestricted         bool `json:"background_restricted"`
	StandbyBucket                int  `json:"standby_bucket"`
}

// BackgroundControlHost reaches Android's battery/background restriction APIs
// and OEM/app settings pages.
type BackgroundControlHost struct {
	Status       func(packageID string) (BackgroundStatus, error)
	OpenSettings func(target, packageID string) error
}

var bgControl struct {
	sync.Mutex
	host *BackgroundControlHost
}

var bgControlTest atomic.Pointer[BackgroundControlHost]

// ConnectBackgroundControl installs the platform's background control host, nil to disconnect it.
func ConnectBackgroundControl(h *BackgroundControlHost) {
	bgControl.Lock()
	bgControl.host = h
	bgControl.Unlock()
}

// ConnectBackgroundControlTest installs a test's background control host until the returned function disconnects it.
func ConnectBackgroundControlTest(h *BackgroundControlHost) (func(), bool) {
	if !bgControlTest.CompareAndSwap(nil, h) {
		return nil, false
	}
	return func() { bgControlTest.CompareAndSwap(h, nil) }, true
}

// CurrentBackgroundControlHost returns the test host if installed, else the platform's, or nil.
func CurrentBackgroundControlHost() *BackgroundControlHost {
	if h := bgControlTest.Load(); h != nil {
		return h
	}
	bgControl.Lock()
	defer bgControl.Unlock()
	return bgControl.host
}
