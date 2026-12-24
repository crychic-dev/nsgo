package updatedownload

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/imageload"
	"github.com/nsgo-dev/nsgo/internal/updateencoding"
	"github.com/nsgo-dev/nsgo/internal/updatemanifest"
)

// VerifyPackage, when set by the platform backend (Linux), inspects embedded
// package metadata from the digest-verified open file descriptor before the
// staged download is committed.
var VerifyPackage func(f *os.File, update driver.Update) error

// Verified holds the cryptographic digest and byte length of a package
// verified by Download in this process.
type Verified struct {
	SHA256 string
	Size   int64
}

var (
	verifiedMu    sync.Mutex
	verifiedFiles = map[string]Verified{}
)

// LookupVerified returns the verified digest and size recorded when Download
// committed path in this process.
func LookupVerified(path string) (Verified, bool) {
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	v, ok := verifiedFiles[filepath.Clean(path)]
	return v, ok
}

// ForgetVerified removes path from the in-process verified-package registry.
func ForgetVerified(path string) {
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	delete(verifiedFiles, filepath.Clean(path))
}

func recordVerified(path string, v Verified) {
	verifiedMu.Lock()
	defer verifiedMu.Unlock()
	verifiedFiles[filepath.Clean(path)] = v
}

// partMeta is what a partial download keeps of the answer it came from: the source that served it and that source's validators, which only a request to the same source sends.
type partMeta struct {
	Source       string `json:"source,omitempty"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
}

func metaFromHeader(source string, h imageload.Header) partMeta {
	if h == nil {
		return partMeta{Source: source}
	}
	return partMeta{
		Source:       source,
		ETag:         strings.TrimSpace(h.Get("ETag")),
		LastModified: strings.TrimSpace(h.Get("Last-Modified")),
	}
}

func isStrongETag(tag string) bool {
	return tag != "" && !strings.HasPrefix(tag, "W/") && !strings.HasPrefix(tag, "w/")
}

// ifRange returns the RFC 9110 §13.1.5 validator to send in If-Range: a strong
// ETag when available, else Last-Modified, else "".
func (m partMeta) ifRange() string {
	if isStrongETag(m.ETag) {
		return m.ETag
	}
	return m.LastModified
}

// compatibleWith reports whether a 206 response's validators agree with the
// validators recorded for the partial file.
func (m partMeta) compatibleWith(h imageload.Header) bool {
	if h == nil {
		return true
	}
	if isStrongETag(m.ETag) {
		if got := strings.TrimSpace(h.Get("ETag")); got != "" && got != m.ETag {
			return false
		}
	}
	if m.LastModified != "" {
		if got := strings.TrimSpace(h.Get("Last-Modified")); got != "" && got != m.LastModified {
			return false
		}
	}
	return true
}

// SourceStall is how long a source may take to send StallBytes before Download leaves it for the next one, so that one sending a byte now and then is left as one sending nothing is; the last source is left to the caller's context.
var SourceStall = 30 * time.Second

// StallBytes is how many bytes a source other than the last must send in each SourceStall.
const StallBytes = 64 << 10

// errTooLarge is the cause a fetch ends with once a source sends more bytes than the manifest says the package has.
var errTooLarge = errors.New("updater: the source sent more bytes than the package has")

// Download streams an update package over HTTPS (rejecting HTTPS-to-HTTP
// redirects) to a partial file in dir from each of its sources in turn
// (update.Sources, else update.Download), until one serves it. A source that
// fails, answers with an error or stalls for SourceStall leaves what it sent
// for the next to resume with HTTP Range, and a source resumes its own bytes
// with If-Range too; the final SHA-256 decides, so a mismatch discards the
// file and starts again from the same source. It verifies size, SHA-256 and
// any platform package metadata directly from the staged file before
// atomically renaming it to an unpredictable filename in dir. Unverified,
// rejected, or empty files are removed; non-empty partial files from
// interrupted transfers are retained in caller-supplied directories so
// retries resume instead of starting from zero. A compressed package
// (update.Encoding) is read and checked as the compressed file, then
// decoded beside it and checked as the package.
func Download(ctx context.Context, update driver.Update, dir string, progress func(driver.UpdateDownloadProgress)) (string, error) {
	if update.Encoding == "" {
		return download(ctx, update, dir, progress, true)
	}
	if updatemanifest.EncodedSuffix(update.Encoding) == "" {
		return "", fmt.Errorf("updater: package encoding %q", update.Encoding)
	}
	if update.Size <= 0 {
		return "", errors.New("updater: update package has no size")
	}
	if _, err := normalizeSHA256(update.SHA256); err != nil {
		return "", err
	}
	encoded := update
	encoded.Encoding, encoded.SHA256, encoded.Size = "", update.EncodedSHA256, update.EncodedSize
	encodedPath, err := download(ctx, encoded, dir, progress, false)
	if err != nil {
		return "", err
	}
	defer func() {
		ForgetVerified(encodedPath)
		_ = os.Remove(encodedPath)
	}()
	return decode(encodedPath, update)
}

// decode writes the package the verified compressed file at encodedPath holds beside it, reading no more than update.Size and one byte, and commits it once its size, SHA-256 and platform metadata verify.
func decode(encodedPath string, update driver.Update) (string, error) {
	in, err := os.Open(encodedPath)
	if err != nil {
		return "", fmt.Errorf("updater: open compressed download: %w", err)
	}
	defer in.Close()
	dir := filepath.Dir(encodedPath)
	out, err := os.CreateTemp(dir, ".nsgo-update-decode-*")
	if err != nil {
		return "", fmt.Errorf("updater: stage decoded download: %w", err)
	}
	part := out.Name()
	dec, err := updateencoding.NewReader(update.Encoding, in)
	if err == nil {
		_, err = io.Copy(out, io.LimitReader(dec, update.Size+1))
		dec.Close()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(part)
		return "", fmt.Errorf("updater: decode download: %w", err)
	}
	verified, err := verifyFile(part, update, true)
	if err != nil {
		_ = os.Remove(part)
		return "", err
	}
	u, err := url.Parse(update.Download)
	if err != nil {
		_ = os.Remove(part)
		return "", err
	}
	dst, err := commitVerified(dir, strings.TrimSuffix(u.Path, updatemanifest.EncodedSuffix(update.Encoding)), part, "", verified)
	if err != nil {
		_ = os.Remove(part)
		return "", err
	}
	return dst, nil
}

// download reads update's file as Download describes; inspect also checks its platform package metadata (VerifyPackage), which a compressed file has none of.
func download(ctx context.Context, update driver.Update, dir string, progress func(driver.UpdateDownloadProgress), inspect bool) (string, error) {
	if update.Version == "" || update.Download == "" {
		return "", errors.New("updater: update has no downloadable package")
	}
	if update.Size <= 0 {
		return "", errors.New("updater: update package has no size")
	}
	if _, err := normalizeSHA256(update.SHA256); err != nil {
		return "", err
	}
	sources := update.Sources
	if len(sources) == 0 {
		sources = []string{update.Download}
	}
	urls := make([]*url.URL, 0, len(sources))
	for _, source := range sources {
		u, err := imageload.ParseHTTPSURL(source, false)
		if err != nil {
			return "", fmt.Errorf("updater: %w", err)
		}
		urls = append(urls, u)
	}
	if driver.UpdateHTTP() == nil && imageload.HTTPToFileNoRedirect == nil && imageload.HTTPToFile == nil && imageload.HTTPNoRedirect == nil && imageload.HTTP == nil {
		return "", errors.New("updater: no platform HTTP client")
	}
	dir, createdTempDir, err := prepareStagingDir(dir)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed && createdTempDir {
			_ = os.RemoveAll(dir)
		}
	}()

	partBase, partName, metaName := partPaths(dir, update)
	pruneOtherParts(dir, partBase)

	report := func(loaded, total int64) {
		if total <= 0 {
			total = update.Size
		}
		if progress != nil {
			progress(driver.UpdateDownloadProgress{Loaded: loaded, Total: total})
		}
	}

	existing := readPartSize(partName)
	if existing > update.Size {
		removePart(partName, metaName)
		existing = 0
	}
	if existing == update.Size {
		if verified, err := verifyFile(partName, update, inspect); err == nil {
			report(existing, existing)
			dst, err := commitVerified(dir, urls[0].Path, partName, metaName, verified)
			if err != nil {
				return "", err
			}
			committed = true
			return dst, nil
		}
		removePart(partName, metaName)
	}

	var errs []error
	for i, source := range urls {
		verified, err := downloadFrom(ctx, source, i == len(urls)-1, dir, partName, metaName, update, inspect, report)
		if err == nil {
			dst, err := commitVerified(dir, urls[0].Path, partName, metaName, verified)
			if err != nil {
				removePart(partName, metaName)
				return "", err
			}
			committed = true
			return dst, nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	if createdTempDir || readPartSize(partName) == 0 {
		removePart(partName, metaName)
	}
	if gone(errs, len(urls)) {
		errs = append([]error{driver.ErrUpdateGone}, errs...)
	}
	return "", errors.Join(errs...)
}

type statusError int

func (s statusError) Error() string {
	return fmt.Sprintf("updater: download answered %d", int(s))
}

// gone reports whether errs are an answer of 404 or 410 from each of n sources.
func gone(errs []error, n int) bool {
	if len(errs) != n {
		return false
	}
	for _, err := range errs {
		if s, ok := errors.AsType[statusError](err); !ok || s != 404 && s != 410 {
			return false
		}
	}
	return true
}

// downloadFrom reads the rest of the package at partName from source, which last says is the last source to try, and verifies it. A source other than the last that sends less than StallBytes in a SourceStall is left, and one that sends more bytes than the package has is left at once, its bytes removed. Bytes that fail verification are removed; when they were resumed, source is asked once more for the whole package.
func downloadFrom(ctx context.Context, source *url.URL, last bool, dir, partName, metaName string, update driver.Update, inspect bool, report imageload.Progress) (Verified, error) {
	if !last {
		var stop func()
		ctx, report, stop = stallGuard(ctx, report)
		defer stop()
	}
	existing := readPartSize(partName)
	if existing >= update.Size {
		removePart(partName, metaName)
		existing = 0
	}
	resumed, err := fetchToFile(ctx, source, dir, partName, metaName, existing, update.Size, report)
	if errors.Is(err, errTooLarge) {
		removePart(partName, metaName)
	}
	if err != nil {
		return Verified{}, err
	}
	verified, err := verifyFile(partName, update, inspect)
	if err == nil {
		return verified, nil
	}
	removePart(partName, metaName)
	if !resumed {
		return Verified{}, err
	}
	// Resumed bytes failed verification, as bytes another source or another version of the file sent would: read the whole package again.
	if _, err := fetchFullToFile(ctx, source, partName, metaName, update.Size, report); err != nil {
		return Verified{}, err
	}
	verified, err = verifyFile(partName, update, inspect)
	if err != nil {
		removePart(partName, metaName)
		return Verified{}, err
	}
	return verified, nil
}

// stallGuard cancels ctx's child once report has not counted StallBytes more in a SourceStall.
func stallGuard(ctx context.Context, report imageload.Progress) (context.Context, imageload.Progress, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	stalled := fmt.Errorf("updater: the source sent less than %d bytes in %v", StallBytes, SourceStall)
	timer := time.AfterFunc(SourceStall, func() { cancel(stalled) })
	var mu sync.Mutex
	mark := int64(0)
	guarded := func(loaded, total int64) {
		mu.Lock()
		// A count that falls back is a new answer, which counts from its own start.
		if loaded < mark || loaded-mark >= StallBytes {
			mark = loaded
			timer.Reset(SourceStall)
		}
		mu.Unlock()
		if report != nil {
			report(loaded, total)
		}
	}
	return ctx, guarded, func() { timer.Stop(); cancel(nil) }
}

func commitVerified(dir, urlPath, partName, metaName string, verified Verified) (string, error) {
	dst, err := unpredictableStagedPath(dir, urlPath)
	if err != nil {
		return "", err
	}
	if err := os.Rename(partName, dst); err != nil {
		return "", fmt.Errorf("updater: commit download: %w", err)
	}
	_ = os.Remove(metaName)
	recordVerified(dst, verified)
	return dst, nil
}

// partPaths names the partial download of update after its origin URL, version and digest, which every source it is read from shares.
func partPaths(dir string, update driver.Update) (base, partPath, metaPath string) {
	h := sha256.New()
	_, _ = io.WriteString(h, update.Download)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, update.Version)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, strings.ToLower(strings.TrimSpace(update.SHA256)))
	base = ".nsgo-update-" + hex.EncodeToString(h.Sum(nil)[:16])
	return base, filepath.Join(dir, base+".part"), filepath.Join(dir, base+".meta")
}

func pruneOtherParts(dir, keepBase string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keepPart := keepBase + ".part"
	keepMeta := keepBase + ".meta"
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, ".nsgo-update-") {
			continue
		}
		if name == keepPart || name == keepMeta {
			continue
		}
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".meta") || strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func readPartSize(partName string) int64 {
	info, err := os.Lstat(partName)
	if err != nil {
		return 0
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		_ = os.Remove(partName)
		return 0
	}
	return info.Size()
}

func removePart(partName, metaName string) {
	_ = os.Remove(partName)
	_ = os.Remove(metaName)
}

func readPartMeta(metaName string) partMeta {
	info, err := os.Lstat(metaName)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return partMeta{}
	}
	data, err := os.ReadFile(metaName)
	if err != nil {
		return partMeta{}
	}
	var m partMeta
	if err := json.Unmarshal(data, &m); err != nil {
		return partMeta{}
	}
	return m
}

func writePartMeta(metaName string, m partMeta) {
	if m.Source == "" && m.ETag == "" && m.LastModified == "" {
		return
	}
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = os.WriteFile(metaName, data, 0o600)
}

// doFetch reads startURL, following https redirects, to dst when the transport streams to a file, failing with errTooLarge once an answer carries more than limit bytes.
func doFetch(ctx context.Context, startURL *url.URL, headers imageload.Header, dst string, limit int64, report imageload.Progress) (resp *imageload.Response, wroteToFile bool, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	capped := func(loaded, total int64) {
		if limit > 0 && loaded > limit {
			cancel(errTooLarge)
			return
		}
		if report != nil {
			report(loaded, total)
		}
	}
	defer func() {
		if context.Cause(ctx) == errTooLarge || err == nil && resp != nil && !wroteToFile && limit > 0 && int64(len(resp.Body)) > limit {
			err = errTooLarge
		}
	}()
	var lastResp *imageload.Response
	resp, _, err = imageload.FollowHTTPSRedirects(ctx, startURL, func(ctx context.Context, cur *url.URL) (*imageload.Response, error) {
		wroteToFile = false
		lastResp = nil
		var r *imageload.Response
		var e error
		switch {
		case driver.UpdateHTTP() != nil:
			wroteToFile = true
			r, e = getToFile(ctx, driver.UpdateHTTP(), cur.String(), headers, dst, capped)
		case imageload.HTTPToFileNoRedirect != nil:
			wroteToFile = true
			r, e = imageload.HTTPToFileNoRedirect(ctx, cur.String(), headers, dst, capped)
		case imageload.HTTPToFile != nil:
			wroteToFile = true
			r, e = imageload.HTTPToFile(ctx, cur.String(), headers, dst, capped)
		case imageload.HTTPNoRedirect != nil:
			r, e = imageload.HTTPNoRedirect(ctx, cur.String(), headers, capped)
		default:
			r, e = imageload.HTTP(ctx, cur.String(), headers, capped)
		}
		if r != nil {
			lastResp = r
		}
		return r, e
	})
	if err != nil {
		return lastResp, wroteToFile, err
	}
	return resp, wroteToFile, nil
}

func fetchToFile(ctx context.Context, startURL *url.URL, dir, partName, metaName string, existing, expectedTotal int64, report imageload.Progress) (bool, error) {
	if existing <= 0 {
		return fetchFullToFile(ctx, startURL, partName, metaName, expectedTotal, report)
	}

	source := startURL.String()
	meta := readPartMeta(metaName)
	if meta.Source != source {
		// Another source's validators say nothing of this one's file: the final SHA-256 decides instead.
		meta = partMeta{}
	}
	headers := imageload.Header{"Cache-Control": {"no-cache"}}
	headers.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	if validator := meta.ifRange(); validator != "" {
		headers.Set("If-Range", validator)
	}

	chunk, err := os.CreateTemp(dir, ".nsgo-update-chunk-*.tmp")
	if err != nil {
		return false, fmt.Errorf("updater: create resume file: %w", err)
	}
	chunkName := chunk.Name()
	if err := chunk.Close(); err != nil {
		_ = os.Remove(chunkName)
		return false, err
	}
	defer os.Remove(chunkName)

	resumeReport := func(loaded, total int64) {
		if report == nil {
			return
		}
		if expectedTotal > 0 {
			if total > 0 && total == expectedTotal {
				report(loaded, expectedTotal)
				return
			}
			report(min(existing+loaded, expectedTotal), expectedTotal)
			return
		}
		if total > 0 {
			report(existing+loaded, existing+total)
			return
		}
		report(existing+loaded, 0)
	}

	// A source that ignores Range answers with the whole package, so an answer may carry as many bytes as the package has, but no more.
	resp, wroteToFile, err := doFetch(ctx, startURL, headers, chunkName, expectedTotal, resumeReport)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return false, fmt.Errorf("updater: download: %w", err)
		}
		if wroteToFile && resp != nil {
			switch resp.Status {
			case 206:
				start, end, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
				if ok && start == existing && (expectedTotal <= 0 || total <= 0 || total == expectedTotal) && meta.compatibleWith(resp.Header) {
					if n := readPartSize(chunkName); n > 0 && n <= end-start+1 {
						if appendErr := appendFile(partName, chunkName); appendErr == nil {
							writePartMeta(metaName, metaFromHeader(source, resp.Header))
						}
					}
				}
			case 200:
				if readPartSize(chunkName) > 0 {
					if renameErr := os.Rename(chunkName, partName); renameErr == nil {
						writePartMeta(metaName, metaFromHeader(source, resp.Header))
					}
				}
			}
		}
		return false, fmt.Errorf("updater: download: %w", err)
	}

	switch resp.Status {
	case 206:
		start, end, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != existing || (expectedTotal > 0 && total > 0 && total != expectedTotal) || !meta.compatibleWith(resp.Header) {
			removePart(partName, metaName)
			return fetchFullToFile(ctx, startURL, partName, metaName, expectedTotal, report)
		}
		wantChunk := end - start + 1
		if wroteToFile {
			if readPartSize(chunkName) != wantChunk {
				removePart(partName, metaName)
				return fetchFullToFile(ctx, startURL, partName, metaName, expectedTotal, report)
			}
			if err := appendFile(partName, chunkName); err != nil {
				return false, fmt.Errorf("updater: append download: %w", err)
			}
		} else {
			if int64(len(resp.Body)) != wantChunk {
				removePart(partName, metaName)
				return fetchFullToFile(ctx, startURL, partName, metaName, expectedTotal, report)
			}
			if err := appendBytes(partName, resp.Body); err != nil {
				return false, fmt.Errorf("updater: append download: %w", err)
			}
		}
		writePartMeta(metaName, metaFromHeader(source, resp.Header))
		if report != nil {
			finalTotal := total
			if finalTotal <= 0 {
				finalTotal = existing + wantChunk
			}
			report(existing+wantChunk, finalTotal)
		}
		return true, nil

	case 200:
		if wroteToFile {
			if err := os.Rename(chunkName, partName); err != nil {
				return false, fmt.Errorf("updater: stage download: %w", err)
			}
		} else {
			if err := os.WriteFile(partName, resp.Body, 0o600); err != nil {
				return false, fmt.Errorf("updater: stage download: %w", err)
			}
		}
		writePartMeta(metaName, metaFromHeader(source, resp.Header))
		return false, nil

	case 416:
		removePart(partName, metaName)
		return fetchFullToFile(ctx, startURL, partName, metaName, expectedTotal, report)

	default:
		if resp.Status == 404 || resp.Status == 410 {
			removePart(partName, metaName)
		}
		return false, statusError(resp.Status)
	}
}

// fetchFullToFile reads the whole package, of size bytes, from startURL to partName, keeping what a failed transfer sent for the next source to resume, unless it was more than size.
func fetchFullToFile(ctx context.Context, startURL *url.URL, partName, metaName string, size int64, report imageload.Progress) (bool, error) {
	source := startURL.String()
	headers := imageload.Header{"Cache-Control": {"no-cache"}}
	resp, wroteToFile, err := doFetch(ctx, startURL, headers, partName, size, report)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			removePart(partName, metaName)
		} else if readPartSize(partName) > 0 {
			if resp != nil {
				writePartMeta(metaName, metaFromHeader(source, resp.Header))
			}
		} else {
			removePart(partName, metaName)
		}
		return false, fmt.Errorf("updater: download: %w", err)
	}
	if resp.Status != 200 {
		removePart(partName, metaName)
		return false, statusError(resp.Status)
	}
	if !wroteToFile {
		if err := os.WriteFile(partName, resp.Body, 0o600); err != nil {
			removePart(partName, metaName)
			return false, fmt.Errorf("updater: stage download: %w", err)
		}
	}
	writePartMeta(metaName, metaFromHeader(source, resp.Header))
	return false, nil
}

// parseContentRange parses RFC 9110 §14.4 byte Content-Range headers such as
// "bytes 100-199/200" or "bytes 100-199/*".
func parseContentRange(header string) (start, end, total int64, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !found {
		return 0, 0, 0, false
	}
	rangePart, totalPart, found := strings.Cut(strings.TrimSpace(rest), "/")
	if !found {
		return 0, 0, 0, false
	}
	startStr, endStr, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, 0, false
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, 0, false
	}
	end, err = strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return 0, 0, 0, false
	}
	if totalPart == "*" {
		return start, end, -1, true
	}
	total, err = strconv.ParseInt(totalPart, 10, 64)
	if err != nil || total <= end {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

func appendFile(dstPath, srcPath string) error {
	info, err := os.Lstat(dstPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("updater: partial download is not a regular file")
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func appendBytes(dstPath string, data []byte) error {
	info, err := os.Lstat(dstPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("updater: partial download is not a regular file")
	}
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := dst.Write(data)
	closeErr := dst.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// packageSuffix is the suffix of the package at urlPath that its installer tells its kind by, which the staged file keeps: Linux's packages, Android's APK, macOS's disk image or zip and Windows' setup.
func packageSuffix(urlPath string) string {
	base := path.Base(urlPath)
	for _, suffix := range []string{".pkg.tar.zst", ".pkg.tar.gz", ".deb", ".AppImage", ".apk", ".dmg", ".zip"} {
		if strings.HasSuffix(base, suffix) {
			return suffix
		}
	}
	// Windows runs a setup only by a name with its extension.
	if strings.HasSuffix(strings.ToLower(base), ".exe") {
		return ".exe"
	}
	return ""
}

func unpredictableStagedPath(dir, urlPath string) (string, error) {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", fmt.Errorf("updater: generate staging filename: %w", err)
	}
	name := "nsgo-update-" + hex.EncodeToString(rnd[:]) + packageSuffix(urlPath)
	return filepath.Join(dir, name), nil
}

// normalizeSHA256 is digest in lowercase hex, or an error when it is no SHA-256.
func normalizeSHA256(digest string) (string, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if _, err := hex.DecodeString(digest); err != nil || len(digest) != sha256.Size*2 {
		return "", errors.New("updater: update package has no valid SHA-256 digest")
	}
	return digest, nil
}

// verifyFile checks the file at path against the size and SHA-256 the verified release manifest lists for update, then, when inspect is set, the platform's package metadata (VerifyPackage).
func verifyFile(path string, update driver.Update, inspect bool) (Verified, error) {
	want, err := normalizeSHA256(update.SHA256)
	if err != nil {
		return Verified{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Verified{}, fmt.Errorf("updater: open staged download: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Verified{}, fmt.Errorf("updater: stat staged download: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Verified{}, errors.New("updater: staged download is not a regular file")
	}
	size := info.Size()
	if size != update.Size {
		return Verified{}, fmt.Errorf("updater: download size %d, want %d", size, update.Size)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return Verified{}, fmt.Errorf("updater: hash download: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return Verified{}, fmt.Errorf("updater: SHA-256 mismatch: got %s, want %s", got, want)
	}
	if inspect && VerifyPackage != nil {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return Verified{}, fmt.Errorf("updater: rewind verified download: %w", err)
		}
		if err := VerifyPackage(f, update); err != nil {
			return Verified{}, err
		}
	}
	return Verified{SHA256: got, Size: size}, nil
}
