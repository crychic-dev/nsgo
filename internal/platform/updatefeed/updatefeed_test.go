package updatefeed

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/imageload"
	"github.com/nsgo-dev/nsgo/internal/platform/updates"
	"github.com/nsgo-dev/nsgo/internal/updatemanifest"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

const manifestURL = "https://example.com/releases/latest/download/nsgo-update.yaml"

var published = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// site serves files by URL through the platform's HTTP client, recording what was asked.
type site struct {
	mu    sync.Mutex
	files map[string][]byte
	asked []string
}

func serve(t *testing.T, files map[string][]byte) *site {
	t.Helper()
	s := &site{files: files}
	was, wasNoRedirect := imageload.HTTP, imageload.HTTPNoRedirect
	imageload.HTTPNoRedirect = nil
	imageload.HTTP = func(_ context.Context, url string, _ imageload.Header, _ imageload.Progress) (*imageload.Response, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked = append(s.asked, url)
		if data, ok := s.files[url]; ok {
			return &imageload.Response{Status: 200, Body: data}, nil
		}
		return &imageload.Response{Status: 404}, nil
	}
	wasNow := now
	now = func() time.Time { return published.AddDate(0, 0, 2) }
	t.Cleanup(func() { imageload.HTTP, imageload.HTTPNoRedirect, now = was, wasNoRedirect, wasNow })
	return s
}

func linuxRelease(channel, build string, days int) updatemanifest.Release {
	return updatemanifest.Release{
		Version: build + ".0", Build: build, Channel: channel, Published: published.AddDate(0, 0, days),
		Page:  "https://example.com/releases/" + build,
		Notes: map[string]updatemanifest.Notes{"": {Text: "- Faster"}, "zh-Hans": {File: updatemanifest.NotesFile{URL: "notes-" + build + ".zh-Hans.md", Size: 7, SHA256: strings.Repeat("05", 32)}}},
		Targets: map[string][]updatemanifest.Package{
			"linux_x64": {
				{URL: "hello_" + build + "_amd64.deb", Size: 3, SHA256: strings.Repeat("01", 32), Kind: updatemanifest.Deb},
				{URL: "hello-" + build + "-linux-x64.pkg.tar.zst", Size: 4, SHA256: strings.Repeat("02", 32), Kind: updatemanifest.Pacman},
				{URL: "https://cdn.example/hello-" + build + "-linux-x64.AppImage", Size: 5, SHA256: strings.Repeat("03", 32), Kind: updatemanifest.AppImage},
			},
			"android_arm64": {{URL: "hello-" + build + ".apk", Size: 6, SHA256: strings.Repeat("04", 32), Kind: updatemanifest.APK}},
		},
	}
}

func signed(t *testing.T, key updatekey.SecretKey, releases ...updatemanifest.Release) []byte {
	t.Helper()
	m := updatemanifest.Manifest{Name: "Hello", Releases: releases}
	body, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	data, err := updatemanifest.Sign(body, nil, key)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func config(key updatekey.SecretKey, target string) updates.Config {
	return updates.Config{App: "Hello", Version: "1.0", Build: "10", Channel: "direct",
		Manifest: manifestURL, ManifestKey: key.Public().String(), Target: target}
}

func TestFindSelectsThePackageThePolicyChose(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.MLDSA65Ed25519)
	serve(t, map[string][]byte{manifestURL: signed(t, key, linuxRelease("", "11", 0))})
	base := config(key, "linux_x64")
	for _, tc := range []struct {
		name   string
		origin driver.UpdateOrigin
		action driver.UpdateAction
		want   string
		size   int64
	}{
		{"dpkg", driver.UpdateOrigin{Kind: driver.UpdateOriginPackage, Manager: "dpkg", Package: "hello"}, driver.UpdateActionPackage, "https://example.com/releases/latest/download/hello_11_amd64.deb", 3},
		{"pacman", driver.UpdateOrigin{Kind: driver.UpdateOriginPackage, Manager: "pacman", Package: "hello"}, driver.UpdateActionPackage, "https://example.com/releases/latest/download/hello-11-linux-x64.pkg.tar.zst", 4},
		{"AppImage", driver.UpdateOrigin{Kind: driver.UpdateOriginAppImage, Writable: true}, driver.UpdateActionReplace, "https://cdn.example/hello-11-linux-x64.AppImage", 5},
		{"page", driver.UpdateOrigin{Kind: driver.UpdateOriginBinary}, driver.UpdateActionPage, "", 0},
	} {
		c := base
		c.Origin, c.Action, c.PageOnly = tc.origin, tc.action, tc.action == driver.UpdateActionPage
		got := Find(context.Background(), c, driver.UpdateRequest{}, Linux(c))
		if got.Err != "" || got.Version != "11.0" || got.URL != "https://example.com/releases/11" || len(got.Releases) != 1 || got.Releases[0].Notes[0].Text != "- Faster" {
			t.Fatalf("%s: %+v", tc.name, got)
		}
		if got.Download != tc.want || got.Size != tc.size || (tc.want != "" && !slices.Equal(got.Sources, []string{tc.want})) {
			t.Errorf("%s: download %q (%d bytes) from %q, want %q", tc.name, got.Download, got.Size, got.Sources, tc.want)
		}
		if tc.want != "" && got.SHA256 != strings.Repeat("0"+string(rune('0'+tc.size-2)), 32) {
			t.Errorf("%s: SHA-256 %s", tc.name, got.SHA256)
		}
	}

	// Android takes its target's APK.
	c := config(key, "android_arm64")
	got := Find(context.Background(), c, driver.UpdateRequest{}, Android)
	if got.Download != "https://example.com/releases/latest/download/hello-11.apk" || got.Size != 6 {
		t.Errorf("Android: %+v", got)
	}
	// A target the release lists nothing for has no newer release.
	c.Target = "linux_arm64"
	if got := Find(context.Background(), c, driver.UpdateRequest{}, Android); got.Version != "" || got.Err != "" {
		t.Errorf("another target: %+v", got)
	}
}

// macOS takes the first disk image or zip of the app the release lists, as the update policy has a writable bundle replace itself, and the page alone otherwise.
func TestFindSelectsTheMacPackage(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.MLDSA65Ed25519)
	release := linuxRelease("", "11", 0)
	release.Targets["macos_universal"] = []updatemanifest.Package{
		{URL: "Hello-11-macos-universal.dmg", Size: 7, SHA256: strings.Repeat("05", 32), Kind: updatemanifest.DMG},
		{URL: "Hello-11-macos-universal.zip", Size: 8, SHA256: strings.Repeat("06", 32), Kind: updatemanifest.Zip},
	}
	zipFirst := linuxRelease("", "11", 0)
	zipFirst.Targets["macos_universal"] = []updatemanifest.Package{release.Targets["macos_universal"][1], release.Targets["macos_universal"][0]}
	bundle := driver.UpdateOrigin{Kind: driver.UpdateOriginBundle, Path: "/Applications/Hello.app", Writable: true}
	for _, tc := range []struct {
		name     string
		release  updatemanifest.Release
		action   driver.UpdateAction
		writable bool
		want     string
	}{
		{"disk image", release, driver.UpdateActionReplace, true, "https://example.com/releases/latest/download/Hello-11-macos-universal.dmg"},
		{"zip first", zipFirst, driver.UpdateActionReplace, true, "https://example.com/releases/latest/download/Hello-11-macos-universal.zip"},
		{"unwritable", release, driver.UpdateActionPage, false, ""},
	} {
		serve(t, map[string][]byte{manifestURL: signed(t, key, tc.release)})
		c := config(key, "macos_universal")
		c.Origin, c.Origin.Writable, c.Action, c.PageOnly = bundle, tc.writable, tc.action, tc.action == driver.UpdateActionPage
		got := Find(context.Background(), c, driver.UpdateRequest{}, Mac(c))
		if got.Err != "" || got.Version != "11.0" || got.URL != "https://example.com/releases/11" || got.Download != tc.want {
			t.Errorf("%s: %+v, want download %q", tc.name, got, tc.want)
		}
	}
}

func TestFindVerifiesTheManifest(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.Ed25519)
	other, _ := updatekey.Generate(updatekey.Ed25519)
	c := config(key, "android_arm64")
	m := updatemanifest.Manifest{Releases: []updatemanifest.Release{linuxRelease("", "11", 0)}}
	unsigned, _ := m.Marshal()
	tampered := signed(t, key, linuxRelease("", "11", 0))
	tampered = []byte(strings.Replace(string(tampered), "size: 6", "size: 7", 1))
	for name, body := range map[string][]byte{"unsigned": unsigned, "another key": signed(t, other, linuxRelease("", "11", 0)), "tampered": tampered} {
		serve(t, map[string][]byte{manifestURL: body})
		if got := Find(context.Background(), c, driver.UpdateRequest{}, Android); got.Err == "" || got.Version != "" || got.Download != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	c.ManifestKey = "not a key"
	if got := Find(context.Background(), c, driver.UpdateRequest{}, Android); !strings.Contains(got.Err, "key") {
		t.Errorf("a bad key: %+v", got)
	}
	// A build that checks nothing reads nothing.
	s := serve(t, nil)
	c.Channel = "none"
	if got := Find(context.Background(), c, driver.UpdateRequest{}, Android); got.Managed != driver.UpdateManagedChannel || len(s.asked) != 0 {
		t.Errorf("none channel: %+v, asked %q", got, s.asked)
	}
}

func TestFindTakesChannelsAndRollouts(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.Ed25519)
	phased := linuxRelease("", "12", 1)
	phased.PhasedRollout = 24 * time.Hour
	serve(t, map[string][]byte{manifestURL: signed(t, key, linuxRelease("", "11", 0), phased, linuxRelease("beta", "13", 0))})
	c := config(key, "android_arm64")
	for _, tc := range []struct {
		name string
		r    driver.UpdateRequest
		want string
	}{
		// A manual check takes the phased release at once.
		{"manual", driver.UpdateRequest{}, "12.0"},
		// A day after its release, group 1 has it and group 2 not yet.
		{"group 1", driver.UpdateRequest{Phased: true, RolloutID: 8}, "12.0"},
		{"group 2", driver.UpdateRequest{Phased: true, RolloutID: 9}, "11.0"},
		// Beta takes its own and the default stream's.
		{"beta", driver.UpdateRequest{Channel: "beta"}, "13.0"},
	} {
		if got := Find(context.Background(), c, tc.r, Android); got.Version != tc.want {
			t.Errorf("%s: %+v, want %s", tc.name, got, tc.want)
		}
	}
	c.Build = "13"
	if got := Find(context.Background(), c, driver.UpdateRequest{Channel: "beta"}, Android); got.Version != "" || got.Err != "" {
		t.Errorf("up to date: %+v", got)
	}
}

func TestFindReadsThroughMirrors(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.Ed25519)
	m1, m2 := "https://m1.example/", "https://m2.example/"
	pkg := "https://example.com/releases/latest/download/hello-11.apk"
	s := serve(t, map[string][]byte{m2 + manifestURL: signed(t, key, linuxRelease("", "11", 0))})
	c := config(key, "android_arm64")
	c.Mirrors = []string{m1, "http://plain.example/", m2}

	// The build's mirrors, without the one that is not https, before the origin; the package's sources follow the same order, the one that served first.
	got := Find(context.Background(), c, driver.UpdateRequest{}, Android)
	if got.Err != "" || got.Version != "11.0" {
		t.Fatalf("Find = %+v", got)
	}
	// The origin is asked after the mirror that served, in case its manifest is newer.
	if want := []string{m1 + manifestURL, m2 + manifestURL, manifestURL}; !slices.Equal(s.asked, want) {
		t.Errorf("asked %q, want %q", s.asked, want)
	}
	if want := []string{m2 + pkg, m1 + pkg, pkg}; got.Download != pkg || !slices.Equal(got.Sources, want) {
		t.Errorf("package %q from %q, want %q", got.Download, got.Sources, want)
	}
	// A release's notes file, beside the manifest, reads from the same sources in the same order.
	notes := "https://example.com/releases/latest/download/notes-11.zh-Hans.md"
	if n := got.Releases[0].Notes; len(n) != 2 || n[0].Language != "" || n[1].Language != "zh-Hans" || n[1].Text != "" || n[1].URL != notes ||
		n[1].Size != 7 || n[1].SHA256 != strings.Repeat("05", 32) || !slices.Equal(n[1].Sources, []string{m2 + notes, m1 + notes, notes}) {
		t.Errorf("notes %+v", n)
	}
	if got.Source != m2 || got.Accepted[manifestURL] != "11" {
		t.Errorf("served by %q, accepted %v", got.Source, got.Accepted)
	}

	// The next check starts with the mirror that served.
	s.asked = nil
	next := Find(context.Background(), c, driver.UpdateRequest{Source: got.Source, Accepted: got.Accepted}, Android)
	if next.Version != "11.0" || !slices.Equal(s.asked, []string{m2 + manifestURL, manifestURL}) {
		t.Errorf("next check: %+v, asked %q", next, s.asked)
	}

	// The app's own list replaces the build's; an empty one reads the origin alone.
	s.asked = nil
	s.files[manifestURL] = s.files[m2+manifestURL]
	got = Find(context.Background(), c, driver.UpdateRequest{Mirrors: []string{}}, Android)
	if got.Version != "11.0" || !slices.Equal(s.asked, []string{manifestURL}) || !slices.Equal(got.Sources, []string{pkg}) || got.Source != updatemanifest.OriginSource {
		t.Errorf("no mirrors: %+v, asked %q", got, s.asked)
	}

	// Nothing serving it fails, keeping what the last check kept.
	s.files = nil
	r := driver.UpdateRequest{Source: m2, Accepted: map[string]string{manifestURL: "11"}}
	got = Find(context.Background(), c, r, Android)
	if got.Err == "" || got.Source != m2 || !maps.Equal(got.Accepted, r.Accepted) {
		t.Errorf("no source: %+v", got)
	}
}

func TestFindRefusesAReplayedManifest(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.Ed25519)
	mirror := "https://m.example/"
	s := serve(t, map[string][]byte{
		// The mirror still serves the manifest of 11, after the origin's has moved on to 12.
		mirror + manifestURL: signed(t, key, linuxRelease("", "11", 0)),
		manifestURL:          signed(t, key, linuxRelease("", "12", 1)),
	})
	c := config(key, "android_arm64")
	c.Mirrors = []string{mirror}
	r := driver.UpdateRequest{Accepted: map[string]string{manifestURL: "12"}}
	got := Find(context.Background(), c, r, Android)
	if got.Err != "" || got.Version != "12.0" || got.Source != updatemanifest.OriginSource {
		t.Errorf("Find = %+v: the replay was not passed over", got)
	}
	// Without the origin, the replay offers nothing.
	delete(s.files, manifestURL)
	got = Find(context.Background(), c, driver.UpdateRequest{Accepted: r.Accepted}, Android)
	if got.Version != "" || !strings.Contains(got.Err, "older") {
		t.Errorf("only the replay: %+v", got)
	}
	// What was accepted is not changed by the request's map.
	if r.Accepted[manifestURL] != "12" {
		t.Errorf("the request's map changed: %v", r.Accepted)
	}
}

// A shared deadline: a mirror that hangs leaves the origin time to answer.
func TestFindSharesTheDeadline(t *testing.T) {
	key, _ := updatekey.Generate(updatekey.Ed25519)
	serve(t, nil)
	body := signed(t, key, linuxRelease("", "11", 0))
	driver.SetUpdateHTTP(func(ctx context.Context, url string, _ map[string][]string, w io.Writer, _ func(int64, int64)) (int, map[string][]string, error) {
		if url != manifestURL {
			<-ctx.Done()
			return 0, nil, ctx.Err()
		}
		_, err := w.Write(body)
		return 200, nil, err
	})
	t.Cleanup(func() { driver.SetUpdateHTTP(nil) })
	c := config(key, "android_arm64")
	c.Mirrors = []string{"https://hang.example/"}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if got := Find(ctx, c, driver.UpdateRequest{}, Android); got.Version != "11.0" || got.Source != updatemanifest.OriginSource {
		t.Errorf("Find = %+v", got)
	}
	if ctx.Err() != nil {
		t.Errorf("the check ran out of time: %v", ctx.Err())
	}
}

func TestMirrors(t *testing.T) {
	got := Mirrors([]string{"https://m.example/", "http://m.example/", "", "https://user@m.example/", "m.example", "https://m.example/a b", "https://m2.example/p/"})
	if want := []string{"https://m.example/", "https://m2.example/p/"}; !slices.Equal(got, want) {
		t.Errorf("Mirrors = %q, want %q", got, want)
	}
}

// The app's runtime configuration names which channels take which, a manifest per channel and several keys; the answer lists the releases since the running build.
func TestFindFollowsTheRuntimeConfiguration(t *testing.T) {
	old, _ := updatekey.Generate(updatekey.Ed25519)
	key, _ := updatekey.Generate(updatekey.MLDSA65Ed25519)
	const betaURL = "https://beta.example/nsgo-update.yaml"
	serve(t, map[string][]byte{
		manifestURL: signed(t, key, linuxRelease("", "11", 0), linuxRelease("", "12", 1)),
		betaURL:     signed(t, old, linuxRelease("beta", "13", 1), linuxRelease("nightly", "14", 1)),
	})
	c := config(key, "android_arm64")
	c.ManifestKey = old.Public().String() + " " + key.Public().String()
	c.Feeds = map[string]string{"beta": betaURL, "nightly": betaURL}
	got := Find(context.Background(), c, driver.UpdateRequest{Channel: "beta"}, Android)
	if got.Err != "" || got.Version != "13.0" {
		t.Fatalf("beta found %+v", got)
	}
	var builds []string
	for _, r := range got.Releases {
		builds = append(builds, r.Channel+"/"+r.Build)
	}
	if want := []string{"beta/13", "/12", "/11"}; !slices.Equal(builds, want) {
		t.Errorf("releases since 10 = %q, want %q", builds, want)
	}
	if r := got.Releases[1]; r.Version != "12.0" || r.Page != "https://example.com/releases/12" || r.Notes[0].Text != "- Faster" || !r.Published.Equal(published.AddDate(0, 0, 1)) {
		t.Errorf("release 12 = %+v", r)
	}
	// A channel the app says takes only beta leaves the default stream out.
	c.Channels = map[string][]string{"nightly": {"beta"}, "beta": nil}
	if got := Find(context.Background(), c, driver.UpdateRequest{Channel: "nightly"}, Android); got.Version != "14.0" || len(got.Releases) != 2 {
		t.Errorf("nightly found %+v", got)
	}
	// A key that is not one fails the check rather than trusting none.
	c.ManifestKey = "not-a-key"
	if got := Find(context.Background(), c, driver.UpdateRequest{}, Android); got.Err == "" || got.Version != "" {
		t.Errorf("a bad key found %+v", got)
	}
}
