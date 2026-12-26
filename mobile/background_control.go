package mobile

import "github.com/nsgo-dev/nsgo/core"

type (
	// BackgroundStatus reports Android battery optimization and background restriction state.
	BackgroundStatus = core.BackgroundStatus

	// BackgroundSettingsTarget chooses which Android background settings page to open.
	BackgroundSettingsTarget = core.BackgroundSettingsTarget
)

const (
	// BackgroundSettingsBattery opens the battery optimization prompt or settings for this app.
	BackgroundSettingsBattery = core.BackgroundSettingsBattery
	// BackgroundSettingsAutoStart opens the OEM auto-start / background management page, falling back to app details.
	BackgroundSettingsAutoStart = core.BackgroundSettingsAutoStart
	// BackgroundSettingsApp opens Android's application details page for packageID (or this app if empty).
	BackgroundSettingsApp = core.BackgroundSettingsApp
)

// Android UsageStatsManager app standby buckets (API 28+).
const (
	StandbyBucketActive     = core.StandbyBucketActive
	StandbyBucketWorkingSet = core.StandbyBucketWorkingSet
	StandbyBucketFrequent   = core.StandbyBucketFrequent
	StandbyBucketRare       = core.StandbyBucketRare
	StandbyBucketRestricted = core.StandbyBucketRestricted
)

// ErrBackgroundControlUnavailable reports that Android background controls are unavailable.
var ErrBackgroundControlUnavailable = core.ErrBackgroundControlUnavailable

// BackgroundControlSupported reports whether Android background status and settings controls are available.
func BackgroundControlSupported() bool { return core.BackgroundControlSupported() }

// BackgroundStatusOf queries Android battery optimization and background restriction
// state for packageID (or this app when packageID is empty). Call off the engine goroutine.
func BackgroundStatusOf(packageID string) (BackgroundStatus, error) {
	return core.BackgroundStatusOf(packageID)
}

// OpenBackgroundSettings opens an Android battery, OEM auto-start, or app details
// settings page for packageID (or this app when packageID is empty). Call off the engine goroutine.
func OpenBackgroundSettings(target BackgroundSettingsTarget, packageID string) error {
	return core.OpenBackgroundSettings(target, packageID)
}
