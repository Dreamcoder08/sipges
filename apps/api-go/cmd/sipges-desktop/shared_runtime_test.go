package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveBinsSharedPG18Runtime(t *testing.T) {
	t.Run("bundled postgresql/bin takes precedence over shared runtime", func(t *testing.T) {
		root := t.TempDir()
		ver := filepath.Join(root, "versions", "1.2.0")
		bundled := filepath.Join(ver, "postgresql", "bin")
		shared := filepath.Join(root, "runtime", "pg18-18.6-2", "bin")
		_ = os.MkdirAll(bundled, 0o755)
		_ = os.MkdirAll(shared, 0o755)

		bins, err := resolveBins(ver, "")
		if err != nil {
			t.Fatalf("resolveBins: %v", err)
		}
		if bins.pgBin != bundled {
			t.Fatalf("pgBin = %q, want bundled %q", bins.pgBin, bundled)
		}
	})

	t.Run("app-only version with pg18-runtime.txt resolves pinned shared runtime", func(t *testing.T) {
		root := t.TempDir()
		ver := filepath.Join(root, "versions", "1.2.0")
		pinned := filepath.Join(root, "runtime", "pg18-18.6-2", "bin")
		newer := filepath.Join(root, "runtime", "pg18-18.7-1", "bin")
		_ = os.MkdirAll(ver, 0o755)
		_ = os.MkdirAll(pinned, 0o755)
		_ = os.MkdirAll(newer, 0o755)
		_ = os.WriteFile(filepath.Join(ver, "pg18-runtime.txt"), []byte("pg18-18.6-2\n"), 0o644)

		bins, err := resolveBins(ver, "")
		if err != nil {
			t.Fatalf("resolveBins: %v", err)
		}
		if bins.pgBin != pinned {
			t.Fatalf("pgBin = %q, want pinned %q", bins.pgBin, pinned)
		}
	})

	t.Run("app-only version without pin falls back to newest shared pg18 runtime", func(t *testing.T) {
		root := t.TempDir()
		ver := filepath.Join(root, "versions", "1.2.0")
		older := filepath.Join(root, "runtime", "pg18-18.6-1", "bin")
		newer := filepath.Join(root, "runtime", "pg18-18.6-2", "bin")
		_ = os.MkdirAll(ver, 0o755)
		_ = os.MkdirAll(older, 0o755)
		_ = os.MkdirAll(newer, 0o755)

		bins, err := resolveBins(ver, "")
		if err != nil {
			t.Fatalf("resolveBins: %v", err)
		}
		if bins.pgBin != newer {
			t.Fatalf("pgBin = %q, want newest %q", bins.pgBin, newer)
		}
	})

	t.Run("rejects unsafe pg18-runtime.txt traversal and symlinked runtime dirs", func(t *testing.T) {
		root := t.TempDir()
		ver := filepath.Join(root, "versions", "1.2.0")
		_ = os.MkdirAll(ver, 0o755)
		_ = os.MkdirAll(filepath.Join(root, "runtime"), 0o755)
		_ = os.WriteFile(filepath.Join(ver, "pg18-runtime.txt"), []byte("../escape\n"), 0o644)

		if _, err := resolveBins(ver, ""); err == nil {
			t.Fatal("expected error for traversal pin")
		}

		// Symlinked runtime dir must also be rejected.
		realTarget := t.TempDir()
		_ = os.MkdirAll(filepath.Join(realTarget, "bin"), 0o755)
		_ = os.Symlink(realTarget, filepath.Join(root, "runtime", "pg18-18.6-2"))
		_ = os.WriteFile(filepath.Join(ver, "pg18-runtime.txt"), []byte("pg18-18.6-2\n"), 0o644)
		if _, err := resolveBins(ver, ""); err == nil {
			t.Fatal("expected error for symlinked runtime dir")
		}
	})
}
