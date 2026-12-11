package desktopfeed

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Dreamcoder08/sipges/apps/api-go/internal/platform/desktoprelease"
)

const maxZipEntries = 50_000

// extractZipSafe unpacks zipPath into dst while defending against zip-slip path traversal,
// chained-symlink escapes, special files, entry floods, and zip bombs (ADR 0037 §4).
func extractZipSafe(zipPath, dst string, maxExtracted int64) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeArchive, err)
	}
	defer zr.Close() //nolint:errcheck // read-only

	if len(zr.File) > maxZipEntries {
		return fmt.Errorf("%w: archive has %d entries (limit %d)", ErrUnsafeArchive, len(zr.File), maxZipEntries)
	}

	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	absPkg := filepath.Join(absDst, desktoprelease.PackageDir)

	type validatedEntry struct {
		file       *zip.File
		trimmed    string
		targetPath string
		isDir      bool
		isSymlink  bool
	}

	// Pre-scan: validate every path, reject duplicates (case-insensitively), and collect all
	// symlink paths before touching the filesystem.
	entries := make([]validatedEntry, 0, len(zr.File))
	seen := make(map[string]bool, len(zr.File))
	symlinkPrefixes := make(map[string]bool)

	for _, f := range zr.File {
		rawName := f.Name
		isDir := strings.HasSuffix(rawName, "/") || f.FileInfo().IsDir()
		trimmed := strings.TrimSuffix(rawName, "/")
		if !desktoprelease.IsSafeRelative(trimmed) {
			return fmt.Errorf("%w: unsafe entry %q", ErrUnsafeArchive, rawName)
		}
		targetPath := filepath.Join(absDst, filepath.FromSlash(trimmed))
		if !isWithin(absDst, targetPath) {
			return fmt.Errorf("%w: entry %q escapes staging root", ErrUnsafeArchive, rawName)
		}
		lower := strings.ToLower(trimmed)
		if seen[lower] {
			return fmt.Errorf("%w: duplicate entry %q", ErrUnsafeArchive, rawName)
		}
		seen[lower] = true

		mode := f.Mode()
		isSymlink := mode&fs.ModeSymlink != 0
		if !isDir && !isSymlink && !mode.IsRegular() && mode != 0 {
			return fmt.Errorf("%w: unsupported file mode %v for %q", ErrUnsafeArchive, mode, rawName)
		}
		if isSymlink {
			if !strings.HasPrefix(trimmed, desktoprelease.PackageDir+"/") {
				return fmt.Errorf("%w: symlink %q outside package/", ErrUnsafeArchive, rawName)
			}
			symlinkPrefixes[lower] = true
		}
		entries = append(entries, validatedEntry{
			file:       f,
			trimmed:    trimmed,
			targetPath: targetPath,
			isDir:      isDir,
			isSymlink:  isSymlink,
		})
	}

	// Reject any entry (dir, file, or symlink) that traverses through a symlink entry.
	for _, e := range entries {
		if hasAncestorIn(strings.ToLower(e.trimmed), symlinkPrefixes) {
			return fmt.Errorf("%w: entry %q traverses through a symlink", ErrUnsafeArchive, e.file.Name)
		}
	}

	// Pass 1: extract directories and regular files only (no symlinks exist on disk yet).
	var totalWritten int64
	for _, e := range entries {
		switch {
		case e.isSymlink:
			continue
		case e.isDir:
			if err := os.MkdirAll(e.targetPath, 0o750); err != nil {
				return err
			}
		default:
			if err := os.MkdirAll(filepath.Dir(e.targetPath), 0o750); err != nil {
				return err
			}
			remaining := maxExtracted - totalWritten
			if remaining < 0 {
				return fmt.Errorf("%w: extracted bytes exceed limit %d", ErrArchiveTooLarge, maxExtracted)
			}
			written, err := extractRegularFile(e.file, e.targetPath, remaining)
			if err != nil {
				return err
			}
			totalWritten += written
		}
	}

	// Pass 2: create validated internal symlinks inside package/.
	for _, e := range entries {
		if !e.isSymlink {
			continue
		}
		linkTarget, err := readZipEntryBounded(e.file, 4096)
		if err != nil {
			return err
		}
		linkStr := string(linkTarget)
		if linkStr == "" || strings.HasPrefix(linkStr, "/") || strings.Contains(linkStr, `\`) || filepath.IsAbs(linkStr) {
			return fmt.Errorf("%w: unsafe symlink target %q", ErrUnsafeArchive, linkStr)
		}
		resolved := filepath.Clean(filepath.Join(filepath.Dir(e.targetPath), filepath.FromSlash(linkStr)))
		if !isWithin(absPkg, resolved) {
			return fmt.Errorf("%w: symlink %q escapes package/", ErrUnsafeArchive, e.file.Name)
		}
		if err := os.MkdirAll(filepath.Dir(e.targetPath), 0o750); err != nil {
			return err
		}
		if err := os.Symlink(filepath.FromSlash(linkStr), e.targetPath); err != nil {
			return err
		}
	}
	return nil
}

func hasAncestorIn(lowerPath string, set map[string]bool) bool {
	if len(set) == 0 {
		return false
	}
	for i := strings.IndexByte(lowerPath, '/'); i >= 0; {
		if set[lowerPath[:i]] {
			return true
		}
		next := strings.IndexByte(lowerPath[i+1:], '/')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return false
}

func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readZipEntryBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: symlink target too long", ErrUnsafeArchive)
	}
	return data, nil
}

func extractRegularFile(f *zip.File, targetPath string, remaining int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close() //nolint:errcheck // read-only

	perm := f.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm) //nolint:gosec // targetPath verified inside staging root
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
	closeErr := out.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if written > remaining {
		return written, fmt.Errorf("%w: extracted bytes exceed limit", ErrArchiveTooLarge)
	}
	return written, nil
}
