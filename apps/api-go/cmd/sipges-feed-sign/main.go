// Command sipges-feed-sign packages a signed desktop release directory into a zip and writes a
// signed HTTPS feed (feed.json + feed.sig) offline using the operator's Ed25519 private key
// (ADR 0037 §3, §5). The resulting folder is uploaded directly to Cloudflare R2.
package main

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

type feedDoc struct {
	Format    int         `json:"format"`
	ExpiresAt string      `json:"expiresAt"`
	Releases  []feedEntry `json:"releases"`
}

type feedEntry struct {
	Version         string  `json:"version"`
	MinimumPrevious *string `json:"minimumPrevious,omitempty"`
	Platform        string  `json:"platform"`
	Arch            string  `json:"arch"`
	URL             string  `json:"url"`
	SHA256          string  `json:"sha256"`
	Size            int64   `json:"size"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sipges-feed-sign:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("sipges-feed-sign", flag.ContinueOnError)
	var releaseDir, keyPath, outDir, baseURL string
	var ttlDays int
	fs.StringVar(&releaseDir, "release", "", "signed release directory (release.json, release.sig, package/)")
	fs.StringVar(&keyPath, "key", "", "Ed25519 private key in PKCS#8 PEM format (kept offline)")
	fs.StringVar(&outDir, "out", "", "output directory for feed.json, feed.sig and releases/*.zip")
	fs.StringVar(&baseURL, "base-url", "", "HTTPS base URL where the feed directory will be served")
	fs.IntVar(&ttlDays, "ttl-days", 30, "anti-freeze validity window in days for feed.json expiresAt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if releaseDir == "" || keyPath == "" || outDir == "" || baseURL == "" {
		return errors.New("--release, --key, --out and --base-url are required")
	}
	if ttlDays < 1 || ttlDays > 365 {
		return fmt.Errorf("--ttl-days must be between 1 and 365 (got %d)", ttlDays)
	}
	if !strings.HasPrefix(strings.ToLower(baseURL), "https://") && !strings.HasPrefix(strings.ToLower(baseURL), "http://127.0.0.1:") {
		return errors.New("--base-url must use https://")
	}

	priv, err := loadPrivateKey(keyPath)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)

	// Verify the input release directory before packaging it.
	rel, err := desktoprelease.ReadRelease(releaseDir, pub)
	if err != nil {
		return fmt.Errorf("verify release: %w", err)
	}
	if err := desktoprelease.CheckPackage(releaseDir, rel.Manifest); err != nil {
		return fmt.Errorf("verify package: %w", err)
	}

	m := rel.Manifest
	zipName := fmt.Sprintf("sipges-%s-%s-%s.zip", m.Version, m.Platform, m.Arch)
	releasesOut := filepath.Join(outDir, "releases")
	if err := os.MkdirAll(releasesOut, 0o750); err != nil {
		return err
	}
	zipPath := filepath.Join(releasesOut, zipName)
	size, shaHex, err := packReleaseZip(releaseDir, zipPath)
	if err != nil {
		return err
	}

	entry := feedEntry{
		Version:         m.Version,
		MinimumPrevious: m.MinimumPrevious,
		Platform:        m.Platform,
		Arch:            m.Arch,
		URL:             strings.TrimRight(baseURL, "/") + "/releases/" + zipName,
		SHA256:          shaHex,
		Size:            size,
	}

	doc := feedDoc{
		Format:    1,
		ExpiresAt: time.Now().UTC().Add(time.Duration(ttlDays) * 24 * time.Hour).Truncate(time.Second).Format(time.RFC3339),
		Releases:  []feedEntry{entry},
	}
	feedBytes, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	feedBytes = append(feedBytes, '\n')
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, feedBytes)) + "\n"

	if err := os.WriteFile(filepath.Join(outDir, "feed.json"), feedBytes, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "feed.sig"), []byte(sig), 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Feed signed: %s (%s/%s, %d bytes, sha256 %s, expires %s)\n",
		m.Version, m.Platform, m.Arch, size, shaHex, doc.ExpiresAt)
	return nil
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path) //nolint:gosec // operator-supplied key path
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("key file is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 private key: %w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not Ed25519")
	}
	return priv, nil
}

func packReleaseZip(releaseDir, zipPath string) (int64, string, error) {
	out, err := os.OpenFile(zipPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) //nolint:gosec // operator-supplied output path
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(out, hasher)}
	zw := zip.NewWriter(cw)

	walkErr := filepath.WalkDir(releaseDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == releaseDir {
			return err
		}
		rel, err := filepath.Rel(releaseDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			hdr := &zip.FileHeader{Name: rel, Method: zip.Store}
			hdr.SetMode(fs.ModeSymlink | 0o777)
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			_, err = w.Write([]byte(filepath.ToSlash(target)))
			return err
		case d.IsDir():
			_, err := zw.Create(rel + "/")
			return err
		default:
			info, err := d.Info()
			if err != nil {
				return err
			}
			hdr, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			hdr.Name = rel
			hdr.Method = zip.Deflate
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			f, err := os.Open(p) //nolint:gosec // walking operator's verified release directory
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(w, f)
			_ = f.Close()
			return copyErr
		}
	})
	closeZipErr := zw.Close()
	closeFileErr := out.Close()
	if walkErr != nil {
		return 0, "", walkErr
	}
	if closeZipErr != nil {
		return 0, "", closeZipErr
	}
	if closeFileErr != nil {
		return 0, "", closeFileErr
	}
	return cw.n, hex.EncodeToString(hasher.Sum(nil)), nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
