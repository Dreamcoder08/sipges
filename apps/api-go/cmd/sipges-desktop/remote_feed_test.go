package main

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
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

func TestIsRemoteFeedURL(t *testing.T) {
	if !isRemoteFeedURL("https://updates.example.com/feed.json") {
		t.Fatal("expected https URL to be remote")
	}
	if !isRemoteFeedURL("http://127.0.0.1:8080/feed.json") {
		t.Fatal("expected http URL to be remote")
	}
	if isRemoteFeedURL("/tmp/releases") || isRemoteFeedURL(`C:\SIPGES-releases`) || isRemoteFeedURL("") {
		t.Fatal("local path or empty string must not be treated as remote URL")
	}
}

func TestUpdateSourcePrefersTheFeedURL(t *testing.T) {
	const feed = "https://updates.example.com/desktop-updates/feed.json"
	const local = "/root/SIPGES-app/releases"
	cases := []struct {
		name     string
		releases string
		environ  map[string]string
		want     string
	}{
		// The managed scripts pass the install's own releases/ folder, which an update never
		// rewrites: the machine's feed must win, or the laptop never polls it (ADR 0037).
		{"feed over the script's folder", local, map[string]string{"SIPGES_DESKTOP_UPDATE_URL": feed}, feed},
		{"feed over an explicit folder", "/mnt/usb/release", map[string]string{"SIPGES_DESKTOP_UPDATE_URL": " " + feed + " "}, feed},
		{"feed over an explicit feed argument", "https://other.example.com/feed.json", map[string]string{"SIPGES_DESKTOP_UPDATE_URL": feed}, feed},
		{"folder without a feed", local, nil, local},
		{"blank feed falls back to the folder", local, map[string]string{"SIPGES_DESKTOP_UPDATE_URL": "  "}, local},
		{"nothing configured", "", nil, ""},
		{"feed without a folder", "", map[string]string{"SIPGES_DESKTOP_UPDATE_URL": feed}, feed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lookup := func(name string) (string, bool) {
				value, ok := c.environ[name]
				return value, ok
			}
			if got := updateSource(c.releases, lookup); got != c.want {
				t.Fatalf("updateSource(%q) = %q, want %q", c.releases, got, c.want)
			}
		})
	}
}

func TestFindRemoteUpdateStagesVerifiedRelease(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	host := desktoprelease.HostPlatform()
	root := t.TempDir()
	installedDir := filepath.Join(root, "versions", "1.1.0")
	if err := os.MkdirAll(installedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installedDir, desktoprelease.PublicKeyName), []byte(pubPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, desktoprelease.PointerName), []byte(`{"version":"1.1.0","path":"versions/1.1.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build a signed release zip for 1.2.0.
	relTmp := filepath.Join(t.TempDir(), "rel")
	pkg := filepath.Join(relTmp, "package")
	if err := os.MkdirAll(filepath.Join(pkg, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.MarshalIndent(map[string]string{
		"version": "1.2.0", "platform": host.OS, "arch": host.Arch, "entry": "start.mjs",
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(pkg, "metadata.json"), append(meta, '\n'), 0o644)
	_ = os.WriteFile(filepath.Join(pkg, "start.mjs"), []byte("// 1.2.0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pkg, desktoprelease.PublicKeyName), []byte(pubPEM), 0o644)

	files := map[string]string{}
	dirs := []string{}
	_ = filepath.WalkDir(pkg, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == pkg {
			return err
		}
		rel, _ := filepath.Rel(pkg, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		data, _ := os.ReadFile(p)
		sum := sha256.Sum256(data)
		files[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	sort.Strings(dirs)
	manifestBytes, _ := json.MarshalIndent(map[string]any{
		"format":          1,
		"version":         "1.2.0",
		"minimumPrevious": nil,
		"platform":        host.OS,
		"arch":            host.Arch,
		"expiresAt":       time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
		"files":           files,
		"links":           map[string]string{},
		"directories":     dirs,
	}, "", "  ")
	manifestBytes = append(manifestBytes, '\n')
	_ = os.WriteFile(filepath.Join(relTmp, desktoprelease.ManifestName), manifestBytes, 0o644)
	_ = os.WriteFile(filepath.Join(relTmp, desktoprelease.SignatureName), []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes))+"\n"), 0o644)

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	_ = filepath.WalkDir(relTmp, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == relTmp {
			return err
		}
		rel, _ := filepath.Rel(relTmp, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			_, _ = zw.Create(rel + "/")
			return nil
		}
		w, _ := zw.Create(rel)
		data, _ := os.ReadFile(p)
		_, _ = w.Write(data)
		return nil
	})
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	zipSum := sha256.Sum256(zipBytes)

	var srv *httptest.Server
	var feedBytes []byte
	var feedSig string
	const token = "install-token-123"
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/feed.json":
			_, _ = w.Write(feedBytes)
		case "/feed.sig":
			_, _ = w.Write([]byte(feedSig))
		case "/1.2.0.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	feedBytes, _ = json.MarshalIndent(map[string]any{
		"format":    1,
		"expiresAt": time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339),
		"releases": []map[string]any{{
			"version":  "1.2.0",
			"platform": host.OS,
			"arch":     host.Arch,
			"url":      srv.URL + "/1.2.0.zip",
			"sha256":   hex.EncodeToString(zipSum[:]),
			"size":     len(zipBytes),
		}},
	}, "", "  ")
	feedBytes = append(feedBytes, '\n')
	feedSig = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, feedBytes)) + "\n"

	find := makeRemoteFind(context.Background(), token, host, true)
	found, err := find(root, srv.URL+"/feed.json")
	if err != nil {
		t.Fatalf("findRemoteUpdate: %v", err)
	}
	if found.Installed != "1.1.0" || found.Available == nil || found.Available.Version != "1.2.0" {
		t.Fatalf("unexpected Found: %+v", found)
	}
	if _, err := os.Stat(filepath.Join(found.Available.Release, desktoprelease.ManifestName)); err != nil {
		t.Fatalf("staged release missing manifest: %v", err)
	}

	// Simulate launcher.stillVerified re-checking the already-staged local directory on admin click.
	rechecked, err := find(root, found.Available.Release)
	if err != nil {
		t.Fatalf("stillVerified re-check on staged local dir failed: %v", err)
	}
	if rechecked.Available == nil || rechecked.Available.Version != "1.2.0" {
		t.Fatalf("unexpected re-checked Found: %+v", rechecked)
	}
}

func TestLauncherEnvStripsRemoteFeedSecrets(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"SIPGES_DESKTOP_UPDATE_URL=https://updates.example.com/feed.json",
		"SIPGES_DESKTOP_UPDATE_TOKEN=super-secret-token",
		"sipges_desktop_update_token=lower-secret",
	}
	env, err := launcherEnv(base, [][2]string{{"SIPGES_PORT", "8000"}})
	if err != nil {
		t.Fatalf("launcherEnv: %v", err)
	}
	for _, kv := range env {
		if kv == "SIPGES_DESKTOP_UPDATE_URL=https://updates.example.com/feed.json" ||
			kv == "SIPGES_DESKTOP_UPDATE_TOKEN=super-secret-token" ||
			kv == "sipges_desktop_update_token=lower-secret" {
			t.Fatalf("remote update env var leaked to API child: %s", kv)
		}
	}
}
