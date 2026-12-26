package core

import (
	"errors"
	"fmt"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// ErrBackgroundControlUnavailable is mobile.ErrBackgroundControlUnavailable.
var ErrBackgroundControlUnavailable = fmt.Errorf("nsgo: background control needs Android with background refresh or push enabled: %w", errors.ErrUnsupported)

// BackgroundStatus is mobile.BackgroundStatus.
type BackgroundStatus struct {
	// IgnoringBatteryOptimizations reports PowerManager.isIgnoringBatteryOptimizations
	// for the queried package (this app when packageID is empty).
	IgnoringBatteryOptimizations bool
	// BackgroundRestricted reports ActivityManager.isBackgroundRestricted (API 28+, self only).
	BackgroundRestricted bool
	// StandbyBucket is UsageStatsManager.getAppStandbyBucket (API 28+, self only; 0 when unknown).
	StandbyBucket int
}

// BackgroundSettingsTarget is mobile.BackgroundSettingsTarget.
type BackgroundSettingsTarget string

const (
	// BackgroundSettingsBattery opens the battery optimization prompt/settings for this app.
	BackgroundSettingsBattery BackgroundSettingsTarget = "battery"
	// BackgroundSettingsAutoStart opens the OEM auto-start / background startup page, falling back to app details.
	BackgroundSettingsAutoStart BackgroundSettingsTarget = "autostart"
	// BackgroundSettingsApp opens Android's application details page for packageID (or this app if empty).
	BackgroundSettingsApp BackgroundSettingsTarget = "app"
)

// Android UsageStatsManager app standby buckets (API 28+).
const (
	StandbyBucketActive     = 10
	StandbyBucketWorkingSet = 20
	StandbyBucketFrequent   = 30
	StandbyBucketRare       = 40
	StandbyBucketRestricted = 45
)

// BackgroundControlSupported implements mobile.BackgroundControlSupported.
func BackgroundControlSupported() bool { return driver.CurrentBackgroundControlHost() != nil }

// BackgroundStatusOf implements mobile.BackgroundStatusOf.
func BackgroundStatusOf(packageID string) (BackgroundStatus, error) {
	host := driver.CurrentBackgroundControlHost()
	if host == nil || host.Status == nil {
		return BackgroundStatus{}, ErrBackgroundControlUnavailable
	}
	st, err := host.Status(packageID)
	if err != nil {
		return BackgroundStatus{}, bgControlError(err)
	}
	return BackgroundStatus(st), nil
}

// OpenBackgroundSettings implements mobile.OpenBackgroundSettings.
func OpenBackgroundSettings(target BackgroundSettingsTarget, packageID string) error {
	host := driver.CurrentBackgroundControlHost()
	if host == nil || host.OpenSettings == nil {
		return ErrBackgroundControlUnavailable
	}
	switch target {
	case BackgroundSettingsBattery, BackgroundSettingsAutoStart, BackgroundSettingsApp:
	default:
		return fmt.Errorf("nsgo: unknown background settings target %q", target)
	}
	return bgControlError(host.OpenSettings(string(target), packageID))
}

func bgControlError(err error) error {
	if errors.Is(err, driver.ErrBackgroundControlUnavailable) {
		return ErrBackgroundControlUnavailable
	}
	return err
}
