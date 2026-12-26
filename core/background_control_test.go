package core_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestBackgroundControlNeedsHost(t *testing.T) {
	if core.BackgroundControlSupported() {
		t.Error("BackgroundControlSupported is true without a host")
	}
	if _, err := core.BackgroundStatusOf(""); !errors.Is(err, core.ErrBackgroundControlUnavailable) {
		t.Errorf("BackgroundStatusOf without host: %v", err)
	}
	if err := core.OpenBackgroundSettings(core.BackgroundSettingsBattery, ""); !errors.Is(err, core.ErrBackgroundControlUnavailable) {
		t.Errorf("OpenBackgroundSettings without host: %v", err)
	}
}

func TestBackgroundControlStatusAndOpen(t *testing.T) {
	self := core.BackgroundStatus{
		IgnoringBatteryOptimizations: false,
		BackgroundRestricted:         true,
		StandbyBucket:                core.StandbyBucketRare,
	}
	ntfy := core.BackgroundStatus{IgnoringBatteryOptimizations: true}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node { return core.View{} },
		nsgotest.BackgroundControl(self, map[string]core.BackgroundStatus{"io.heckel.ntfy": ntfy}))

	if !core.BackgroundControlSupported() {
		t.Fatal("BackgroundControlSupported is false with nsgotest.BackgroundControl")
	}
	if got, err := core.BackgroundStatusOf(""); err != nil || got != self {
		t.Fatalf("self status = %+v, %v; want %+v", got, err, self)
	}
	if got, err := core.BackgroundStatusOf("io.heckel.ntfy"); err != nil || got != ntfy {
		t.Fatalf("ntfy status = %+v, %v; want %+v", got, err, ntfy)
	}
	if err := core.OpenBackgroundSettings("invalid", ""); err == nil {
		t.Fatal("OpenBackgroundSettings accepted invalid target")
	}
	for _, call := range []nsgotest.BackgroundSettingsOpen{
		{Target: core.BackgroundSettingsBattery, PackageID: ""},
		{Target: core.BackgroundSettingsAutoStart, PackageID: ""},
		{Target: core.BackgroundSettingsApp, PackageID: "io.heckel.ntfy"},
	} {
		if err := core.OpenBackgroundSettings(call.Target, call.PackageID); err != nil {
			t.Fatalf("OpenBackgroundSettings(%+v): %v", call, err)
		}
	}
	want := []nsgotest.BackgroundSettingsOpen{
		{Target: core.BackgroundSettingsBattery, PackageID: ""},
		{Target: core.BackgroundSettingsAutoStart, PackageID: ""},
		{Target: core.BackgroundSettingsApp, PackageID: "io.heckel.ntfy"},
	}
	if got := app.OpenedBackgroundSettings(); !slices.Equal(got, want) {
		t.Fatalf("opened = %+v, want %+v", got, want)
	}
}
