package updatedownload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/imageload"
)

// sourceServer answers each source's URL with what serve says, recording each request in order.
type sourceServer struct {
	mu    sync.Mutex
	asked []sourceRequest
	serve map[string]func(ctx context.Context, header imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error)
}

type sourceRequest struct{ url, rangeHeader, ifRange string }

func (s *sourceServer) install(t *testing.T) {
	t.Helper()
	imageload.HTTP = func(context.Context, string, imageload.Header, imageload.Progress) (*imageload.Response, error) {
		t.Error("a package was read into memory")
		return nil, errors.New("unused")
	}
	imageload.HTTPToFileNoRedirect = func(ctx context.Context, url string, header imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error) {
		s.mu.Lock()
		s.asked = append(s.asked, sourceRequest{url, header.Get("Range"), header.Get("If-Range")})
		serve := s.serve[url]
		s.mu.Unlock()
		if serve == nil {
			return &imageload.Response{Status: 404}, nil
		}
		return serve(ctx, header, dst, progress)
	}
}

func (s *sourceServer) urls() []string {
	var urls []string
	for _, r := range s.asked {
		urls = append(urls, r.url)
	}
	return urls
}

// whole serves data with a 200.
func whole(data []byte, header imageload.Header) func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
	return func(_ context.Context, _ imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error) {
		if progress != nil {
			progress(int64(len(data)), int64(len(data)))
		}
		return &imageload.Response{Status: 200, Header: header}, os.WriteFile(dst, data, 0o600)
	}
}

// ranged serves data from the Range a request asks for, with a 206, or whole with a 200 without one.
func ranged(data []byte) func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
	return func(ctx context.Context, header imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error) {
		var start int
		if _, err := fmt.Sscanf(header.Get("Range"), "bytes=%d-", &start); err != nil {
			return whole(data, nil)(ctx, header, dst, progress)
		}
		rest := data[start:]
		h := imageload.Header{}
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
		return &imageload.Response{Status: 206, Header: h}, os.WriteFile(dst, rest, 0o600)
	}
}

// broken sends the first n bytes of data, then fails as a dropped connection does.
func broken(data []byte, n int, header imageload.Header) func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
	return func(_ context.Context, _ imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error) {
		if progress != nil {
			progress(int64(n), int64(len(data)))
		}
		if err := os.WriteFile(dst, data[:n], 0o600); err != nil {
			return nil, err
		}
		return &imageload.Response{Status: 200, Header: header}, io.ErrUnexpectedEOF
	}
}

const pkgURL = "https://example.com/releases/hello-2.0-linux-x64.deb"

var sources = []string{"https://m1.example/" + pkgURL, "https://m2.example/" + pkgURL, pkgURL}

func TestDownloadSaysAPackageGoneFromEverySourceIsGone(t *testing.T) {
	saveHTTPGlobals(t)
	u := updateFixture(t, pkgURL, bytes.Repeat([]byte("package"), 100))
	u.Sources = sources
	answer := func(status int) func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
		return func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
			return &imageload.Response{Status: status}, nil
		}
	}
	// The other sources answer 404.
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[1]: answer(410),
	}}
	s.install(t)
	if _, err := Download(context.Background(), u, privateStagingDir(t), nil); !errors.Is(err, driver.ErrUpdateGone) {
		t.Fatalf("every source gone: %v", err)
	}
	if !slices.Equal(s.urls(), sources) {
		t.Errorf("asked %q, want %q", s.urls(), sources)
	}
	// An origin that answers otherwise may still have it.
	s.serve[pkgURL] = answer(403)
	if _, err := Download(context.Background(), u, privateStagingDir(t), nil); err == nil || errors.Is(err, driver.ErrUpdateGone) {
		t.Errorf("an origin answering 403: %v", err)
	}
}

func TestDownloadTriesSourcesInOrderBeforeTheOrigin(t *testing.T) {
	saveHTTPGlobals(t)
	body := bytes.Repeat([]byte("package"), 100)
	u := updateFixture(t, pkgURL, body)
	u.Sources = sources
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		// The first mirror has nothing, the second fails, and the origin serves it.
		sources[1]: func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
			return nil, errors.New("connection refused")
		},
		pkgURL: whole(body, nil),
	}}
	s.install(t)
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ForgetVerified(path)
	if !slices.Equal(s.urls(), sources) {
		t.Errorf("asked %q, want %q", s.urls(), sources)
	}
	if !strings.HasSuffix(path, ".deb") {
		t.Errorf("staged %q, want the origin's suffix", path)
	}

	// A mirror that serves it leaves the origin alone.
	s.asked = nil
	s.serve[sources[0]] = whole(body, nil)
	path, err = Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if !slices.Equal(s.urls(), sources[:1]) {
		t.Errorf("asked %q, want the first mirror alone", s.urls())
	}

	// None serving it reports each source's failure.
	s.asked = nil
	s.serve = nil
	dir := privateStagingDir(t)
	if _, err := Download(context.Background(), u, dir, nil); err == nil || strings.Count(err.Error(), "404") != 3 {
		t.Errorf("no source: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("no source left %v", entries)
	}
}

func TestDownloadResumesFromAnotherSource(t *testing.T) {
	saveHTTPGlobals(t)
	body := bytes.Repeat([]byte("resumable package "), 512)
	half := len(body) / 2
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	etag := imageload.Header{}
	etag.Set("ETag", `"mirror-etag"`)
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[0]: broken(body, half, etag),
		pkgURL:     ranged(body),
	}}
	s.install(t)
	var loaded []int64
	path, err := Download(context.Background(), u, privateStagingDir(t), func(p driver.UpdateDownloadProgress) { loaded = append(loaded, p.Loaded) })
	if err != nil {
		t.Fatal(err)
	}
	defer ForgetVerified(path)
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatal("the staged package is not the package")
	}
	want := []sourceRequest{{sources[0], "", ""}, {pkgURL, fmt.Sprintf("bytes=%d-", half), ""}}
	if !slices.Equal(s.asked, want) {
		t.Errorf("asked %+v, want %+v: the origin resumes the mirror's bytes, without the mirror's validators", s.asked, want)
	}
	if len(loaded) == 0 || loaded[len(loaded)-1] != int64(len(body)) {
		t.Errorf("progress %v", loaded)
	}
}

func TestDownloadStartsAgainWhenResumedBytesAreNotThePackage(t *testing.T) {
	saveHTTPGlobals(t)
	body := bytes.Repeat([]byte("the real package "), 512)
	other := bytes.Repeat([]byte("X"), len(body))
	half := len(body) / 2
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	// The mirror sends half of other bytes; the origin's rest then makes no package with the listed SHA-256.
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[0]: broken(other, half, nil),
		pkgURL:     ranged(body),
	}}
	s.install(t)
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ForgetVerified(path)
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatal("the staged package is not the package")
	}
	want := []sourceRequest{{sources[0], "", ""}, {pkgURL, fmt.Sprintf("bytes=%d-", half), ""}, {pkgURL, "", ""}}
	if !slices.Equal(s.asked, want) {
		t.Errorf("asked %+v, want %+v", s.asked, want)
	}

	// A source whose whole package is not the package is left for the next.
	s.asked = nil
	s.serve[sources[0]] = whole(other, nil)
	path, err = Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if !slices.Equal(s.urls(), []string{sources[0], pkgURL}) {
		t.Errorf("asked %q", s.urls())
	}
}

func TestDownloadLeavesAStalledSource(t *testing.T) {
	saveHTTPGlobals(t)
	was := SourceStall
	SourceStall = 50 * time.Millisecond
	t.Cleanup(func() { SourceStall = was })
	body := []byte("package")
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	var stalled error
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[0]: func(ctx context.Context, _ imageload.Header, _ string, _ imageload.Progress) (*imageload.Response, error) {
			<-ctx.Done()
			stalled = context.Cause(ctx)
			return nil, ctx.Err()
		},
		pkgURL: whole(body, nil),
	}}
	s.install(t)
	start := time.Now()
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if stalled == nil || !strings.Contains(stalled.Error(), "sent less than") {
		t.Errorf("the mirror ended with %v", stalled)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestDownloadThroughTheAppsClient(t *testing.T) {
	saveHTTPGlobals(t)
	fail := func(context.Context, string, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
		t.Error("the platform's client was used")
		return nil, errors.New("unused")
	}
	imageload.HTTPToFileNoRedirect, imageload.HTTPToFile = fail, fail
	body := bytes.Repeat([]byte("package"), 64)
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	var asked []string
	driver.SetUpdateHTTP(func(_ context.Context, url string, _ map[string][]string, w io.Writer, progress func(int64, int64)) (int, map[string][]string, error) {
		asked = append(asked, url)
		if url != pkgURL {
			return 503, nil, nil
		}
		n, err := w.Write(body)
		progress(int64(n), int64(len(body)))
		return 200, map[string][]string{"etag": {`"x"`}}, err
	})
	t.Cleanup(func() { driver.SetUpdateHTTP(nil) })
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if !slices.Equal(asked, u.Sources) {
		t.Errorf("asked %q", asked)
	}

	// Get reads into memory through it too, following redirects to https URLs alone.
	asked = nil
	driver.SetUpdateHTTP(func(_ context.Context, url string, _ map[string][]string, w io.Writer, _ func(int64, int64)) (int, map[string][]string, error) {
		asked = append(asked, url)
		switch url {
		case "https://example.com/a":
			return 302, map[string][]string{"location": {"https://cdn.example/b"}}, nil
		case "https://example.com/plain":
			return 302, map[string][]string{"location": {"http://cdn.example/b"}}, nil
		}
		_, err := w.Write([]byte("manifest"))
		return 200, nil, err
	})
	if got, err := Get(context.Background(), "https://example.com/a", 100); err != nil || string(got) != "manifest" || !slices.Equal(asked, []string{"https://example.com/a", "https://cdn.example/b"}) {
		t.Errorf("Get = %q, %v; asked %q", got, err, asked)
	}
	if _, err := Get(context.Background(), "https://example.com/plain", 100); err == nil {
		t.Error("Get followed a redirect to http")
	}
	if _, err := Get(context.Background(), "https://example.com/big", 4); !errors.Is(err, imageload.ErrResponseTooLarge) {
		t.Errorf("Get past its limit: %v", err)
	}
}

// endless streams bytes to dst until ctx ends, as a source that never stops would, sending step bytes every pause; sent counts them, and ended is why ctx ended.
func endless(step int, pause time.Duration, sent *int64, ended *error) func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error) {
	return func(ctx context.Context, _ imageload.Header, dst string, progress imageload.Progress) (*imageload.Response, error) {
		f, err := os.Create(dst)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		chunk := bytes.Repeat([]byte("x"), step)
		for range 100 {
			if ctx.Err() != nil {
				*ended = context.Cause(ctx)
				return &imageload.Response{Status: 200}, *ended
			}
			if _, err := f.Write(chunk); err != nil {
				return nil, err
			}
			*sent += int64(step)
			progress(*sent, 0)
			time.Sleep(pause)
		}
		return nil, errors.New("the source was never stopped")
	}
}

// A source that sends more than the package's size is stopped there, its bytes removed, and the next source serves.
func TestDownloadStopsASourceSendingMoreThanThePackage(t *testing.T) {
	saveHTTPGlobals(t)
	body := bytes.Repeat([]byte("package"), 1000)
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	var sent int64
	var ended error
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[0]: endless(4096, 0, &sent, &ended),
		pkgURL:     whole(body, nil),
	}}
	s.install(t)
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if sent > int64(len(body))+4096 || !errors.Is(ended, errTooLarge) {
		t.Errorf("the mirror sent %d bytes of a %d-byte package, ended by %v", sent, len(body), ended)
	}

	// As the last source, it fails the download, leaving no partial file behind.
	sent = 0
	u.Sources = []string{sources[0]}
	dir := privateStagingDir(t)
	if _, err := Download(context.Background(), u, dir, nil); !errors.Is(err, errTooLarge) {
		t.Fatalf("Download = %v, want errTooLarge", err)
	}
	if sent > int64(len(body))+4096 {
		t.Errorf("the source sent %d bytes of a %d-byte package", sent, len(body))
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		t.Errorf("left %s", e.Name())
	}
}

// A source that sends a few bytes now and then is left for the next, as one that sends nothing is.
func TestDownloadLeavesATricklingSource(t *testing.T) {
	saveHTTPGlobals(t)
	was := SourceStall
	SourceStall = 100 * time.Millisecond
	t.Cleanup(func() { SourceStall = was })
	body := bytes.Repeat([]byte("package"), 1000)
	u := updateFixture(t, pkgURL, body)
	u.Sources = []string{sources[0], pkgURL}
	var sent int64
	var ended error
	s := &sourceServer{serve: map[string]func(context.Context, imageload.Header, string, imageload.Progress) (*imageload.Response, error){
		sources[0]: endless(1, 10*time.Millisecond, &sent, &ended),
		pkgURL:     whole(body, nil),
	}}
	s.install(t)
	start := time.Now()
	path, err := Download(context.Background(), u, privateStagingDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	ForgetVerified(path)
	if !slices.Equal(s.urls(), []string{sources[0], pkgURL}) || ended == nil || !strings.Contains(ended.Error(), "sent less than") {
		t.Errorf("asked %q, the mirror ended by %v", s.urls(), ended)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}
