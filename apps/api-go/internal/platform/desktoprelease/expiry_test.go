package desktoprelease

import (
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestManifestExpiresAtParsing(t *testing.T) {
	key := newKey(t)
	pub := key.Public().(ed25519.PublicKey)

	t.Run("absent is valid and nil", func(t *testing.T) {
		dir := signedRelease(t, filepath.Join(t.TempDir(), "rel"), key, "1.2.0")
		rel, err := ReadRelease(dir, pub)
		if err != nil {
			t.Fatalf("ReadRelease: %v", err)
		}
		if rel.Manifest.ExpiresAt != nil {
			t.Fatalf("expected nil ExpiresAt, got %v", rel.Manifest.ExpiresAt)
		}
		if err := CheckExpiry(rel.Manifest, time.Now().UTC()); err != nil {
			t.Fatalf("CheckExpiry: %v", err)
		}
	})

	t.Run("null is valid and nil", func(t *testing.T) {
		dir := signedRelease(t, filepath.Join(t.TempDir(), "rel"), key, "1.2.0")
		resign(t, dir, key, func(m map[string]any) { m["expiresAt"] = nil })
		rel, err := ReadRelease(dir, pub)
		if err != nil {
			t.Fatalf("ReadRelease: %v", err)
		}
		if rel.Manifest.ExpiresAt != nil {
			t.Fatalf("expected nil ExpiresAt, got %v", rel.Manifest.ExpiresAt)
		}
	})

	t.Run("valid RFC3339 is parsed as UTC", func(t *testing.T) {
		dir := signedRelease(t, filepath.Join(t.TempDir(), "rel"), key, "1.2.0")
		resign(t, dir, key, func(m map[string]any) { m["expiresAt"] = "2026-12-31T23:59:59-05:00" })
		rel, err := ReadRelease(dir, pub)
		if err != nil {
			t.Fatalf("ReadRelease: %v", err)
		}
		want := time.Date(2027, 1, 1, 4, 59, 59, 0, time.UTC)
		if rel.Manifest.ExpiresAt == nil || !rel.Manifest.ExpiresAt.Equal(want) {
			t.Fatalf("ExpiresAt = %v, want %v", rel.Manifest.ExpiresAt, want)
		}
	})

	for _, tc := range []struct {
		name string
		val  any
	}{
		{"number", 1700000000},
		{"empty string", ""},
		{"date only", "2026-12-31"},
		{"no timezone", "2026-12-31T12:00:00"},
	} {
		t.Run("invalid "+tc.name, func(t *testing.T) {
			dir := signedRelease(t, filepath.Join(t.TempDir(), "rel"), key, "1.2.0")
			resign(t, dir, key, func(m map[string]any) { m["expiresAt"] = tc.val })
			_, err := ReadRelease(dir, pub)
			var relErr *Error
			if !errors.As(err, &relErr) || relErr.Kind != KindManifestInvalid {
				t.Fatalf("expected KindManifestInvalid, got %v", err)
			}
		})
	}
}

func TestCheckExpiryAndFindUpdate(t *testing.T) {
	key := newKey(t)
	pub := key.Public().(ed25519.PublicKey)

	exp := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	m := &Manifest{Version: "1.2.0", ExpiresAt: &exp}

	if err := CheckExpiry(m, exp.Add(-time.Second)); err != nil {
		t.Fatalf("before expiry should pass, got %v", err)
	}
	for _, now := range []time.Time{exp, exp.Add(time.Second)} {
		err := CheckExpiry(m, now)
		var relErr *Error
		if !errors.As(err, &relErr) || !IsRefused(err) || relErr.Kind != KindManifestExpired {
			t.Fatalf("at/after expiry (%v) expected refused KindManifestExpired, got %v", now, err)
		}
	}

	// FindUpdate skips an expired release and selects the valid older-but-newer-than-installed one.
	root := t.TempDir()
	installedDir := filepath.Join(root, "versions", "1.0.0")
	put(t, filepath.Join(installedDir, PublicKeyName), publicPEM(t, pub))
	put(t, filepath.Join(root, PointerName), `{"version":"1.0.0","path":"versions/1.0.0"}`)

	source := t.TempDir()
	expiredDir := signedRelease(t, filepath.Join(source, "rel-1.3.0"), key, "1.3.0")
	resign(t, expiredDir, key, func(m map[string]any) { m["expiresAt"] = "2020-01-01T00:00:00Z" })
	validDir := signedRelease(t, filepath.Join(source, "rel-1.2.0"), key, "1.2.0")
	resign(t, validDir, key, func(m map[string]any) { m["expiresAt"] = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339) })

	found, err := FindUpdate(root, source, testHost)
	if err != nil {
		t.Fatalf("FindUpdate: %v", err)
	}
	if found.Available == nil || found.Available.Version != "1.2.0" {
		t.Fatalf("expected 1.2.0 available, got %+v", found.Available)
	}
	if len(found.Skipped) != 1 || found.Skipped[0].Release != expiredDir {
		t.Fatalf("expected expired 1.3.0 skipped, got %+v", found.Skipped)
	}
}
