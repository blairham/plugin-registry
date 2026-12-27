// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package devconfig is a host's developer-mode settings: which plugins are
// replaced by local builds, and which local signing keys are trusted for
// artifacts read from local layouts.
//
// They live in the user's config directory, $XDG_CONFIG_HOME/<host>/dev.yaml,
// never in a project, so they cannot be committed by accident. The module
// owns this file outright, so it can rewrite it without knowing anything about
// the host's own config. <HOST>_DEV_OVERRIDES names another such file for one
// shell, and a host passes it on to the plugins it launches, so an override
// reaches nested hosts.
package devconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/blairham/plugin-registry/signature"
)

// File is the dev.yaml document.
type File struct {
	// Overrides maps a plugin address (short or full) to an absolute path:
	// a binary, or a Go module directory to build.
	Overrides map[string]string `yaml:"overrides,omitempty"`
	// Keys are public keys trusted for artifacts read from local layouts.
	Keys []Key `yaml:"keys,omitempty"`
}

// Key names a public key file trusted for one namespace.
type Key struct {
	Namespace string `yaml:"namespace"`
	Path      string `yaml:"path"`
}

// Shared is the name the dev file every host reads goes by: its path is
// Path(Shared), $XDG_CONFIG_HOME/plugin-registry/dev.yaml, and EnvVar(Shared),
// PLUGIN_REGISTRY_DEV_OVERRIDES, names another for one shell. A host's own
// file wins over it, override by override.
const Shared = "plugin-registry"

// EnvVar is the variable that names a dev file for one shell:
// "chaos-lab" -> "CHAOS_LAB_DEV_OVERRIDES".
func EnvVar(host string) string {
	return strings.ToUpper(strings.ReplaceAll(host, "-", "_")) + "_DEV_OVERRIDES"
}

// Path is where host's dev file is: EnvVar(host) if set, else
// $XDG_CONFIG_HOME/<host>/dev.yaml, else ~/.config/<host>/dev.yaml.
func Path(host string) (string, error) {
	if p := os.Getenv(EnvVar(host)); p != "" {
		return filepath.Abs(p)
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, host, "dev.yaml"), nil
}

// Load reads a dev file. A missing file is an empty one.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the user's own config file
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err = dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// Save writes f to path atomically, readable only by its owner.
func (f *File) Save(path string) error {
	b, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	if merr := os.MkdirAll(filepath.Dir(path), 0o700); merr != nil {
		return merr
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dev-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err = tmp.Write(b); err != nil {
		_ = tmp.Close() //nolint:errcheck // the write error is the one to report
		return err
	}
	if cerr := tmp.Close(); cerr != nil {
		return cerr
	}
	return os.Rename(tmp.Name(), path)
}

// Link overrides addr with target, which must exist: a binary or a Go module
// directory. It is stored as an absolute path.
func (f *File) Link(addr, target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if _, err = os.Stat(abs); err != nil {
		return fmt.Errorf("dev link %s: %w", addr, err)
	}
	if f.Overrides == nil {
		f.Overrides = map[string]string{}
	}
	f.Overrides[addr] = abs
	return nil
}

// Unlink removes addr's override and reports whether there was one.
func (f *File) Unlink(addr string) bool {
	_, ok := f.Overrides[addr]
	delete(f.Overrides, addr)
	return ok
}

// Trust adds a public key file for namespace, checking that it parses.
func (f *File) Trust(namespace, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(abs) //nolint:gosec // a key file the user named
	if err != nil {
		return err
	}
	if _, err = signature.ParsePublicKey(b); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, k := range f.Keys {
		if k.Namespace == namespace && k.Path == abs {
			return nil
		}
	}
	f.Keys = append(f.Keys, Key{Namespace: namespace, Path: abs})
	return nil
}

// TrustedKeys reads every trusted key.
func (f *File) TrustedKeys() ([]signature.Key, error) {
	out := make([]signature.Key, 0, len(f.Keys))
	for _, k := range f.Keys {
		b, err := os.ReadFile(k.Path)
		if err != nil {
			return nil, fmt.Errorf("trusted dev key: %w", err)
		}
		out = append(out, signature.Key{Namespace: k.Namespace, PEM: b})
	}
	return out, nil
}

// KeyPaths are where `plugin-registry dev keygen` writes the developer signing
// key and its public half: $XDG_CONFIG_HOME/blairham/dev-key.pem and
// dev-key.pub.pem. One key serves every host.
func KeyPaths() (private, public string, err error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	dir = filepath.Join(dir, "blairham")
	return filepath.Join(dir, "dev-key.pem"), filepath.Join(dir, "dev-key.pub.pem"), nil
}
