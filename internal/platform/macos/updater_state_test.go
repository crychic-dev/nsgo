//go:build darwin && !ios && !nsgo_steam && !nsgo_noupdates

package macos

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
	"github.com/nsgo-dev/nsgo/internal/platform/imageload"
	"github.com/nsgo-dev/nsgo/internal/platform/updatefeed"
	"github.com/nsgo-dev/nsgo/internal/platform/updates"
	"github.com/nsgo-dev/nsgo/internal/updatemanifest"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

func TestUpdaterReadsManifestWithoutMedia(t *testing.T) {
	// URLSession is installed once per process. No earlier test may have
	// loaded an image or played a sound before the updater starts.
	const child = "NSGO_TEST_UPDATER_WITHOUT_MEDIA"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("updater alone: %v\n%s", err, out)
		}
		return
	}

	key, err := updatekey.Generate(updatekey.Ed25519)
	if err != nil {
		t.Fatal(err)
	}
	m := updatemanifest.Manifest{Name: "Hello", Releases: []updatemanifest.Release{{
		Version: "2.0", Build: "2", Published: time.Unix(1700000000, 0).UTC(),
		Targets: map[string][]updatemanifest.Package{
			"macos_universal": {{URL: "Hello.dmg", Kind: updatemanifest.DMG, Size: 7, SHA256: strings.Repeat("05", 32)}},
		},
	}}}
	body, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	data, err := updatemanifest.Sign(body, nil, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nsgo-update.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	}))
	defer srv.Close()

	c := updates.Config{App: "Hello", Version: "1.0", Build: "1", Channel: "direct", Target: "macos_universal",
		Manifest: "https://example.invalid/nsgo-update.yaml", ManifestKey: key.Public().String(), Action: driver.UpdateActionReplace}
	onMain(func() { startUpdater(Options{Updates: c}) })

	// Keep the feed's HTTPS checks and use the installed URLSession client,
	// changing only its destination so the test needs no trusted certificate.
	if get := imageload.HTTPNoRedirect; get != nil {
		imageload.HTTPNoRedirect = func(ctx context.Context, url string, h imageload.Header, p imageload.Progress) (*imageload.Response, error) {
			return get(ctx, strings.Replace(url, "https://example.invalid", srv.URL, 1), h, p)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got := updatefeed.Find(ctx, c, driver.UpdateRequest{}, updatefeed.Mac(c))
	if got.Err != "" || got.Version != "2.0" || got.Download != "https://example.invalid/Hello.dmg" {
		t.Fatalf("manifest check = %+v", got)
	}
}

// Sparkle's choices are read from real user defaults, a suite of the test's own that it removes again.
func TestReadLegacyPreferences(t *testing.T) {
	onMain(func() {
		name := fmt.Sprintf("dev.nsgo.test.legacy-updater-%d", os.Getpid())
		defaults := objc.ID(apple.Class("NSUserDefaults")).Send(selAlloc).Send(sel("initWithSuiteName:"), apple.NSString(name))
		defer defaults.Send(selRelease)
		defer defaults.Send(sel("removePersistentDomainForName:"), apple.NSString(name))
		if got := readLegacyPreferences(defaults); got != nil {
			t.Errorf("defaults without Sparkle's keys = %+v, want nil", got)
		}
		defaults.Send(sel("setBool:forKey:"), false, apple.NSString("SUEnableAutomaticChecks"))
		got := readLegacyPreferences(defaults)
		if got == nil || got.AutomaticChecks == nil || *got.AutomaticChecks || got.AutomaticDownloads != nil || got.Channel != nil {
			t.Fatalf("automatic checks turned off = %+v", got)
		}
		defaults.Send(sel("setBool:forKey:"), true, apple.NSString("SUAutomaticallyUpdate"))
		defaults.Send(sel("setObject:forKey:"), apple.NSString("beta"), apple.NSString("NSGoReleaseChannel"))
		got = readLegacyPreferences(defaults)
		if got == nil || got.AutomaticChecks == nil || *got.AutomaticChecks || got.AutomaticDownloads == nil || !*got.AutomaticDownloads || got.Channel == nil || *got.Channel != "beta" {
			t.Fatalf("every choice = %+v", got)
		}
		if readLegacyPreferences(0) != nil {
			t.Error("no defaults reported choices")
		}
	})
}

func TestStandaloneAppStartsWithInitialUpdaterState(t *testing.T) {
	onMain(func() {
		loadAppKit()
		config, wasOwn, legacy, prevOwn := updateConfig, ownUpdates, legacyPreferences, own
		defer func() {
			updateConfig, ownUpdates, legacyPreferences, own = config, wasOwn, legacy, prevOwn
		}()
		beta := "beta"
		updateConfig = updates.Config{Channel: "direct", Manifest: "https://example.invalid/nsgo-update.yaml", Automatic: true}
		ownUpdates, legacyPreferences = true, &driver.UpdatePreference{Channel: &beta}
		gotCh := make(chan core.UpdaterState, 1)
		s := startOwn(func(cx *core.Scope) core.Node {
			gotCh <- core.UpdaterStatus(cx)
			return core.View{}
		}, Options{ID: "dev.nsgo.test.updater", Width: 200, Height: 100, Hidden: true})
		defer func() {
			s.close()
			own = nil
		}()
		select {
		case got := <-gotCh:
			if got.Managed != core.UpdaterSelf || got.NativePreferences || !got.ReadsManifest || !got.AutomaticChecks || got.Legacy == nil || *got.Legacy.Channel != "beta" {
				t.Errorf("standalone initial updater state = %+v, want Managed=self ReadsManifest AutomaticChecks and Sparkle's channel", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("standalone app did not render initial frame")
		}
	})
}

// Check for Updates… in the default menu runs the app's check where the app reads the release manifest.
func TestDefaultMenuChecksForUpdates(t *testing.T) {
	onMain(func() {
		loadAppKit()
		wasOwn, wasCheck, wasConfig := ownUpdates, checkUpdates, updateConfig
		defer func() { ownUpdates, checkUpdates, updateConfig = wasOwn, wasCheck, wasConfig }()
		ownUpdates, updateConfig = false, updates.Config{Channel: "direct", Manifest: "https://example.invalid/nsgo-update.yaml"}
		if updatesMenu() {
			t.Error("a build that reads no manifest offers Check for Updates…")
		}
		checked := 0
		ownUpdates, checkUpdates = true, func() { checked++ }
		bar := mainMenu("zh-Hans")
		defer bar.Send(selRelease)
		check := bar.Send(selItemAtIndex, 0).Send(sel("submenu")).Send(selItemAtIndex, 2)
		if title := apple.GoString(check.Send(sel("title"))); title != "检查更新…" || objc.Send[objc.SEL](check, sel("action")) != sel("checkForUpdates:") {
			t.Fatalf("Check for Updates… is %q, action %v, want checkForUpdates:", title, objc.Send[objc.SEL](check, sel("action")))
		}
		check.Send(sel("target")).Send(sel("checkForUpdates:"), objc.ID(0))
		if checked != 1 {
			t.Errorf("Check for Updates… ran the app's check %d times, want once", checked)
		}
	})
}
