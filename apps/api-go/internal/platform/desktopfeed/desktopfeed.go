// Package desktopfeed downloads and verifies signed desktop releases from an HTTPS feed
// (ADR 0037 §1–§4) and stages a verified local release directory for desktopupdate.
//
// Trust does not rest on HTTPS alone: feed.json is verified with Ed25519 against the installed
// version's pinned public key before parsing, its expiresAt timestamp is enforced to prevent
// freeze attacks, the downloaded zip is size-capped and verified by SHA-256 before extraction,
// extraction rejects path traversal and escaping symlinks, and the staged directory passes full
// desktoprelease verification before being returned.
package desktopfeed

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

const (
	// DefaultMaxFeedBytes caps feed.json size before signature verification.
	DefaultMaxFeedBytes int64 = 1 << 20 // 1 MiB
	// DefaultMaxSigBytes caps feed.sig size.
	DefaultMaxSigBytes int64 = 4 << 10 // 4 KiB
	// DefaultMaxArchiveBytes caps downloaded zip size.
	DefaultMaxArchiveBytes int64 = 512 << 20 // 512 MiB
	// DefaultMaxExtractedBytes caps total uncompressed bytes written from a zip (zip-bomb guard).
	DefaultMaxExtractedBytes int64 = 2 << 30 // 2 GiB
	maxRedirects                   = 5
)

// Sentinel errors returned by FetchUpdate for security and integrity refusals.
var (
	ErrInsecureURL         = errors.New("desktop feed requires HTTPS URLs")
	ErrSignatureMalformed  = errors.New("feed signature is malformed")
	ErrSignatureMismatch   = errors.New("feed signature does not match the trusted update key")
	ErrFeedInvalid         = errors.New("feed manifest is invalid")
	ErrFeedExpired         = errors.New("feed manifest has expired")
	ErrArchiveTooLarge     = errors.New("release archive exceeds maximum allowed size")
	ErrArchiveHashMismatch = errors.New("release archive SHA-256 does not match signed feed")
	ErrUnsafeArchive       = errors.New("release archive contains unsafe path or entry")
	ErrVersionMismatch     = errors.New("extracted release version does not match signed feed entry")
)

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Options configures a single remote update check and staged download.
type Options struct {
	FeedURL           string
	FeedSigURL        string // optional; defaults to FeedURL with .json replaced by .sig
	BearerToken       string // optional; sent only to FeedURL's origin
	ETag              string // optional; sent as If-None-Match on FeedURL
	TrustedKey        ed25519.PublicKey
	Current           *desktoprelease.Current
	Host              desktoprelease.Platform
	StagingDir        string
	MaxArchiveBytes   int64
	MaxExtractedBytes int64
	HTTPClient        *http.Client
	Now               func() time.Time
	AllowInsecureHTTP bool // for synthetic httptest.Server tests only
}

// Result is returned by FetchUpdate.
type Result struct {
	NotModified bool
	ETag        string
	ReleaseDir  string // verified staged release directory, empty when no newer release is available
	Manifest    *desktoprelease.Manifest
}

type feedDocument struct {
	Format    int         `json:"format"`
	ExpiresAt string      `json:"expiresAt"`
	Releases  []feedEntry `json:"releases"`
}

type feedEntry struct {
	Version         string  `json:"version"`
	MinimumPrevious *string `json:"minimumPrevious"`
	Platform        string  `json:"platform"`
	Arch            string  `json:"arch"`
	URL             string  `json:"url"`
	SHA256          string  `json:"sha256"`
	Size            int64   `json:"size"`
}

// FetchUpdate checks the signed remote feed, downloads the newest matching release if one is
// available, verifies its SHA-256, extracts it safely into StagingDir, and validates the extracted
// release directory with desktoprelease.
func FetchUpdate(ctx context.Context, opts Options) (*Result, error) {
	if len(opts.TrustedKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: invalid trusted key length", ErrSignatureMismatch)
	}
	if opts.StagingDir == "" {
		return nil, errors.New("staging directory is required")
	}
	feedParsed, err := validateURL(opts.FeedURL, opts.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	sigURL := opts.FeedSigURL
	if sigURL == "" {
		sigURL = deriveSigURL(opts.FeedURL)
	}
	if _, err := validateURL(sigURL, opts.AllowInsecureHTTP); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	maxArchive := opts.MaxArchiveBytes
	if maxArchive <= 0 {
		maxArchive = DefaultMaxArchiveBytes
	}
	maxExtracted := opts.MaxExtractedBytes
	if maxExtracted <= 0 {
		maxExtracted = DefaultMaxExtractedBytes
	}

	client := buildHTTPClient(opts.HTTPClient, opts.AllowInsecureHTTP, feedParsed, opts.BearerToken)

	// 1. Fetch feed.json with optional ETag (short metadata timeout).
	metaCtx, cancelMeta := context.WithTimeout(ctx, 30*time.Second)
	defer cancelMeta()
	feedBytes, etag, notMod, err := fetchBytes(metaCtx, client, opts.FeedURL, feedParsed, opts.BearerToken, opts.ETag, DefaultMaxFeedBytes)
	if err != nil {
		return nil, err
	}
	if notMod {
		return &Result{NotModified: true, ETag: opts.ETag}, nil
	}

	// 2. Fetch feed.sig and verify Ed25519 over the exact feed.json bytes BEFORE parsing.
	sigBytes, _, _, err := fetchBytes(metaCtx, client, sigURL, feedParsed, opts.BearerToken, "", DefaultMaxSigBytes)
	if err != nil {
		return nil, err
	}
	if err := verifyEd25519(opts.TrustedKey, feedBytes, sigBytes); err != nil {
		return nil, err
	}

	// 3. Parse and validate the signed feed + anti-freeze expiresAt.
	doc, err := parseAndValidateFeed(feedBytes, now, opts.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}

	// 4. Pick newest matching release for this host and installed version.
	chosen := selectRelease(doc.Releases, opts.Current, opts.Host)
	if chosen == nil {
		return &Result{ETag: etag}, nil
	}
	if chosen.Size <= 0 || chosen.Size > maxArchive {
		return nil, fmt.Errorf("%w: feed reports %d bytes (limit %d)", ErrArchiveTooLarge, chosen.Size, maxArchive)
	}

	// 5. Download archive to a temp file inside StagingDir while checking size and SHA-256.
	if err := os.MkdirAll(opts.StagingDir, 0o700); err != nil {
		return nil, err
	}
	tmpZip, err := downloadVerifiedArchive(ctx, client, chosen, feedParsed, opts.BearerToken, opts.StagingDir, maxArchive)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmpZip) //nolint:errcheck // best-effort cleanup of verified temp archive

	// 6. Safely extract into an isolated staging folder; remove on any error.
	stageDir, err := os.MkdirTemp(opts.StagingDir, "release-*")
	if err != nil {
		return nil, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	if err := extractZipSafe(tmpZip, stageDir, maxExtracted); err != nil {
		return nil, err
	}

	// 7. Full desktoprelease verification on the staged directory.
	rel, err := desktoprelease.ReadRelease(stageDir, opts.TrustedKey)
	if err != nil {
		return nil, err
	}
	if rel.Manifest.Version != chosen.Version {
		return nil, fmt.Errorf("%w: manifest has %s, feed promised %s", ErrVersionMismatch, rel.Manifest.Version, chosen.Version)
	}
	if err := desktoprelease.CheckTarget(opts.Current, rel.Manifest, opts.Host); err != nil {
		return nil, err
	}
	if err := desktoprelease.CheckExpiry(rel.Manifest, now); err != nil {
		return nil, err
	}
	if err := desktoprelease.CheckPackage(stageDir, rel.Manifest); err != nil {
		return nil, err
	}

	keepStage = true
	return &Result{
		ETag:       etag,
		ReleaseDir: stageDir,
		Manifest:   rel.Manifest,
	}, nil
}

func validateURL(raw string, allowHTTP bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid URL %q", ErrFeedInvalid, raw)
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		if allowHTTP {
			return u, nil
		}
		return nil, fmt.Errorf("%w: %q", ErrInsecureURL, raw)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInsecureURL, u.Scheme)
	}
}

func deriveSigURL(feedURL string) string {
	u, err := url.Parse(feedURL)
	if err != nil {
		return feedURL + ".sig"
	}
	if strings.HasSuffix(u.Path, ".json") {
		u.Path = strings.TrimSuffix(u.Path, ".json") + ".sig"
	} else {
		u.Path += ".sig"
	}
	return u.String()
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func buildHTTPClient(base *http.Client, allowHTTP bool, feedOrigin *url.URL, token string) *http.Client {
	c := &http.Client{
		// Do not set a short total Timeout here: large archive downloads are bounded by ctx,
		// while metadata fetches use a 30s per-call context timeout.
		Transport: &http.Transport{
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
	if base != nil {
		cp := *base
		c = &cp
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("too many redirects")
		}
		if !allowHTTP && req.URL.Scheme != "https" {
			return fmt.Errorf("%w: redirect to %q", ErrInsecureURL, req.URL.String())
		}
		if token != "" && !sameOrigin(req.URL, feedOrigin) {
			req.Header.Del("Authorization")
		}
		return nil
	}
	return c
}

func fetchBytes(ctx context.Context, client *http.Client, rawURL string, feedOrigin *url.URL, token, etag string, limit int64) ([]byte, string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	if token != "" && sameOrigin(req.URL, feedOrigin) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, fmt.Errorf("feed HTTP %d for %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", false, err
	}
	if int64(len(data)) > limit {
		return nil, "", false, fmt.Errorf("%w: response exceeds %d bytes", ErrFeedInvalid, limit)
	}
	return data, resp.Header.Get("ETag"), false, nil
}

func verifyEd25519(pub ed25519.PublicKey, data, sigData []byte) error {
	text := strings.TrimSpace(string(sigData))
	sig, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(sig) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(sig) != text {
		return ErrSignatureMalformed
	}
	if !ed25519.Verify(pub, data, sig) {
		return ErrSignatureMismatch
	}
	return nil
}

func parseAndValidateFeed(data []byte, now time.Time, allowHTTP bool) (*feedDocument, error) {
	var doc feedDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFeedInvalid, err)
	}
	if doc.Format != 1 {
		return nil, fmt.Errorf("%w: unsupported format %d", ErrFeedInvalid, doc.Format)
	}
	if doc.ExpiresAt == "" {
		return nil, fmt.Errorf("%w: expiresAt is required in remote feeds", ErrFeedInvalid)
	}
	exp, err := time.Parse(time.RFC3339, doc.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid expiresAt %q", ErrFeedInvalid, doc.ExpiresAt)
	}
	if !now.Before(exp.UTC()) {
		return nil, fmt.Errorf("%w: expired at %s", ErrFeedExpired, exp.UTC().Format(time.RFC3339))
	}
	for i, r := range doc.Releases {
		if !desktoprelease.IsVersion(r.Version) {
			return nil, fmt.Errorf("%w: release[%d] invalid version %q", ErrFeedInvalid, i, r.Version)
		}
		if r.MinimumPrevious != nil && !desktoprelease.IsVersion(*r.MinimumPrevious) {
			return nil, fmt.Errorf("%w: release[%d] invalid minimumPrevious", ErrFeedInvalid, i)
		}
		if r.Platform == "" || r.Arch == "" {
			return nil, fmt.Errorf("%w: release[%d] missing platform/arch", ErrFeedInvalid, i)
		}
		if _, err := validateURL(r.URL, allowHTTP); err != nil {
			return nil, err
		}
		if !sha256HexRe.MatchString(r.SHA256) {
			return nil, fmt.Errorf("%w: release[%d] invalid sha256", ErrFeedInvalid, i)
		}
	}
	return &doc, nil
}

func selectRelease(releases []feedEntry, current *desktoprelease.Current, host desktoprelease.Platform) *feedEntry {
	var best *feedEntry
	for i := range releases {
		r := &releases[i]
		if r.Platform != host.OS || r.Arch != host.Arch {
			continue
		}
		if current != nil {
			if desktoprelease.CompareVersions(r.Version, current.Version) <= 0 {
				continue
			}
			if r.MinimumPrevious != nil && desktoprelease.CompareVersions(current.Version, *r.MinimumPrevious) < 0 {
				continue
			}
		}
		if best == nil || desktoprelease.CompareVersions(r.Version, best.Version) > 0 {
			best = r
		}
	}
	return best
}

func downloadVerifiedArchive(ctx context.Context, client *http.Client, entry *feedEntry, feedOrigin *url.URL, token, stagingDir string, maxArchive int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return "", err
	}
	if token != "" && sameOrigin(req.URL, feedOrigin) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("archive HTTP %d for %s", resp.StatusCode, entry.URL)
	}

	tmp, err := os.CreateTemp(stagingDir, "download-*.zip")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	limit := min(entry.Size, maxArchive)
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", err
	}
	if written > limit {
		return "", fmt.Errorf("%w: download exceeded %d bytes", ErrArchiveTooLarge, limit)
	}
	if written != entry.Size {
		return "", fmt.Errorf("%w: got %d bytes, signed feed promised %d", ErrArchiveHashMismatch, written, entry.Size)
	}
	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(entry.SHA256)) != 1 {
		return "", fmt.Errorf("%w: got %s, want %s", ErrArchiveHashMismatch, gotHash, entry.SHA256)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	keep = true
	return tmpPath, nil
}
