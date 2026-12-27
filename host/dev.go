// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
)

// ErrDevOverride reports a dev override that cannot be used.
var ErrDevOverride = errors.New("dev override")

// devOverride returns the binary a dev override names for a, building it first
// when the override is a Go module directory. ok is false when a has none.
func (h *Host) devOverride(ctx context.Context, a address.Address) (string, bool, error) {
	target := ""
	for k, v := range h.DevOverrides {
		if b, err := h.Parse(k); err == nil && b == a {
			target = v
			break
		}
	}
	if target == "" {
		return "", false, nil
	}
	if h.IsFrozen() {
		return "", true, fmt.Errorf("%w: %s is overridden by %s, and a frozen run (CI) uses only what the lock pins",
			lock.ErrFrozen, a, target)
	}
	fi, err := os.Stat(target)
	if err != nil {
		return "", true, fmt.Errorf("%w for %s: %w", ErrDevOverride, a, err)
	}
	bin := target
	if fi.IsDir() {
		if bin, err = h.devBuild(ctx, a, target); err != nil {
			return "", true, err
		}
	} else if fi.Mode().Perm()&0o111 == 0 {
		return "", true, fmt.Errorf("%w for %s: %s is not executable", ErrDevOverride, a, target)
	}
	d, err := fileDigest(bin)
	if err != nil {
		return "", true, err
	}
	h.notice("%s: DEV OVERRIDE %s -> %s (%s)\n", h.Name, a, bin, d)
	return bin, true, nil
}

// devBuild builds the Go module in dir, reusing the last build when no source
// file changed. Builds live beside the plugin cache, keyed by a hash of the
// module's sources.
func (h *Host) devBuild(ctx context.Context, a address.Address, dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return "", fmt.Errorf("%w for %s: %s is a directory without a go.mod", ErrDevOverride, a, dir)
	}
	sum, err := sourceHash(dir)
	if err != nil {
		return "", err
	}
	c, err := h.cache()
	if err != nil {
		return "", err
	}
	out := filepath.Join(c.Dir, "dev-builds", sum, a.Name+"-"+a.Kind)
	if _, err = os.Stat(out); err == nil {
		return out, nil
	}
	if merr := os.MkdirAll(filepath.Dir(out), 0o700); merr != nil {
		return "", merr
	}
	tmp := out + ".tmp"
	cmd := exec.CommandContext(ctx, "go", "build", "-o", tmp, ".")
	cmd.Dir = dir
	cmd.Stdout = h.stderr()
	cmd.Stderr = h.stderr()
	h.notice("%s: building %s from %s\n", h.Name, a, dir)
	if err = cmd.Run(); err != nil {
		return "", fmt.Errorf("%w for %s: go build in %s: %w", ErrDevOverride, a, dir, err)
	}
	return out, os.Rename(tmp, out)
}

// sourceHash hashes the inputs of a build: every .go file (tests excluded),
// go.mod, go.sum and a go.work beside them, by path and content. Directories
// starting with "." or "_", and testdata, are skipped, as the go tool skips them.
func sourceHash(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		input := name == "go.mod" || name == "go.sum" || name == "go.work" ||
			(strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"))
		if !input {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		f, err := os.Open(p) //nolint:gosec // a file in the module the user linked
		if err != nil {
			return err
		}
		defer f.Close()                                        //nolint:errcheck // read-only
		_, _ = fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel)) //nolint:errcheck // a hash never fails a write
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:32], nil
}

func fileDigest(p string) (digest.Digest, error) {
	f, err := os.Open(p) //nolint:gosec // the dev override's binary
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	return digest.FromReader(f)
}

// LoadDev reads the user's dev files, this host's (devconfig.Path) and then
// the one every host shares (devconfig.Shared), and adds their overrides and
// trusted keys to h. Overrides already set on h win, then this host's file's.
func (h *Host) LoadDev() error {
	h.devFiles = nil
	for _, name := range h.devNames() {
		p, err := devconfig.Path(name)
		if err != nil {
			return err
		}
		f, err := devconfig.Load(p)
		if err != nil {
			return err
		}
		if h.DevOverrides == nil {
			h.DevOverrides = map[string]string{}
		}
		for k, v := range f.Overrides {
			if _, set := h.DevOverrides[k]; !set {
				h.DevOverrides[k] = v
			}
		}
		keys, err := f.TrustedKeys()
		if err != nil {
			return err
		}
		h.DevKeys = append(h.DevKeys, keys...)
		h.devFiles = append(h.devFiles, devFile{name: name, path: p})
	}
	return nil
}

// devNames are the names of the dev files the host reads, its own first.
func (h *Host) devNames() []string {
	if h.Name == devconfig.Shared {
		return []string{h.Name}
	}
	return []string{h.Name, devconfig.Shared}
}

// devFile is a dev file LoadDev read.
type devFile struct{ name, path string }

// PluginEnv is what a host adds to a plugin's environment: the dev files it
// read, each under the variable that names it, so a nested host the plugin
// runs sees the same overrides. It is empty when there is no dev file.
func (h *Host) PluginEnv() []string {
	var out []string
	for _, f := range h.devFiles {
		if _, err := os.Stat(f.path); err == nil {
			out = append(out, devconfig.EnvVar(f.name)+"="+f.path)
		}
	}
	return out
}
