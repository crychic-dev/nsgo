package updater

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// Phase is what an in-app update is doing on Linux, Windows, macOS and Android.
type Phase = core.UpdatePhase

const (
	// PhaseIdle says no update is downloading, waiting or installing.
	PhaseIdle = core.UpdateIdle
	// PhaseDownloading says an update package is streaming to disk (Download).
	PhaseDownloading = core.UpdateDownloading
	// PhaseInstalling says the verified package is being installed (Install).
	PhaseInstalling = core.UpdateInstalling
	// PhaseReady says a verified package is downloaded and waits to be installed (Install, InstallOnQuit).
	PhaseReady = core.UpdateReady
)

// ErrGone is what Download fails with once every source of the update's package answered 404 or 410, as when a later release replaced it: a new check (Find) finds what to download instead.
var ErrGone = core.ErrUpdateGone

// Update is what a check found (Find). App and Current are the app's name and running version. Release is the newest release the copy takes, its Version "" when Current is the newest, and Releases lists the releases since Current, newest first: Release first, then those it supersedes, whose notes say what changed since, where the feed lists them (Linux, Windows, macOS and Android read them from the release manifest, which keeps as many as nsgo sign feed -keep says).
//
// Size is the size of the package this copy downloads and installs itself (Download), 0 when it cannot: then the app offers Release.Page. Restart says the platform prepared the update itself and applies it by restarting, as a web app's reload does, Version "" when it names none. Shown says the platform's own updater showed what it found in windows of its own, as Google Play's in-app update flow does. Managed and Store say who updates the copy where that is not the app (ManagedDevelopment, ManagedChannel, ManagedStore), which is no error. Err says why the check failed.
type Update struct {
	App, Current string
	Release
	Releases []Release
	Size     int64
	Restart  bool
	Shown    bool
	Managed  Managed
	Store    string
	Err      error

	check core.UpdateCheck
}

// Found reports whether the check found an update to offer: a newer release, or one the platform prepared.
func (u Update) Found() bool {
	return u.Err == nil && !u.Shown && (u.Version != "" || u.Restart) && u.Managed != ManagedDevelopment && u.Managed != ManagedChannel && u.Managed != ManagedStore
}

// updateOf is the Update c, a check's answer, says, for a copy that installs packages itself when installs, with its notes in the language the app shows under cx.
func updateOf(cx *core.Scope, c core.UpdateCheck, installs bool) Update {
	u := Update{App: c.App, Current: c.Current, Restart: c.Restart, Shown: c.Shown, Managed: c.Managed, Store: c.Store, Err: c.Err, check: c}
	if u.Releases = releasesOf(cx, c.Releases); len(u.Releases) > 0 {
		u.Release = u.Releases[0]
	}
	if installs && c.Download != "" {
		u.Size = c.Size
	}
	return u
}

// Config is how the app updates, set at run time before nsgo.Run (Configure), in place of what nsgo build built in from nsgo.yaml's updates, for builds made outside nsgo build, such as with a plain go build, Nix or another build system, and for apps that decide at run time. A zero field keeps the build's: nsgo.yaml's value in a build of nsgo build, none in another.
//
// It applies where NSGo's own updater reads the release manifest: on Linux, Windows, Android and macOS; Policy applies on Linux, Windows and macOS.
type Config struct {
	// Version and Build are the running version as users see it and the build number releases are compared with, Build "" for Version; "" keeps nsgo.yaml's version and build_number.
	Version, Build string
	// Feed is the https URL of the release manifest (nsgo-update.yaml) of the default stream and of each release channel Feeds does not name, in place of the one nsgo.yaml's updates.feed gives; Feeds maps a release channel to its own manifest's URL. A build nsgo build did not make that names a feed updates itself, as one of the direct channel does; one nsgo dev runs never checks, and builds of the none, store and steam channels keep checking nothing.
	Feed  string
	Feeds map[string]string
	// Keys are the public keys the manifest must be signed by, each written as nsgo.yaml's updates.key is, such as nsgo keygen prints it, in place of updates.key: a manifest verifies when every signature by one of them does and it carries at least one, so an app can trust an old key beside a new one. A key that does not parse fails the checks.
	Keys []string
	// Mirrors are the https URL prefixes the manifest and its packages are read through before their origin, in place of nsgo.yaml's updates.mirrors; an empty list reads from the origin alone. SetMirrors still replaces them with its user's choice.
	Mirrors []string
	// Channels maps a release channel to the others whose releases it takes besides its own, followed transitively, such as "nightly" to "beta" and "beta" to "": the app decides which channels exist and which take which. A channel it does not name takes its own and the default stream's. SetChannel chooses among them.
	Channels map[string][]string
	// Target is the target whose packages the copy installs, such as linux_x64, in place of the one nsgo build built for; a build nsgo build did not make takes the platform's it runs on.
	Target string
	// Schedule is when the app checks and downloads on its own, in place of nsgo.yaml's updates.automatic, automatic_downloads and interval, until its user chooses (SetAutomaticChecks, SetAutomaticDownloads); nil keeps the build's.
	Schedule *Schedule
	// Policy chooses how the running copy updates from what NSGo found out about where it came from, nil for DefaultPolicy. It is asked once as the app starts, and the result is reported through Status and CapabilityOf. An action the copy cannot take offers the release's page instead: a package where neither dpkg, pacman nor NSGo's setup owns the copy, as releases carry no other, or the setup's in a directory the app may not write, or a replacement of anything but an AppImage or a portable Windows executable whose directory is writable or a macOS bundle the app may replace (Origin.Writable). A policy may read what the app keeps of its own, such as its user's earlier answer to whether to update a copy their package manager installed. Builds that check nothing never ask it.
	Policy func(Origin) Action
}

// Schedule is when the app checks for updates and downloads them on its own by default (Config.Schedule). Checks has nsgo.Run check in the background as the app starts and comes back, every Interval, 0 for a day (CheckDaily). Downloads has such a check download what it finds and install it as the app quits (InstallOnQuit), on Linux, Windows and macOS; Android, whose installer the user confirms, downloads it and offers to install it.
type Schedule struct {
	Checks, Downloads bool
	Interval          time.Duration
}
