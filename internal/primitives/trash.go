package primitives

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

// trashMu serializes Trash destination reservation inside this process: the
// monotonic "name", "name 2", "name 3", ... candidates are handed out one at a
// time. On macOS every file type is additionally moved with an atomic
// RENAME_EXCL rename; elsewhere regular files are hard-linked into an
// atomically claimed name and symlinks claim the name with an exclusive create,
// while directories get a process-unique suffix.
var trashMu sync.Mutex

// trashSeq feeds the process-unique directory names used on platforms without
// an exclusive rename.
var trashSeq atomic.Uint64

// moveToTrash moves target into the configured Trash directory using a
// collision-safe Finder-like unique name. Cross-device moves fall back to a
// copy-then-remove that preserves symlinks, modes, and directory structure.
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

	// Without an exclusive rename a directory move cannot refuse an occupied
	// destination portably, so directories get a process-unique name instead.
	unique := !exclusiveRenameSupported && info.IsDir()
	name := filepath.Base(cleanTarget)
	for attempt := 0; attempt < maxCollisionAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		dest := filepath.Join(trashDir, trashCandidateName(name, attempt, unique))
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

// trashCandidateName returns "name.ext", "name 2.ext", "name 3.ext", ... or,
// when unique is set, a name suffixed with the PID, a monotonic counter, and
// random bits so it cannot collide with another worker's candidate.
func trashCandidateName(name string, attempt int, unique bool) string {
	if unique {
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		return fmt.Sprintf("%s %d-%d-%08x%s", stem, os.Getpid(), trashSeq.Add(1), rand.Uint32(), ext)
	}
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
	mode := info.Mode()
	if exclusiveRenameSupported {
		err := renameExclusive(src, dest)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, os.ErrExist):
			return fmt.Errorf("%w: %v", errTrashNameTaken, err)
		case errors.Is(err, syscall.EXDEV):
			return p.copyAcrossDevices(ctx, src, dest)
		case exclusiveRenameUnavailable(err):
			// This filesystem does not implement RENAME_EXCL; fall through to
			// the portable path.
		default:
			return fmt.Errorf("primitives: move %q to trash: %w", src, err)
		}
	}
	switch {
	case mode.IsRegular():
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
			return err
		case !linkUnsupported(err):
			return fmt.Errorf("primitives: link %q into trash: %w", src, err)
		}
		// Hard links are unavailable (cross-device or filesystem without
		// link support): fall through to an exclusively reserved name.
		if err := reserveTrashDest(src, dest, mode); err != nil {
			return err
		}
		return p.renameOrCopy(ctx, src, dest, true)
	case mode.IsDir():
		if _, statErr := os.Lstat(dest); statErr == nil {
			return fmt.Errorf("%w: %s", errTrashNameTaken, dest)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		return p.renameOrCopy(ctx, src, dest, false)
	default:
		if err := reserveTrashDest(src, dest, mode); err != nil {
			return err
		}
		return p.renameOrCopy(ctx, src, dest, true)
	}
}

// exclusiveRenameUnavailable reports whether RENAME_EXCL is not implemented by
// the underlying filesystem.
func exclusiveRenameUnavailable(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ENOSYS)
}

// renameOrCopy moves src onto dest with a plain rename, falling back to an
// exclusive copy when the Trash is on another device. reserved reports whether
// dest was claimed by reserveTrashDest and may therefore be replaced or
// removed by this call.
func (p *fsPrimitive) renameOrCopy(ctx context.Context, src, dest string, reserved bool) error {
	if err := os.Rename(src, dest); err == nil {
		return nil
	} else if nameTaken(err) {
		return fmt.Errorf("%w: %v", errTrashNameTaken, err)
	} else if !errors.Is(err, syscall.EXDEV) {
		if reserved {
			_ = os.RemoveAll(dest)
		}
		return fmt.Errorf("primitives: move %q to trash: %w", src, err)
	}
	if reserved {
		if err := os.RemoveAll(dest); err != nil {
			return fmt.Errorf("primitives: release reserved trash destination %q: %w", dest, err)
		}
	}
	return p.copyAcrossDevices(ctx, src, dest)
}

// copyAcrossDevices copies src to dest when the Trash is on another device.
// Only a destination this call actually claimed is ever cleaned up; a name
// that belongs to another writer is left untouched and reported as taken.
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

// nameTaken reports whether a rename failed because the destination name is
// occupied by a directory or file of another type.
func nameTaken(err error) bool {
	return errors.Is(err, os.ErrExist) ||
		errors.Is(err, syscall.ENOTEMPTY) ||
		errors.Is(err, syscall.ENOTDIR)
}

// reserveTrashDest claims dest with a create operation that fails with
// os.ErrExist when the name is taken. The placeholder is owned by this call
// and is replaced by the subsequent rename (or removed before copying).
func reserveTrashDest(src, dest string, mode os.FileMode) error {
	if mode&os.ModeSymlink != 0 {
		link, err := os.Readlink(src)
		if err != nil {
			return fmt.Errorf("primitives: read link %q: %w", src, err)
		}
		return os.Symlink(link, dest)
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// linkUnsupported reports whether os.Link failed for a reason that the
// reservation-plus-rename fallback can handle.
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
