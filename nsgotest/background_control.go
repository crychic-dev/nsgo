package nsgotest

import (
	"maps"
	"slices"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
)

// BackgroundSettingsOpen records one mobile.OpenBackgroundSettings call.
type BackgroundSettingsOpen struct {
	Target    core.BackgroundSettingsTarget
	PackageID string
}

type backgroundControlModel struct {
	mu       sync.Mutex
	statuses map[string]core.BackgroundStatus
	opened   []BackgroundSettingsOpen
	openErr  error
}

// BackgroundControl installs a test host for mobile.BackgroundStatusOf and
// mobile.OpenBackgroundSettings. self is the status returned for packageID "".
func BackgroundControl(self core.BackgroundStatus, byPackage ...map[string]core.BackgroundStatus) Option {
	return func(a *App) {
		m := map[string]core.BackgroundStatus{"": self}
		for _, extra := range byPackage {
			maps.Copy(m, extra)
		}
		a.bgControl = &backgroundControlModel{statuses: m}
	}
}

func (m *backgroundControlModel) connect(a *App) {
	a.t.Helper()
	disconnect, ok := driver.ConnectBackgroundControlTest(&driver.BackgroundControlHost{
		Status: func(packageID string) (driver.BackgroundStatus, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			return driver.BackgroundStatus(m.statuses[packageID]), nil
		},
		OpenSettings: func(target, packageID string) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.opened = append(m.opened, BackgroundSettingsOpen{
				Target:    core.BackgroundSettingsTarget(target),
				PackageID: packageID,
			})
			return m.openErr
		},
	})
	if !ok {
		a.t.Fatal("nsgotest: another app owns background control; run background control tests one at a time")
		return
	}
	a.t.Cleanup(disconnect)
}

// SetBackgroundStatus updates the status returned by mobile.BackgroundStatusOf(packageID).
func (a *App) SetBackgroundStatus(packageID string, st core.BackgroundStatus) {
	a.t.Helper()
	if a.bgControl == nil {
		a.t.Fatal("nsgotest: SetBackgroundStatus needs the BackgroundControl option")
		return
	}
	a.bgControl.mu.Lock()
	a.bgControl.statuses[packageID] = st
	a.bgControl.mu.Unlock()
}

// SetBackgroundSettingsError sets the error returned by mobile.OpenBackgroundSettings.
func (a *App) SetBackgroundSettingsError(err error) {
	a.t.Helper()
	if a.bgControl == nil {
		a.t.Fatal("nsgotest: SetBackgroundSettingsError needs the BackgroundControl option")
		return
	}
	a.bgControl.mu.Lock()
	a.bgControl.openErr = err
	a.bgControl.mu.Unlock()
}

// OpenedBackgroundSettings returns the mobile.OpenBackgroundSettings calls made so far.
func (a *App) OpenedBackgroundSettings() []BackgroundSettingsOpen {
	a.t.Helper()
	if a.bgControl == nil {
		a.t.Fatal("nsgotest: OpenedBackgroundSettings needs the BackgroundControl option")
		return nil
	}
	a.bgControl.mu.Lock()
	defer a.bgControl.mu.Unlock()
	return slices.Clone(a.bgControl.opened)
}
