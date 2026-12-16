package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Roots confines every filesystem path the helper touches.
type Roots struct{ list []string }

func newRoots(in []string) (*Roots, error) {
	r := &Roots{}
	for _, p := range in {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("root %q is not absolute", p)
		}
		real, err := filepath.EvalSymlinks(filepath.Clean(p))
		if err != nil {
			return nil, fmt.Errorf("root %q: %w", p, err)
		}
		r.list = append(r.list, real)
	}
	return r, nil
}

// Resolve returns the cleaned path if it (after resolving symlinks of its
// existing ancestors) lies strictly inside one of the roots.
func (r *Roots) Resolve(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path %q is not absolute", p)
	}
	clean := filepath.Clean(p)
	real, err := resolveExisting(clean)
	if err != nil {
		return "", err
	}
	for _, root := range r.list {
		if real == root || strings.HasPrefix(real, root+string(filepath.Separator)) {
			return clean, nil
		}
	}
	return "", fmt.Errorf("path %q is outside the allowed roots", p)
}

// resolveExisting resolves symlinks in the longest existing prefix of p and
// appends the remaining components unchanged.
func resolveExisting(p string) (string, error) {
	rest := ""
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// safeRel rejects torrent file names that would escape their directory.
func safeRel(name string) (string, error) {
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
