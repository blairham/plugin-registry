// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package source opens the places plugin artifacts are read from: a registry
// (GHCR by default, read anonymously) or an OCI image layout on disk, used for
// mirrors and for developer mode. Both are read through the same interface, so
// nothing above this package knows which one it has.
package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// LayoutScheme prefixes a location that is an OCI image layout directory.
const LayoutScheme = "oci-layout://"

// Source is one repository's artifacts: resolve a tag or digest, fetch
// content, list tags.
type Source interface {
	oras.ReadOnlyTarget
	registry.TagLister
}

// Target is a Source that can also be written, for publishing.
type Target interface {
	oras.Target
	registry.TagLister
}

// Options tune how a registry is reached.
type Options struct {
	// HTTPClient overrides the client. It defaults to oras's retrying client,
	// which honors HTTPS_PROXY, HTTP_PROXY and NO_PROXY.
	HTTPClient *http.Client
	// Token, when set, authenticates requests to TokenHost (a GITHUB_TOKEN in
	// CI), and only over HTTPS: a mirror or a -to naming any other host is
	// reached anonymously, so the token never leaves for a host it was not
	// issued for. Empty means anonymous, which is all a public package needs.
	Token string
	// TokenHost is the one registry host Token is sent to. Empty means
	// GitHubRegistry.
	TokenHost string
	// PlainHTTP talks HTTP instead of HTTPS. Only for a local test registry.
	PlainHTTP bool
}

// Open returns the repository repo at location, which is a registry host
// ("ghcr.io"), "http://<host:port>" for a plain-HTTP local registry, or
// "oci-layout://<dir>". A layout holds each repository in its own
// subdirectory, <dir>/<repo>.
func Open(ctx context.Context, location, repo string, o Options) (Target, error) {
	if dir, ok := strings.CutPrefix(location, LayoutScheme); ok {
		return openLayout(ctx, dir, repo)
	}
	if plain, ok := strings.CutPrefix(location, "http://"); ok {
		location, o.PlainHTTP = plain, true
	}
	return openRemote(location, repo, o)
}

func openLayout(ctx context.Context, dir, repo string) (Target, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("oci layout %q: want an absolute path", dir)
	}
	if strings.Contains(repo, "..") {
		return nil, fmt.Errorf("oci layout: repository %q leaves the layout", repo)
	}
	root := filepath.Join(dir, filepath.FromSlash(repo))
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	s, err := oci.NewWithContext(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("oci layout %s: %w", root, err)
	}
	return s, nil
}

func openRemote(host, repo string, o Options) (Target, error) {
	r, err := remote.NewRepository(host + "/" + repo)
	if err != nil {
		return nil, err
	}
	r.PlainHTTP = o.PlainHTTP
	hc := o.HTTPClient
	if hc == nil {
		hc = retry.DefaultClient
	}
	c := &auth.Client{Client: hc, Cache: auth.NewCache(), ClientID: "plugin-registry"}
	if o.sendsToken(host) {
		c.Credential = auth.StaticCredential(host, auth.Credential{Username: "token", Password: o.Token})
	}
	r.Client = c
	return r, nil
}

// GitHubRegistry is the registry a GITHUB_TOKEN is issued for.
const GitHubRegistry = "ghcr.io"

// sendsToken reports whether o.Token goes to host: set, over HTTPS, and host
// is the one it is for.
func (o Options) sendsToken(host string) bool {
	want := o.TokenHost
	if want == "" {
		want = GitHubRegistry
	}
	return o.Token != "" && !o.PlainHTTP && strings.EqualFold(host, want)
}

// ErrUnreadable reports a repository the source will not list: it does not
// exist, or it is not public. GHCR answers both with 403, so they cannot be
// told apart from outside.
var ErrUnreadable = errors.New("repository not found, or not public")

// Tags lists every tag in s.
func Tags(ctx context.Context, s registry.TagLister) ([]string, error) {
	var out []string
	err := s.Tags(ctx, "", func(t []string) error {
		out = append(out, t...)
		return nil
	})
	var resp *errcode.ErrorResponse
	if isNotFound(err) || isDenied(err) || (errors.As(err, &resp) && resp.StatusCode == http.StatusNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	return out, err
}

// ErrNotFound reports a tag or digest the source does not have.
var ErrNotFound = errors.New("not found in source")

// Resolve is s.Resolve with errors callers can test for: ErrNotFound for a
// tag or digest the repository lacks, ErrUnreadable for a repository the
// registry will not show.
func Resolve(ctx context.Context, s Source, ref string) (ocispec.Descriptor, error) {
	d, err := s.Resolve(ctx, ref)
	switch {
	case err == nil:
		return d, nil
	case isDenied(err):
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s: %w", ErrUnreadable, ref, err)
	case isNotFound(err):
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s: %w", ErrNotFound, ref, err)
	}
	return ocispec.Descriptor{}, err
}

func isNotFound(err error) bool {
	return errors.Is(err, errdef.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}

// isDenied reports a registry refusing the repository itself: GHCR answers a
// package that does not exist, or is private, with 403 when the token is
// requested.
func isDenied(err error) bool {
	var resp *errcode.ErrorResponse
	return errors.As(err, &resp) &&
		(resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden)
}
