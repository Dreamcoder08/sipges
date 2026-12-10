package desktopfeed

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

var testHost = desktoprelease.Platform{OS: "linux", Arch: "x64"}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func publicPEM(t *testing.T, pub ed25519.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// buildReleaseZip creates a valid signed release directory and zips it into memory.
func buildReleaseZip(t *testing.T, key ed25519.PrivateKey, version string, extraZipEntry func(zw *zip.Writer)) []byte {
	t.Helper()
	pub := key.Public().(ed25519.PublicKey)
	dir := filepath.Join(t.TempDir(), "rel-"+version)
	pkg := filepath.Join(dir, "package")
	if err := os.MkdirAll(filepath.Join(pkg, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.MarshalIndent(map[string]string{
		"version": version, "platform": testHost.OS, "arch": testHost.Arch, "entry": "start.mjs",
	}, "", "  ")
	writeFile(t, filepath.Join(pkg, "metadata.json"), string(meta)+"\n")
	writeFile(t, filepath.Join(pkg, "start.mjs"), "// entry "+version+"\n")
	writeFile(t, filepath.Join(pkg, desktoprelease.PublicKeyName), publicPEM(t, pub))

	files := map[string]string{}
	dirs := []string{}
	if err := filepath.WalkDir(pkg, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == pkg {
			return err
		}
		rel, _ := filepath.Rel(pkg, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files[rel] = hex.EncodeToString(sum[:])
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(dirs)
	manifestObj := map[string]any{
		"format":          1,
		"version":         version,
		"minimumPrevious": nil,
		"platform":        testHost.OS,
		"arch":            testHost.Arch,
		"expiresAt":       time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339),
		"files":           files,
		"links":           map[string]string{},
		"directories":     dirs,
	}
	manifestBytes, err := json.MarshalIndent(manifestObj, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifestBytes = append(manifestBytes, '\n')
	writeFile(t, filepath.Join(dir, desktoprelease.ManifestName), string(manifestBytes))
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, manifestBytes)) + "\n"
	writeFile(t, filepath.Join(dir, desktoprelease.SignatureName), sig)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			_, err := zw.Create(rel + "/")
			return err
		}
		w, err := zw.Create(rel)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if extraZipEntry != nil {
		extraZipEntry(zw)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func signFeed(t *testing.T, key ed25519.PrivateKey, feed any) ([]byte, string) {
	t.Helper()
	data, err := json.MarshalIndent(feed, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, data)) + "\n"
	return data, sig
}

func TestFetchUpdateSuccessAndETag304(t *testing.T) {
	pub, priv := newKey(t)
	zipBytes := buildReleaseZip(t, priv, "1.2.0", nil)
	sum := sha256.Sum256(zipBytes)
	zipHash := hex.EncodeToString(sum[:])

	const wantToken = "secret-read-token"
	const wantETag = `"feed-v1.2.0"`
	var feedBytes []byte
	var feedSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/feed.json":
			if r.Header.Get("If-None-Match") == wantETag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", wantETag)
			_, _ = w.Write(feedBytes)
		case "/feed.sig":
			_, _ = w.Write([]byte(feedSig))
		case "/releases/1.2.0.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fixedExpiry := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	feedBytes, feedSig = signFeed(t, priv, map[string]any{
		"format":    1,
		"expiresAt": fixedExpiry,
		"releases": []map[string]any{{
			"version":  "1.2.0",
			"platform": testHost.OS,
			"arch":     testHost.Arch,
			"url":      srv.URL + "/releases/1.2.0.zip",
			"sha256":   zipHash,
			"size":     len(zipBytes),
		}},
	})

	staging := t.TempDir()
	current := &desktoprelease.Current{Version: "1.1.0"}
	res, err := FetchUpdate(context.Background(), Options{
		FeedURL:           srv.URL + "/feed.json",
		BearerToken:       wantToken,
		TrustedKey:        pub,
		Current:           current,
		Host:              testHost,
		StagingDir:        staging,
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("FetchUpdate: %v", err)
	}
	if res.NotModified || res.ReleaseDir == "" || res.Manifest == nil || res.Manifest.Version != "1.2.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.ETag != wantETag {
		t.Fatalf("ETag = %q, want %q", res.ETag, wantETag)
	}

	// Second call with ETag gets 304 Not Modified without downloading.
	res2, err := FetchUpdate(context.Background(), Options{
		FeedURL:           srv.URL + "/feed.json",
		BearerToken:       wantToken,
		ETag:              wantETag,
		TrustedKey:        pub,
		Current:           current,
		Host:              testHost,
		StagingDir:        staging,
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("FetchUpdate 304: %v", err)
	}
	if !res2.NotModified || res2.ReleaseDir != "" {
		t.Fatalf("expected NotModified, got %+v", res2)
	}
}

func TestFetchUpdateSecurityRefusals(t *testing.T) {
	pub, priv := newKey(t)
	_, otherPriv := newKey(t)
	validZip := buildReleaseZip(t, priv, "1.2.0", nil)
	sum := sha256.Sum256(validZip)
	validHash := hex.EncodeToString(sum[:])

	t.Run("rejects plain HTTP when AllowInsecureHTTP is false", func(t *testing.T) {
		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:    "http://127.0.0.1:9999/feed.json",
			TrustedKey: pub,
			Current:    &desktoprelease.Current{Version: "1.1.0"},
			Host:       testHost,
			StagingDir: t.TempDir(),
		})
		if err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Fatalf("expected HTTPS refusal, got %v", err)
		}
	})

	t.Run("rejects bad feed signature", func(t *testing.T) {
		feedBytes, badSig := signFeed(t, otherPriv, map[string]any{
			"format":    1,
			"expiresAt": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			"releases":  []any{},
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/feed.sig" {
				_, _ = w.Write([]byte(badSig))
				return
			}
			_, _ = w.Write(feedBytes)
		}))
		defer srv.Close()

		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrSignatureMismatch) {
			t.Fatalf("expected ErrSignatureMismatch, got %v", err)
		}
	})

	t.Run("rejects expired feed (anti-freeze)", func(t *testing.T) {
		feedBytes, sig := signFeed(t, priv, map[string]any{
			"format":    1,
			"expiresAt": "2020-01-01T00:00:00Z",
			"releases":  []any{},
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/feed.sig" {
				_, _ = w.Write([]byte(sig))
				return
			}
			_, _ = w.Write(feedBytes)
		}))
		defer srv.Close()

		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrFeedExpired) {
			t.Fatalf("expected ErrFeedExpired, got %v", err)
		}
	})

	t.Run("rejects SHA-256 mismatch and cleans staging", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   strings.Repeat("a", 64),
					"size":     len(validZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(validZip)
			}
		}))
		defer srv.Close()

		staging := t.TempDir()
		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        staging,
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrArchiveHashMismatch) {
			t.Fatalf("expected ErrArchiveHashMismatch, got %v", err)
		}
		entries, _ := os.ReadDir(staging)
		if len(entries) != 0 {
			t.Fatalf("expected clean staging dir after failure, found %d entries", len(entries))
		}
	})

	t.Run("rejects zip-slip path traversal and cleans staging", func(t *testing.T) {
		evilZip := buildReleaseZip(t, priv, "1.2.0", func(zw *zip.Writer) {
			w, err := zw.Create("../escape.txt")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte("pwned"))
		})
		evilSum := sha256.Sum256(evilZip)
		evilHash := hex.EncodeToString(evilSum[:])

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   evilHash,
					"size":     len(evilZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(evilZip)
			}
		}))
		defer srv.Close()

		staging := t.TempDir()
		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        staging,
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrUnsafeArchive) {
			t.Fatalf("expected ErrUnsafeArchive, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(staging), "escape.txt")); statErr == nil {
			t.Fatal("zip-slip wrote outside staging!")
		}
	})

	t.Run("rejects archive exceeding MaxArchiveBytes", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   validHash,
					"size":     len(validZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(validZip)
			}
		}))
		defer srv.Close()

		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			MaxArchiveBytes:   64,
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrArchiveTooLarge) {
			t.Fatalf("expected ErrArchiveTooLarge, got %v", err)
		}
	})

	t.Run("rejects chained-symlink escape in zip", func(t *testing.T) {
		evilZip := buildReleaseZip(t, priv, "1.2.0", func(zw *zip.Writer) {
			h1 := &zip.FileHeader{Name: "package/x/a/b/c", Method: zip.Store}
			h1.SetMode(fs.ModeSymlink | 0o777)
			w1, _ := zw.CreateHeader(h1)
			_, _ = w1.Write([]byte("../.."))

			h2 := &zip.FileHeader{Name: "package/x/a/b/c/d", Method: zip.Store}
			h2.SetMode(fs.ModeSymlink | 0o777)
			w2, _ := zw.CreateHeader(h2)
			_, _ = w2.Write([]byte("../../.."))

			w3, _ := zw.Create("package/x/a/b/c/d/evil.txt")
			_, _ = w3.Write([]byte("pwned"))
		})
		evilSum := sha256.Sum256(evilZip)
		evilHash := hex.EncodeToString(evilSum[:])

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   evilHash,
					"size":     len(evilZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(evilZip)
			}
		}))
		defer srv.Close()

		staging := t.TempDir()
		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        staging,
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrUnsafeArchive) {
			t.Fatalf("expected ErrUnsafeArchive for chained symlink, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(staging), "evil.txt")); statErr == nil {
			t.Fatal("chained symlink wrote outside staging!")
		}
	})

	t.Run("rejects uncompressed zip bomb exceeding MaxExtractedBytes", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   validHash,
					"size":     len(validZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(validZip)
			}
		}))
		defer srv.Close()

		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			MaxExtractedBytes: 32,
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrArchiveTooLarge) {
			t.Fatalf("expected ErrArchiveTooLarge for zip bomb, got %v", err)
		}
	})

	t.Run("rejects version spoofing between feed and signed release manifest", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.9.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      srv.URL + "/releases/1.2.0.zip",
					"sha256":   validHash,
					"size":     len(validZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/releases/1.2.0.zip":
				_, _ = w.Write(validZip)
			}
		}))
		defer srv.Close()

		_, err := FetchUpdate(context.Background(), Options{
			FeedURL:           srv.URL + "/feed.json",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			AllowInsecureHTTP: true,
		})
		if !errors.Is(err, ErrVersionMismatch) {
			t.Fatalf("expected ErrVersionMismatch, got %v", err)
		}
	})

	t.Run("strips Bearer token on cross-origin redirect", func(t *testing.T) {
		var gotForeignAuth string
		foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotForeignAuth = r.Header.Get("Authorization")
			_, _ = w.Write(validZip)
		}))
		defer foreignSrv.Close()

		var feedSrv *httptest.Server
		feedSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			feedBytes, sig := signFeed(t, priv, map[string]any{
				"format":    1,
				"expiresAt": time.Now().UTC().Add(time.Hour).Truncate(time.Hour).Format(time.RFC3339),
				"releases": []map[string]any{{
					"version":  "1.2.0",
					"platform": testHost.OS,
					"arch":     testHost.Arch,
					"url":      feedSrv.URL + "/redirect-to-foreign",
					"sha256":   validHash,
					"size":     len(validZip),
				}},
			})
			switch r.URL.Path {
			case "/feed.json":
				_, _ = w.Write(feedBytes)
			case "/feed.sig":
				_, _ = w.Write([]byte(sig))
			case "/redirect-to-foreign":
				http.Redirect(w, r, foreignSrv.URL+"/1.2.0.zip", http.StatusFound)
			}
		}))
		defer feedSrv.Close()

		res, err := FetchUpdate(context.Background(), Options{
			FeedURL:           feedSrv.URL + "/feed.json",
			BearerToken:       "top-secret-token",
			TrustedKey:        pub,
			Current:           &desktoprelease.Current{Version: "1.1.0"},
			Host:              testHost,
			StagingDir:        t.TempDir(),
			AllowInsecureHTTP: true,
		})
		if err != nil {
			t.Fatalf("FetchUpdate across redirect: %v", err)
		}
		if res.Manifest == nil || res.Manifest.Version != "1.2.0" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if gotForeignAuth != "" {
			t.Fatalf("Bearer token leaked to foreign origin: %q", gotForeignAuth)
		}
	})
}
