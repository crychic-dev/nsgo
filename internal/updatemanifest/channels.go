package updatemanifest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/internal/appcast"
	"github.com/nsgo-dev/nsgo/updater/updatekey"
)

// Release channels are a mechanism: NSGo names none but the default stream, "", and fixes neither which channels a release may be on nor where their manifests are. An app says which channels a channel takes (Channels) and where each one's manifest is (Feed); a check reads those manifests (Find) and takes the newest release they allow (Select); and a release tool keeps a feed of several channels' releases (Merge).

// RolloutGroups is how many groups a phased rollout splits installations into, as Sparkle's: group g takes a release g intervals after its publication.
const RolloutGroups = 7

// Channels maps a release channel to the others whose releases it takes besides its own, such as beta to the default stream "", followed transitively. The app says which channels exist and which take which; a channel it does not name takes its own releases and the default stream's, as Sparkle's channels do, so a nil Channels is that default.
type Channels map[string][]string

// Allowed lists the release channels an installation that chose channel takes: channel itself first, then what Channels says it takes, transitively.
func (c Channels) Allowed(channel string) []string {
	allowed := []string{channel}
	for i := 0; i < len(allowed); i++ {
		takes, ok := c[allowed[i]]
		if !ok && allowed[i] != "" {
			takes = []string{""}
		}
		for _, other := range takes {
			if !slices.Contains(allowed, other) {
				allowed = append(allowed, other)
			}
		}
	}
	return allowed
}

// Query is what an installation takes from a manifest.
type Query struct {
	// Target is the installation's target, such as linux_x64: a release must list packages for it. "" takes a release of any target.
	Target string
	// Build is the running build: a release must be newer. "" takes any.
	Build string
	// Channels lists the release channels it takes, such as Channels.Allowed gives; nil takes the default stream alone.
	Channels []string
	// Group is the installation's phased rollout group, 0 to RolloutGroups-1, which a background check gives; a manual check gives 0, which takes a phased release at once.
	Group int
	// Now is the time a phased rollout is measured at.
	Now time.Time
}

// takes reports whether q takes r, newer or not.
func (q *Query) takes(r *Release) bool {
	return q.lists(r) && r.RolledOut(q.Group, q.Now)
}

// lists reports whether r is on one of q's channels and lists packages for its target, whatever its rollout.
func (q *Query) lists(r *Release) bool {
	channels := q.Channels
	if channels == nil {
		channels = []string{""}
	}
	return slices.Contains(channels, r.Channel) && (q.Target == "" || len(r.Targets[q.Target]) > 0)
}

// RolledOut reports whether the release has reached rollout group by now: group g takes a phased release g intervals after its publication, group 0 takes it at once, and every group takes one without a rollout.
func (r *Release) RolledOut(group int, now time.Time) bool {
	if r.PhasedRollout <= 0 {
		return true
	}
	group = ((group % RolloutGroups) + RolloutGroups) % RolloutGroups
	if group == 0 {
		return true
	}
	if r.PhasedRollout > math.MaxInt64/time.Duration(group) {
		return false
	}
	return !now.Before(r.Published.Add(time.Duration(group) * r.PhasedRollout))
}

// Select is the index of the newest release q takes that is newer than its build, -1 for none. When two allowed channels list the same build, the channel listed earlier in q.Channels wins. Each release's phased rollout applies to it alone, so a group a channel's newest release has not reached yet may take another channel's.
func (m *Manifest) Select(q Query) int {
	channels := q.Channels
	if channels == nil {
		channels = []string{""}
	}
	best := -1
	for i := range m.Releases {
		r := &m.Releases[i]
		if !q.takes(r) || (q.Build != "" && appcast.Compare(r.Build, q.Build) <= 0) {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		c := appcast.Compare(r.Build, m.Releases[best].Build)
		if c > 0 || (c == 0 && slices.Index(channels, r.Channel) < slices.Index(channels, m.Releases[best].Channel)) {
			best = i
		}
	}
	return best
}

// Since lists the releases between q's build and release i, which Select chose, newest first, release i first: those on q's channels that list its target, newer than its build and no newer than release i, whatever their phased rollouts, as release i carries what they changed. Where allowed channels list one build twice, the channel listed earlier in q.Channels wins, as in Select.
func (m *Manifest) Since(q Query, i int) []int {
	if i < 0 || i >= len(m.Releases) {
		return nil
	}
	channels := q.Channels
	if channels == nil {
		channels = []string{""}
	}
	top := m.Releases[i].Build
	since := []int{i}
	for j := range m.Releases {
		r := &m.Releases[j]
		if j == i || !slices.Contains(channels, r.Channel) || (q.Target != "" && len(r.Targets[q.Target]) == 0) ||
			(q.Build != "" && appcast.Compare(r.Build, q.Build) <= 0) || appcast.Compare(r.Build, top) >= 0 {
			continue
		}
		if k := slices.IndexFunc(since, func(k int) bool { return appcast.Compare(m.Releases[k].Build, r.Build) == 0 }); k >= 0 {
			if slices.Index(channels, r.Channel) < slices.Index(channels, m.Releases[since[k]].Channel) {
				since[k] = j
			}
			continue
		}
		since = append(since, j)
	}
	slices.SortStableFunc(since[1:], func(a, b int) int { return appcast.Compare(m.Releases[b].Build, m.Releases[a].Build) })
	return since
}

// Feed says where each release channel's manifest is: one feed of every channel, a manifest per channel, or both.
type Feed struct {
	// URL is the manifest of the default stream, and of each channel Channels does not name.
	URL string
	// Channels maps a release channel to its own manifest's URL.
	Channels map[string]string
}

// URLs lists the manifests that hold the releases of channels, each once, in the order of the channels that name them first.
func (f Feed) URLs(channels []string) []string {
	if channels == nil {
		channels = []string{""}
	}
	var urls []string
	for _, channel := range channels {
		u, ok := f.Channels[channel]
		if !ok {
			u = f.URL
		}
		if u != "" && !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls
}

// Sources lists where to read rawURL from, in order: each mirror, an https URL prefix put before the full URL, then rawURL itself.
func Sources(rawURL string, mirrors []string) []string {
	sources := make([]string, 0, len(mirrors)+1)
	for _, mirror := range mirrors {
		if mirror != "" {
			sources = append(sources, mirror+rawURL)
		}
	}
	return append(sources, rawURL)
}

// Getter reads a URL, through the app's HTTP client or a test's.
type Getter func(ctx context.Context, url string) ([]byte, error)

// Found is a release Find selected.
type Found struct {
	Release
	// Manifest is the URL of the manifest that listed it, at its origin rather than a mirror: its packages' relative URLs resolve against it (Package.Resolve), and mirrors then apply to them as to the manifest.
	Manifest string
	// Since lists the releases since the running build, newest first, this one first (Manifest.Since).
	Since []Release
}

// OriginSource names the origin among a check's sources, where a mirror goes by its prefix.
const OriginSource = "origin"

// ErrReplayed says a source served a manifest older than one accepted before from the same URL, as a mirror or a cache replaying an old manifest would.
var ErrReplayed = errors.New("the manifest is older than one accepted before")

// Reader reads a feed's manifests through mirrors, and remembers which source served and how new each manifest was.
type Reader struct {
	Feed Feed
	// Mirrors are https URL prefixes, each put before a manifest's full URL, tried in order before the origin.
	Mirrors []string
	// Source is the source that served the last check, a mirror's prefix or OriginSource, which Find tries first; "" keeps Mirrors' order. Find leaves in it the source that served the first manifest it read.
	Source string
	Get    Getter
	Keys   []updatekey.PublicKey
	// Accepted maps each manifest's URL to the newest build accepted from it on the installation's channels and target. Find passes over a source that serves one whose newest build, of any channel, is older (ErrReplayed), and records the newest build of each manifest it accepts that the query takes, whatever its rollout; nil starts empty.
	Accepted map[string]string
}

// Prefixes lists what Find puts before a URL, in the order it tries them: Source, then each mirror, then "" for the origin.
func (r *Reader) Prefixes() []string {
	var prefixes []string
	for _, mirror := range r.Mirrors {
		if mirror != "" && !slices.Contains(prefixes, mirror) {
			prefixes = append(prefixes, mirror)
		}
	}
	prefixes = append(prefixes, "")
	first := r.Source
	if first == OriginSource {
		first = ""
	} else if first == "" {
		return prefixes
	}
	if i := slices.Index(prefixes, first); i > 0 {
		prefixes = slices.Insert(slices.Delete(prefixes, i, i+1), 0, first)
	}
	return prefixes
}

// Sources lists where Find reads rawURL from, in order: each of Prefixes put before it.
func (r *Reader) Sources(rawURL string) []string {
	prefixes := r.Prefixes()
	sources := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		sources[i] = prefix + rawURL
	}
	return sources
}

// Find reads the manifest of each URL r's feed gives for q's channels, from its sources in order (Sources), keeping the first that parses, verifies with r's keys and is no older than r accepted before, or the origin's when a mirror served and the origin's lists a newer build (OriginCheck), and selects the newest release they list together (Select). The sources share ctx's deadline: each in turn has an equal share of what is left of it, so a source that hangs leaves time for the rest. It returns nil when none is newer, and an error naming each manifest no source served, beside the release another manifest gave if there is one.
func (r *Reader) Find(ctx context.Context, q Query) (*Found, error) {
	var all Manifest
	var from []string
	var errs []error
	served := ""
	for _, u := range r.Feed.URLs(q.Channels) {
		f, prefix, err := r.read(ctx, u, &q)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", u, err))
			continue
		}
		if served == "" {
			served = cmp.Or(prefix, OriginSource)
		}
		for _, rel := range f.Releases {
			all.Releases = append(all.Releases, rel)
			from = append(from, u)
		}
	}
	if served != "" {
		r.Source = served
	}
	var found *Found
	if i := all.Select(q); i >= 0 {
		found = &Found{Release: all.Releases[i], Manifest: from[i]}
		for _, j := range all.Since(q, i) {
			found.Since = append(found.Since, all.Releases[j])
		}
	}
	return found, errors.Join(errs...)
}

// Find reads feed's manifests through mirrors with a Reader that remembers nothing (Reader.Find).
func Find(ctx context.Context, feed Feed, mirrors []string, get Getter, keys []updatekey.PublicKey, q Query) (*Found, error) {
	r := Reader{Feed: feed, Mirrors: mirrors, Get: get, Keys: keys}
	return r.Find(ctx, q)
}

// OriginCheck bounds how long a check waits for the origin's manifest after a mirror served one: a mirror is not trusted to be current, so the origin is still asked, and its manifest is taken instead when it lists a newer build; an origin that cannot be reached in that time leaves the mirror's.
const OriginCheck = 5 * time.Second

// read reads the manifest at u from the first of r's sources that serves one signed by r's keys and no older than accepted before, and the prefix that served it. When a mirror served, the origin is asked as well, within OriginCheck, and served instead when its manifest lists a newer build, so a mirror replaying a signed manifest cannot keep an installation from a release its origin lists.
func (r *Reader) read(ctx context.Context, u string, q *Query) (*File, string, error) {
	prefixes := r.Prefixes()
	var errs []error
	for i, prefix := range prefixes {
		f, err := r.readFrom(ctx, prefix+u, u, len(prefixes)-i)
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if prefix != "" && !slices.Contains(prefixes[:i], "") {
			if origin := r.crossCheck(ctx, u); origin != nil && appcast.Compare(origin.Newest(), f.Newest()) > 0 {
				f, prefix = origin, ""
			}
		}
		r.accept(u, f, q)
		return f, prefix, nil
	}
	return nil, "", errors.Join(errs...)
}

// crossCheck reads the manifest at u from its origin within OriginCheck, nil when the origin does not serve one that verifies and is no older than accepted before.
func (r *Reader) crossCheck(ctx context.Context, u string) *File {
	ctx, cancel := context.WithTimeout(ctx, OriginCheck)
	defer cancel()
	f, err := r.readFrom(ctx, u, u, 1)
	if err != nil {
		return nil
	}
	return f
}

// readFrom reads source, one of left sources still to try for the manifest at u, within its share of ctx's deadline, and refuses a manifest listing an older newest build than accepted before from u.
func (r *Reader) readFrom(ctx context.Context, source, u string, left int) (*File, error) {
	if deadline, ok := ctx.Deadline(); ok && left > 1 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(left))
		defer cancel()
	}
	data, err := r.Get(ctx, source)
	if err != nil {
		return nil, err
	}
	f, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := f.Verify(r.Keys...); err != nil {
		return nil, err
	}
	newest := f.Newest()
	if before := r.Accepted[u]; before != "" && appcast.Compare(newest, before) < 0 {
		return nil, fmt.Errorf("%w: %s lists build %s, and build %s was accepted before", ErrReplayed, source, newest, before)
	}
	return f, nil
}

// accept records the newest build f lists among the releases q takes on its channels and target, whatever their rollout, as accepted from u, unless an earlier one was newer. Only those count: a manifest of other channels or targets, served at u, says nothing about what u serves the installation, so it cannot make u's own manifest look like a replay.
func (r *Reader) accept(u string, f *File, q *Query) {
	newest := ""
	for i := range f.Releases {
		rel := &f.Releases[i]
		if q.lists(rel) && (newest == "" || appcast.Compare(rel.Build, newest) > 0) {
			newest = rel.Build
		}
	}
	if newest == "" {
		return
	}
	if before := r.Accepted[u]; before != "" && appcast.Compare(newest, before) <= 0 {
		return
	}
	if r.Accepted == nil {
		r.Accepted = map[string]string{}
	}
	r.Accepted[u] = newest
}

// Newest is the newest build the manifest lists, "" for none.
func (m *Manifest) Newest() string {
	newest := ""
	for _, r := range m.Releases {
		if newest == "" || appcast.Compare(r.Build, newest) > 0 {
			newest = r.Build
		}
	}
	return newest
}

// Merge adds releases to a feed's: one of the same channel and build replaces the feed's, and each channel keeps its keep newest releases, dropping the older ones they supersede. The result lists the default stream first, then the channels by name, each newest first.
func Merge(feed []Release, keep int, releases ...Release) []Release {
	merged := slices.Clone(feed)
	for _, r := range releases {
		if i := slices.IndexFunc(merged, func(o Release) bool { return o.Channel == r.Channel && appcast.Compare(o.Build, r.Build) == 0 }); i >= 0 {
			merged[i] = r
		} else {
			merged = append(merged, r)
		}
	}
	slices.SortStableFunc(merged, func(a, b Release) int {
		return cmp.Or(cmp.Compare(a.Channel, b.Channel), appcast.Compare(b.Build, a.Build))
	})
	keep = max(keep, 1)
	var kept []Release
	for i, r := range merged {
		if i >= keep && merged[i-keep].Channel == r.Channel {
			continue
		}
		kept = append(kept, r)
	}
	return kept
}
