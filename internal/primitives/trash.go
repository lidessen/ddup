package primitives

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// trashMu serializes Trash destination reservation inside this process: the
// monotonic "name", "name 2", "name 3", ... candidates are handed out one at a
// time. Every move then claims its destination atomically: macOS and Linux
// rename with an exclusive flag (RENAME_EXCL / RENAME_NOREPLACE), and other
// platforms hard-link regular files and create everything else with O_EXCL,
// os.Mkdir, or os.Symlink. Nothing is ever moved with a plain rename onto an
// existing name.
var trashMu sync.Mutex

// moveToTrash moves target into the configured Trash directory using a
// collision-safe Finder-like unique name. Cross-device moves fall back to an
// exclusive copy-then-remove that preserves symlinks, modes, and directory
// structure.
//
// Destinations are never chosen by "stat then rename": every candidate name is
// claimed with an operation that fails atomically when the name is taken, and
// the next candidate is tried on os.ErrExist.
func (p *fsPrimitive) moveToTrash(ctx context.Context, target string) (string, error) {
	trashDirRaw := p.deps.TrashDir
	if strings.TrimSpace(trashDirRaw) == "" {
		home := p.deps.HomeDir
		if home == "" {
			home = p.deps.Guard.HomeDir()
		}
		trashDirRaw = filepath.Join(home, ".Trash")
	}
	trashDir, err := p.deps.Guard.Expand(trashDirRaw)
	if err != nil {
		return "", fmt.Errorf("primitives: trash directory %q: %w", trashDirRaw, err)
	}
	if err := p.deps.Guard.Check(trashDir); err != nil {
		return "", fmt.Errorf("primitives: trash directory %q: %w", trashDir, err)
	}
	cleanTarget := filepath.Clean(target)
	if cleanTarget == trashDir || strings.HasPrefix(trashDir, cleanTarget+string(os.PathSeparator)) {
		return "", fmt.Errorf("primitives: refusing to trash %q inside trash directory %q", target, trashDir)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := os.Lstat(cleanTarget)
	if err != nil {
		return "", fmt.Errorf("primitives: inspect %q before trashing: %w", target, err)
	}

	trashMu.Lock()
	defer trashMu.Unlock()
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return "", fmt.Errorf("primitives: create trash directory %q: %w", trashDir, err)
	}

	name := filepath.Base(cleanTarget)
	for attempt := 0; attempt < maxCollisionAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		dest := filepath.Join(trashDir, trashCandidateName(name, attempt))
		err := p.trashInto(ctx, cleanTarget, dest, info)
		if err == nil {
			return dest, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("primitives: unable to find unique trash destination for %q", name)
}

// trashCandidateName returns "name.ext", "name 2.ext", "name 3.ext", ...
func trashCandidateName(name string, attempt int) string {
	if attempt == 0 {
		return name
	}
	ext := filepath.Ext(name)
	return collisionName(strings.TrimSuffix(name, ext), ext, attempt+1)
}

// errTrashNameTaken marks a destination name that another writer already
// holds. It wraps os.ErrExist so callers can retry with the next candidate.
var errTrashNameTaken = fmt.Errorf("trash destination is already taken: %w", os.ErrExist)

// trashInto claims dest atomically and moves src there. It returns an error
// wrapping os.ErrExist when dest is already taken so the caller can retry with
// the next candidate name.
func (p *fsPrimitive) trashInto(ctx context.Context, src, dest string, info os.FileInfo) error {
	if exclusiveRenameSupported {
		err := renameExclusive(src, dest)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, os.ErrExist) || nameTaken(err):
			return fmt.Errorf("%w: %v", errTrashNameTaken, err)
		case errors.Is(err, syscall.EXDEV) || exclusiveRenameUnavailable(err):
			// Cross-device or a filesystem without the exclusive flag: copy
			// into an exclusively claimed destination and only then remove
			// the source. There is no plain-rename fallback.
			return p.copyAcrossDevices(ctx, src, dest)
		default:
			return fmt.Errorf("primitives: move %q to trash: %w", src, err)
		}
	}
	if info.Mode().IsRegular() {
		err := os.Link(src, dest)
		switch {
		case err == nil:
			// The link is the trashed file; dropping the source name
			// completes the move without ever overwriting dest.
			if rmErr := os.Remove(src); rmErr != nil {
				_ = os.Remove(dest)
				return fmt.Errorf("primitives: remove source %q after linking into trash: %w", src, rmErr)
			}
			return nil
		case errors.Is(err, os.ErrExist):
			return fmt.Errorf("%w: %v", errTrashNameTaken, err)
		case linkUnsupported(err):
			return p.copyAcrossDevices(ctx, src, dest)
		default:
			return fmt.Errorf("primitives: link %q into trash: %w", src, err)
		}
	}
	return p.copyAcrossDevices(ctx, src, dest)
}

// exclusiveRenameUnavailable reports whether the filesystem or kernel does
// not implement the exclusive rename flag.
func exclusiveRenameUnavailable(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.ENOSYS) ||
		errors.Is(err, syscall.EINVAL)
}

// nameTaken reports whether a rename failed because the destination name is
// occupied by a directory or file of another type.
func nameTaken(err error) bool {
	return errors.Is(err, os.ErrExist) ||
		errors.Is(err, syscall.ENOTEMPTY) ||
		errors.Is(err, syscall.ENOTDIR)
}

// copyAcrossDevices copies src to dest into an exclusively claimed
// destination and then removes src. Every destination is created with an
// operation that fails if it exists, so it is safe both as the cross-device
// fallback and as the portable path for directories and symlinks. Only a
// destination this call actually claimed is ever cleaned up; a name that
// belongs to another writer is left untouched and reported as taken.
func (p *fsPrimitive) copyAcrossDevices(ctx context.Context, src, dest string) error {
	claimed, err := copyTree(ctx, src, dest)
	if err != nil {
		if !claimed {
			if errors.Is(err, os.ErrExist) {
				return err
			}
			return fmt.Errorf("primitives: move %q to trash across devices: %w", src, err)
		}
		_ = os.RemoveAll(dest)
		if errors.Is(err, os.ErrExist) {
			return err
		}
		return fmt.Errorf("primitives: move %q to trash across devices: %w", src, err)
	}
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("primitives: remove source %q after cross-device trash copy: %w", src, err)
	}
	return nil
}

// linkUnsupported reports whether os.Link failed for a reason that the
// exclusive-copy fallback can handle.
func linkUnsupported(err error) bool {
	for _, target := range []error{
		syscall.EXDEV, syscall.EPERM, syscall.EOPNOTSUPP, syscall.ENOTSUP, syscall.ENOSYS, syscall.EMLINK,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// copyTree recursively copies src to dst without following symlinks. Every
// destination is created exclusively, so an occupied name fails with
// os.ErrExist instead of overwriting. claimed reports whether this call
// created dst; callers must only clean up a destination they claimed.
func copyTree(ctx context.Context, src, dst string) (claimed bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return false, err
	}
	mode := info.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		link, err := os.Readlink(src)
		if err != nil {
			return false, err
		}
		if err := os.Symlink(link, dst); err != nil {
			return false, err
		}
		return true, nil
	case mode.IsDir():
		if err := os.Mkdir(dst, mode.Perm()|0o700); err != nil {
			return false, err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return true, err
		}
		for _, entry := range entries {
			if _, err := copyTree(ctx, filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
				return true, err
			}
		}
		_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		return true, nil
	case mode.IsRegular():
		in, err := os.Open(src)
		if err != nil {
			return false, err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
		if err != nil {
			return false, err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return true, err
		}
		if err := out.Close(); err != nil {
			return true, err
		}
		_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
		return true, nil
	default:
		return false, fmt.Errorf("unsupported file type %s", mode.Type())
	}
}
