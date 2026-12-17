package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	rootStatusOK      = "ok"
	rootStatusMissing = "missing"
	rootStatusDenied  = "denied"
)

var (
	errOutsideRoots    = errors.New("path is outside the allowed roots")
	errRootUnavailable = errors.New("authorized root is unavailable")
)

// RootStatus reports the live accessibility of one configured root.
type RootStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// RootDiag reports the result of an active read/write/delete self-check on a root.
type RootDiag struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	FSType string `json:"fs_type,omitempty"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

// Roots confines every filesystem path the helper touches.
// Roots are NOT required to exist or be accessible at startup; their status is
// re-evaluated on every preflight, status check, and job execution.
type Roots struct {
	list []string
}

func newRoots(in []string) (*Roots, error) {
	if len(in) == 0 {
		return nil, errors.New("roots must list at least one directory")
	}
	r := &Roots{}
	seen := map[string]bool{}
	for _, p := range in {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" || !filepath.IsAbs(trimmed) {
			return nil, fmt.Errorf("root %q is not absolute", p)
		}
		clean := filepath.Clean(trimmed)
		if !seen[clean] {
			seen[clean] = true
			r.list = append(r.list, clean)
		}
	}
	return r, nil
}

// CheckRoot dynamically checks whether a configured root is ok, missing, or denied.
func checkRoot(root string) RootStatus {
	st, err := os.Stat(root)
	if err != nil {
		if isPermErr(err) {
			return RootStatus{Path: root, Status: rootStatusDenied, Error: err.Error()}
		}
		return RootStatus{Path: root, Status: rootStatusMissing, Error: err.Error()}
	}
	if !st.IsDir() {
		return RootStatus{Path: root, Status: rootStatusMissing, Error: "not a directory"}
	}
	// Verify read/traverse access (stat alone can succeed on a 0000 dir).
	f, err := os.Open(root)
	if err != nil {
		if isPermErr(err) {
			return RootStatus{Path: root, Status: rootStatusDenied, Error: err.Error()}
		}
		return RootStatus{Path: root, Status: rootStatusMissing, Error: err.Error()}
	}
	_, rerr := f.Readdirnames(1)
	_ = f.Close()
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) && rerr.Error() != "EOF" {
		if isPermErr(rerr) {
			return RootStatus{Path: root, Status: rootStatusDenied, Error: rerr.Error()}
		}
	}
	// Verify R_OK | W_OK | X_OK (4 | 2 | 1 = 7) on the directory.
	if err := syscall.Access(root, 0x7); err != nil {
		if isPermErr(err) || errors.Is(err, syscall.EROFS) {
			return RootStatus{Path: root, Status: rootStatusDenied, Error: err.Error()}
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
			return RootStatus{Path: root, Status: rootStatusMissing, Error: err.Error()}
		}
		return RootStatus{Path: root, Status: rootStatusDenied, Error: err.Error()}
	}
	return RootStatus{Path: root, Status: rootStatusOK}
}

func isPermErr(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

// Statuses returns the live status of every configured root in order.
func (r *Roots) Statuses() []RootStatus {
	out := make([]RootStatus, 0, len(r.list))
	for _, root := range r.list {
		out = append(out, checkRoot(root))
	}
	return out
}

// Resolve returns the cleaned path if it (after resolving symlinks of its
// existing ancestors) lies strictly inside one of the currently available roots.
// It returns errOutsideRoots if outside all roots, or errRootUnavailable if the
// matching root is currently missing or denied.
func (r *Roots) Resolve(p string) (string, error) {
	clean, _, _, err := r.resolveDetail(p)
	return clean, err
}

// resolveDetail returns (cleaned path, symlink-resolved path, matched root, err).
func (r *Roots) resolveDetail(p string) (string, string, string, error) {
	if !filepath.IsAbs(p) {
		return "", "", "", fmt.Errorf("%w: path %q is not absolute", errOutsideRoots, p)
	}
	clean := filepath.Clean(p)

	realP, err := resolveExisting(clean)
	if err != nil {
		if isPermErr(err) {
			// Check whether p lies under a configured root (which may be denied)
			// or escaped via symlink to an inaccessible path outside roots.
			approxP := resolveExistingPermissive(clean)
			for _, root := range r.list {
				realRoot := resolveExistingPermissive(root)
				if withinDir(approxP, realRoot) {
					st := checkRoot(root)
					return "", "", root, fmt.Errorf("%w: root %q is %s (%v)", errRootUnavailable, root, st.Status, err)
				}
			}
			return "", "", "", fmt.Errorf("%w: path %q", errOutsideRoots, p)
		}
		return "", "", "", err
	}

	for _, root := range r.list {
		realRoot, rerr := resolveExisting(root)
		if rerr != nil {
			realRoot = resolveExistingPermissive(root)
		}
		if withinDir(realP, realRoot) {
			st := checkRoot(root)
			if st.Status != rootStatusOK {
				return "", "", root, fmt.Errorf("%w: root %q is %s", errRootUnavailable, root, st.Status)
			}
			return clean, realP, root, nil
		}
	}
	return "", "", "", fmt.Errorf("%w: path %q", errOutsideRoots, p)
}

func withinDir(path, dir string) bool {
	if path == dir {
		return true
	}
	if dir == string(filepath.Separator) {
		return strings.HasPrefix(path, dir)
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

// resolveExisting resolves symlinks in the longest existing prefix of p and
// appends the remaining non-existent components unchanged.
func resolveExisting(p string) (string, error) {
	rest := ""
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if rest == "" {
				return real, nil
			}
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

// resolveExistingPermissive behaves like resolveExisting, but also walks up on
// permission errors so paths under a chmod-0000 root can still be matched
// against that root and classified as root_unavailable rather than outside_roots.
func resolveExistingPermissive(p string) string {
	rest := ""
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if rest == "" {
				return real
			}
			return filepath.Join(real, rest)
		}
		if !errors.Is(err, os.ErrNotExist) && !isPermErr(err) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

// existingAncestor returns the deepest existing path at or above p.
func existingAncestor(p string) string {
	cur := filepath.Clean(p)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

// safeRel rejects torrent file names that would escape their directory.
func safeRel(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("unsafe file name %q", name)
	}
	clean := filepath.Clean(name)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe file name %q", name)
	}
	return clean, nil
}

// splitTop returns the first path component and the remainder.
func splitTop(rel string) (top, rest string) {
	if i := strings.IndexRune(rel, filepath.Separator); i >= 0 {
		return rel[:i], rel[i+1:]
	}
	return rel, ""
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

var fsMagicNames = map[int64]string{
	0xEF53:     "ext2/3/4",
	0x9123683E: "btrfs",
	0x65735546: "fuseblk",
	0x7366746E: "ntfs3",
	0x5346544E: "ntfs",
	0x2011BAB0: "exfat",
	0x4D44:     "vfat",
	0x01021994: "tmpfs",
	0x58465342: "xfs",
	0x794C7630: "overlayfs",
}

func fsTypeName(path string) string {
	var sfs syscall.Statfs_t
	if err := syscall.Statfs(path, &sfs); err != nil {
		return ""
	}
	if name, ok := fsMagicNames[int64(sfs.Type)]; ok {
		return name
	}
	return fmt.Sprintf("0x%X", uint64(sfs.Type))
}

// DiagnoseRoots tests creating and removing a temporary file in each root,
// reporting filesystem type and result without leaving any file behind.
func (r *Roots) DiagnoseRoots() []RootDiag {
	out := make([]RootDiag, 0, len(r.list))
	for _, root := range r.list {
		st := checkRoot(root)
		d := RootDiag{
			Path:   root,
			Status: st.Status,
		}
		if st.Status != rootStatusOK {
			d.Error = st.Error
			out = append(out, d)
			continue
		}
		d.FSType = fsTypeName(root)
		rnd := make([]byte, 8)
		_, _ = rand.Read(rnd)
		probePath := filepath.Join(root, ".twui-diag-"+hex.EncodeToString(rnd))
		f, err := os.OpenFile(probePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			d.Error = "create temp file: " + err.Error()
			out = append(out, d)
			continue
		}
		_, werr := f.Write([]byte("twui-helper-diag\n"))
		cerr := f.Close()
		rerr := os.Remove(probePath)
		switch {
		case werr != nil:
			d.Error = "write temp file: " + werr.Error()
		case cerr != nil:
			d.Error = "close temp file: " + cerr.Error()
		case rerr != nil:
			d.Error = "remove temp file: " + rerr.Error()
		default:
			d.OK = true
		}
		out = append(out, d)
	}
	return out
}

// sameDeviceFunc and availSpaceFunc are injectable for deterministic testing of
// cross-FS and low-space branches.
var (
	sameDeviceFunc = defaultSameDevice
	availSpaceFunc = defaultAvailSpace
)

func defaultSameDevice(a, b string) *bool {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return nil
	}
	same := sa.Dev == sb.Dev
	return &same
}

func defaultAvailSpace(path string) (int64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), nil
}
