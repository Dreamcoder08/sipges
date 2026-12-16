package main

import (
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

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktopfeed"
	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

func TestSipgesFeedSignRoundTripWithDesktopFeed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, _ := x509.MarshalPKCS8PrivateKey(priv)
	keyPath := filepath.Join(t.TempDir(), "update.pem")
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), 0o600)

	pubDER, _ := x509.MarshalPKIXPublicKey(pub)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	host := desktoprelease.Platform{OS: "win32", Arch: "x64"}
	relDir := filepath.Join(t.TempDir(), "release-1.2.0")
	pkg := filepath.Join(relDir, "package")
	_ = os.MkdirAll(filepath.Join(pkg, "references"), 0o755)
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
	_ = os.WriteFile(filepath.Join(relDir, desktoprelease.ManifestName), manifestBytes, 0o644)
	_ = os.WriteFile(filepath.Join(relDir, desktoprelease.SignatureName), []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes))+"\n"), 0o644)

	outDir := t.TempDir()
	srv := httptest.NewServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	var stdout bytes.Buffer
	if err := run([]string{
		"--release", relDir,
		"--key", keyPath,
		"--out", outDir,
		"--base-url", srv.URL,
		"--ttl-days", "14",
	}, &stdout); err != nil {
		t.Fatalf("run sipges-feed-sign: %v", err)
	}

	res, err := desktopfeed.FetchUpdate(context.Background(), desktopfeed.Options{
		FeedURL:           srv.URL + "/feed.json",
		TrustedKey:        pub,
		Current:           &desktoprelease.Current{Version: "1.1.0"},
		Host:              host,
		StagingDir:        t.TempDir(),
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("desktopfeed.FetchUpdate on signed feed: %v", err)
	}
	if res.Manifest == nil || res.Manifest.Version != "1.2.0" || res.ReleaseDir == "" {
		t.Fatalf("unexpected FetchUpdate result: %+v", res)
	}
}
