// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package cache stores a host's plugins. Content lives by digest in a store
// (blobs/sha256/<hex>); a plugin a host runs is also linked at a readable
// path (<namespace>/<kind>/<name>/<version>/<name>-<kind>), so process lists
// and paths name it. An entry is written under a temporary name, checked
// against its digest and only then renamed into place, so a half-written
// entry is never visible. Every read checks the digest again, so a cached
// binary that changed on disk is refused before it is run.
package cache

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blairham/plugin-registry/digest"
)

// ErrNotFound reports a digest the cache does not hold.
var ErrNotFound = errors.New("not in cache")

// Cache is a plugin directory: a content store and readable links.
type Cache struct {
	// Dir is the directory.
	Dir string
	// Legacy are older directories read from when Dir lacks a digest: what
	// is found there, and verified, is copied into Dir. They are never
	// written to or pruned.
	Legacy []string
}

// SharedDir is the plugin directory every host on the machine shares:
// $XDG_DATA_HOME/plugin-registry/plugins, with ~/.local/share when
// XDG_DATA_HOME is unset, on macOS too. Like DefaultDir it is data, not a
// cache the system may empty.
func SharedDir() (string, error) {
	base, err := dataHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "plugin-registry", "plugins"), nil
}

func dataHome() (string, error) {
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return base, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}

// blobs is the content store's directory under Dir.
const blobs = "blobs"

// linkDepth is how many path segments a readable link has:
// <namespace>/<kind>/<name>/<version>/<binary>.
const linkDepth = 5

// DefaultDir is a host's own plugin directory, from before the shared one:
// $XDG_DATA_HOME/<host>/plugins/registry, with ~/.local/share when
// XDG_DATA_HOME is unset, on macOS too. It is data, not a cache the system
// may empty: a standing environment's teardown runs the exact plugin that set
// it up. A host reads it as a Legacy directory of SharedDir.
func DefaultDir(host string) (string, error) {
	if host == "" || filepath.Base(host) != host || strings.HasPrefix(host, ".") {
		return "", fmt.Errorf("cache: invalid host name %q", host)
	}
	base, err := dataHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, host, "plugins", "registry"), nil
}

// Path is where d's content lives, whether or not it is there yet.
func (c Cache) Path(d digest.Digest) string {
	return filepath.Join(c.Dir, blobs, digest.Algorithm, d.Hex())
}

// Put stores everything r yields under want, and returns its path. Content
// whose digest is not want is discarded and reported as a *digest.MismatchError.
// Putting a digest the cache already holds verifies the existing entry and
// returns it.
func (c Cache) Put(want digest.Digest, r io.Reader) (string, error) {
	if _, err := digest.Parse(string(want)); err != nil {
		return "", err
	}
	if p, err := c.Get(want); err == nil {
		return p, nil
	}
	dst := c.Path(want)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp) //nolint:errcheck // gone after a successful rename

	v := digest.NewVerifier()
	if _, err := io.Copy(io.MultiWriter(f, v), r); err != nil {
		f.Close() //nolint:errcheck,gosec // the copy error is the one to report
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if got := v.Digest(); got != want {
		return "", &digest.MismatchError{Want: want, Got: got}
	}
	if err := os.Chmod(tmp, 0o555); err != nil { //nolint:gosec // a cached plugin is executed
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Get returns d's path after checking that its content still has digest d.
// Content only a Legacy directory holds is verified there and copied in.
func (c Cache) Get(d digest.Digest) (string, error) {
	p, err := c.get(d)
	if !errors.Is(err, ErrNotFound) || len(c.Legacy) == 0 {
		return p, err
	}
	own := Cache{Dir: c.Dir}
	for _, dir := range c.Legacy {
		old, lerr := (Cache{Dir: dir}).get(d)
		if lerr != nil {
			continue // not there, or changed on disk: not to be trusted
		}
		f, oerr := os.Open(old) //nolint:gosec // a verified entry of a legacy directory
		if oerr != nil {
			continue
		}
		p, perr := own.Put(d, f)
		f.Close() //nolint:errcheck,gosec // read-only
		if perr == nil {
			return p, nil
		}
	}
	return "", err
}

func (c Cache) get(d digest.Digest) (string, error) {
	p := c.Path(d)
	f, err := os.Open(p) //nolint:gosec // a path under the cache, from a validated digest
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", ErrNotFound, d)
	}
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	got, err := digest.FromReader(f)
	if err != nil {
		return "", err
	}
	if got != d {
		return "", fmt.Errorf("cached %s: %w", p, &digest.MismatchError{Want: d, Got: got})
	}
	return p, nil
}

// Prune removes every store entry and readable link whose digest keep does not
// report, and returns the store digests it removed, sorted.
func (c Cache) Prune(keep func(digest.Digest) bool) ([]digest.Digest, error) {
	// Links first: a hard link keeps its content alive after the store entry
	// goes, so the two are pruned by the same rule.
	if err := c.pruneLinks(keep); err != nil {
		return nil, err
	}
	dir := filepath.Join(c.Dir, blobs, digest.Algorithm)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []digest.Digest
	for _, e := range ents {
		d, err := digest.Parse(digest.Algorithm + ":" + e.Name())
		if err != nil {
			continue // a temporary file, or something that is not ours
		}
		if keep(d) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, d)
	}
	slices.Sort(removed)
	return removed, nil
}

// Link makes d's content, which must be in the store, available at rel under
// Dir and returns that path: a hard link to the store entry, or a copy where
// the file system refuses one. rel must be a readable plugin path,
// <namespace>/<kind>/<name>/<version>/<binary>. An existing file at rel is
// kept only if it is the store entry or has digest d.
func (c Cache) Link(d digest.Digest, rel string) (string, error) {
	if !filepath.IsLocal(rel) || len(strings.Split(filepath.ToSlash(rel), "/")) != linkDepth ||
		strings.HasPrefix(rel, blobs+string(filepath.Separator)) {
		return "", fmt.Errorf("cache: %q is not a plugin path", rel)
	}
	src, err := c.Get(d)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(c.Dir, rel)
	if ok, err := sameContent(dst, src, d); err != nil || ok {
		return dst, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(dst), ".tmp-"+filepath.Base(dst))
	os.Remove(tmp) //nolint:errcheck,gosec // a leftover from an interrupted link, if any
	if err := os.Link(src, tmp); err != nil {
		if err := copyFile(src, tmp); err != nil {
			os.Remove(tmp) //nolint:errcheck,gosec // the copy error is the one to report
			return "", err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp) //nolint:errcheck,gosec // the rename error is the one to report
		return "", err
	}
	return dst, nil
}

// sameContent reports whether dst exists and is src (one inode) or has
// digest d.
func sameContent(dst, src string, d digest.Digest) (bool, error) {
	dst1, err := os.Stat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if src1, serr := os.Stat(src); serr == nil && os.SameFile(dst1, src1) {
		return true, nil
	}
	got, err := fileDigest(dst)
	if err != nil {
		return false, err
	}
	return got == d, nil
}

func fileDigest(p string) (digest.Digest, error) {
	f, err := os.Open(p) //nolint:gosec // a path under the cache
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	return digest.FromReader(f)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // a verified store entry
	if err != nil {
		return err
	}
	defer in.Close()                                                       //nolint:errcheck // read-only
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o555) //nolint:gosec // a plugin is executed
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close() //nolint:errcheck,gosec // the copy error is the one to report
		return err
	}
	return out.Close()
}

// pruneLinks removes every readable link whose content keep does not report,
// then the directories that leaves empty. Only files at link depth are
// considered: anything else under Dir is not a link and is left alone.
func (c Cache) pruneLinks(keep func(digest.Digest) bool) error {
	// Every read and removal goes through a root scoped to Dir, so a
	// directory swapped for a symlink mid-walk cannot reach outside it.
	root, err := os.OpenRoot(c.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // read and remove only
	var dirs []string
	err = fs.WalkDir(root.FS(), ".", func(rel string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		depth := len(strings.Split(rel, "/"))
		switch {
		case rel == ".":
			return nil
		case e.IsDir() && (rel == blobs || depth >= linkDepth):
			return fs.SkipDir
		case e.IsDir():
			dirs = append(dirs, rel)
			return nil
		case depth != linkDepth || !e.Type().IsRegular():
			return nil
		}
		return pruneLink(root, rel, keep)
	})
	if err != nil {
		return err
	}
	// Deepest first, so a version's directory goes before its name's.
	slices.Reverse(dirs)
	for _, d := range dirs {
		root.Remove(d) //nolint:errcheck,gosec // fails, as it should, unless empty
	}
	return nil
}

// pruneLink removes the link at rel unless keep reports its content.
func pruneLink(root *os.Root, rel string, keep func(digest.Digest) bool) error {
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	d, err := digest.FromReader(f)
	f.Close() //nolint:errcheck,gosec // read-only
	if err != nil {
		return err
	}
	if keep(d) {
		return nil
	}
	return root.Remove(rel)
}
