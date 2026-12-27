// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package artifact publishes, inspects and installs plugin artifacts.
//
// A plugin version is an OCI image index with one manifest per platform. Each
// manifest's config has the plugin config media type, which is what marks it a
// plugin (GHCR keeps custom config media types; the OCI artifactType field is
// set too, but nothing relies on it). Its one layer is the binary as built,
// uncompressed, so the layer digest is the digest of the file that runs.
//
// Install reads every blob through the cache, so an installed plugin installs
// again with no source at all: that is how a locked project resolves offline.
package artifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	ocidigest "github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote/errcode"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// Media types.
const (
	ArtifactType    = "application/vnd.blairham.plugin.v1"
	ConfigMediaType = "application/vnd.blairham.plugin.config.v1+json"
	LayerMediaType  = "application/vnd.blairham.plugin.binary.v1"
)

// Size limits for what is read into memory. A binary streams to disk and is
// bounded only by its descriptor.
const (
	maxManifestSize = 4 << 20
	maxConfigSize   = 1 << 20
)

var (
	// ErrExists reports a version that is already published.
	ErrExists = errors.New("version already published")
	// ErrNotPlugin reports an artifact that is not a plugin of this format.
	ErrNotPlugin = errors.New("not a plugin artifact")
	// ErrOffline reports content that is not cached when there is no source.
	ErrOffline = errors.New("not cached, and no source to fetch from")
	// ErrPlatform reports a platform the artifact was not published for.
	ErrPlatform = errors.New("platform not published")
)

// Platform is an os/arch pair.
type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

func (p Platform) String() string { return p.OS + "/" + p.Architecture }

// Config describes one platform's binary.
//
// Host and Kind are the address's type (address.Address): the hosting
// program and the plugin kind for an older plugin, the type's domain and
// last segment for a host-neutral one. Family is the protocol family a
// host-neutral plugin serves ("cluster-provider"), and Protocol its version
// of it; an older plugin has no family, and Protocol is its host's protocol
// for its kind.
type Config struct {
	Requires       map[string]string `json:"requires,omitempty"`
	Host           string            `json:"host"`
	Kind           string            `json:"kind"`
	Name           string            `json:"name"`
	Family         string            `json:"family,omitempty"`
	Version        string            `json:"version"`
	MinHostVersion string            `json:"minHostVersion,omitempty"`
	Platform       Platform          `json:"platform"`
	Protocol       int               `json:"protocol"`
}

// Binary is one platform's build.
type Binary struct {
	Platform Platform
	Data     []byte
}

// Publish pushes base's version as an image index, one manifest per binary,
// and tags it. A version whose tag already exists is refused: tags must never
// be re-pointed, and the registry will not stop it.
func Publish(
	ctx context.Context,
	dst source.Target,
	base Config,
	bins []Binary,
	annotations map[string]string,
) (ocispec.Descriptor, error) {
	if _, err := version.Parse(base.Version); err != nil {
		return ocispec.Descriptor{}, err
	}
	if len(bins) == 0 {
		return ocispec.Descriptor{}, errors.New("publish: no binaries")
	}
	if _, err := dst.Resolve(ctx, base.Version); err == nil {
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s %s", ErrExists, base.Name, base.Version)
	} else if !errors.Is(err, errdef.ErrNotFound) {
		return ocispec.Descriptor{}, fmt.Errorf("checking for %s: %w", base.Version, err)
	}

	idx := ocispec.Index{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageIndex,
		ArtifactType: ArtifactType,
		Annotations:  annotations,
	}
	seen := map[string]bool{}
	for _, b := range bins {
		if seen[b.Platform.String()] {
			return ocispec.Descriptor{}, fmt.Errorf("publish: two binaries for %s", b.Platform)
		}
		seen[b.Platform.String()] = true

		cfg := base
		cfg.Platform = b.Platform
		cb, err := json.Marshal(cfg)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		cfgDesc, err := push(ctx, dst, ConfigMediaType, cb)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		layer, err := push(ctx, dst, LayerMediaType, b.Data)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		m := ocispec.Manifest{
			Versioned:    specs.Versioned{SchemaVersion: 2},
			MediaType:    ocispec.MediaTypeImageManifest,
			ArtifactType: ArtifactType,
			Config:       cfgDesc,
			Layers:       []ocispec.Descriptor{layer},
			Annotations:  annotations,
		}
		mb, err := json.Marshal(m)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		md, err := push(ctx, dst, ocispec.MediaTypeImageManifest, mb)
		if err != nil {
			return ocispec.Descriptor{}, err
		}
		md.ArtifactType = ArtifactType
		md.Platform = &ocispec.Platform{OS: b.Platform.OS, Architecture: b.Platform.Architecture}
		idx.Manifests = append(idx.Manifests, md)
	}
	slices.SortFunc(idx.Manifests, func(a, b ocispec.Descriptor) int {
		return strings.Compare(a.Platform.OS+"/"+a.Platform.Architecture, b.Platform.OS+"/"+b.Platform.Architecture)
	})
	ib, err := json.Marshal(idx)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	id, err := push(ctx, dst, ocispec.MediaTypeImageIndex, ib)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	if err := tag(ctx, dst, id, ib, base.Version); err != nil {
		return ocispec.Descriptor{}, err
	}
	return id, nil
}

// tagWait is how long tag waits before each retry (export_test.go shortens it).
var tagWait = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// tag points ref (a version) at the manifest d, whose bytes are b.
//
// A registry pushes the manifest again under the tag (PushReference) rather
// than tagging it (Tag): oras's Tag first reads the manifest back by digest,
// and ghcr answered that read with 404 for an index it had just accepted
// (#24; three releases on 2026-12-22, each fine on a re-run). A not-found
// answer is still retried, after tagWait, in case the push lags too.
func tag(ctx context.Context, dst source.Target, d ocispec.Descriptor, b []byte, ref string) error {
	for i := 0; ; i++ {
		var err error
		if rp, ok := dst.(registry.ReferencePusher); ok {
			err = rp.PushReference(ctx, d, bytes.NewReader(b), ref)
		} else {
			err = dst.Tag(ctx, d, ref)
		}
		if err == nil {
			return nil
		}
		if !notFound(err) || i == len(tagWait) {
			return fmt.Errorf("tagging %s: %s: %w", ref, d.Digest, err)
		}
		t := time.NewTimer(tagWait[i])
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("tagging %s: %w", ref, ctx.Err())
		case <-t.C:
		}
	}
}

// notFound reports a registry's 404, which oras returns as errdef.ErrNotFound
// from a read and as an error response from a write.
func notFound(err error) bool {
	var resp *errcode.ErrorResponse
	return errors.Is(err, errdef.ErrNotFound) || errors.As(err, &resp) && resp.StatusCode == http.StatusNotFound
}

func push(ctx context.Context, dst source.Target, mediaType string, b []byte) (ocispec.Descriptor, error) {
	d := content.NewDescriptorFromBytes(mediaType, b)
	if err := dst.Push(ctx, d, bytes.NewReader(b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return ocispec.Descriptor{}, fmt.Errorf("pushing %s: %w", mediaType, err)
	}
	return d, nil
}

// Index is what a lock records for one version: the index digest, and each
// platform's manifest digest.
type Index struct {
	Platforms map[string]digest.Digest
	Digest    digest.Digest
}

// Inspect resolves ref (a version tag or an index digest) and reads its index.
// The index is fetched and verified against the digest the source reports.
func Inspect(ctx context.Context, src source.Source, ref string) (Index, error) {
	d, err := source.Resolve(ctx, src, ref)
	if err != nil {
		return Index{}, err
	}
	if d.MediaType != ocispec.MediaTypeImageIndex {
		return Index{}, fmt.Errorf("%w: %s is %s, not an image index", ErrNotPlugin, ref, d.MediaType)
	}
	if d.Size > maxManifestSize {
		return Index{}, fmt.Errorf("%w: index of %d bytes", ErrNotPlugin, d.Size)
	}
	b, err := content.FetchAll(ctx, src, d)
	if err != nil {
		return Index{}, err
	}
	var idx ocispec.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return Index{}, fmt.Errorf("%w: %w", ErrNotPlugin, err)
	}
	out := Index{Digest: digest.Digest(d.Digest), Platforms: map[string]digest.Digest{}}
	for _, m := range idx.Manifests {
		if m.Platform == nil || m.MediaType != ocispec.MediaTypeImageManifest {
			continue
		}
		dd, err := digest.Parse(string(m.Digest))
		if err != nil {
			return Index{}, err
		}
		out.Platforms[Platform{OS: m.Platform.OS, Architecture: m.Platform.Architecture}.String()] = dd
	}
	if len(out.Platforms) == 0 {
		return Index{}, fmt.Errorf("%w: %s has no platform manifests", ErrNotPlugin, ref)
	}
	return out, nil
}

// Installed is a plugin binary ready to run.
type Installed struct {
	// Path is the binary in the cache's content store; Digest is its digest.
	Digest digest.Digest
	Path   string
	Config Config
}

// Install makes the binary of the manifest with digest m runnable from the
// cache, fetching from src whatever the cache lacks. src may be nil: then
// everything must already be cached, which is the offline path. The manifest
// must be a plugin manifest for want.
func Install(ctx context.Context, src source.Source, c cache.Cache, m digest.Digest, want Platform) (Installed, error) {
	mb, err := blob(ctx, src, c, m, nil, maxManifestSize)
	if err != nil {
		return Installed{}, fmt.Errorf("manifest %s: %w", m, err)
	}
	var man ocispec.Manifest
	if err = json.Unmarshal(mb, &man); err != nil {
		return Installed{}, fmt.Errorf("%w: manifest %s: %w", ErrNotPlugin, m, err)
	}
	if man.Config.MediaType != ConfigMediaType {
		return Installed{}, fmt.Errorf("%w: config media type %q", ErrNotPlugin, man.Config.MediaType)
	}
	if len(man.Layers) != 1 || man.Layers[0].MediaType != LayerMediaType {
		return Installed{}, fmt.Errorf("%w: want one %s layer", ErrNotPlugin, LayerMediaType)
	}
	cb, err := blob(ctx, src, c, digest.Digest(man.Config.Digest), &man.Config, maxConfigSize)
	if err != nil {
		return Installed{}, fmt.Errorf("config: %w", err)
	}
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(cb))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		return Installed{}, fmt.Errorf("%w: config: %w", ErrNotPlugin, err)
	}
	if cfg.Platform != want {
		return Installed{}, fmt.Errorf("%w: manifest %s is for %s, want %s", ErrPlatform, m, cfg.Platform, want)
	}
	layer := man.Layers[0]
	path, err := store(ctx, src, c, digest.Digest(layer.Digest), &layer)
	if err != nil {
		return Installed{}, fmt.Errorf("binary: %w", err)
	}
	return Installed{Path: path, Digest: digest.Digest(layer.Digest), Config: cfg}, nil
}

// blob returns d's bytes, from the cache or else from src (storing them).
func blob(
	ctx context.Context,
	src source.Source,
	c cache.Cache,
	d digest.Digest,
	desc *ocispec.Descriptor,
	limit int64,
) ([]byte, error) {
	p, err := store(ctx, src, c, d, desc)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p) //nolint:gosec // a path under the cache
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", d, limit)
	}
	return b, nil
}

// store makes sure d is in the cache and returns its path. desc, when known,
// gives the size to fetch; a manifest is resolved by its digest instead.
func store(
	ctx context.Context,
	src source.Source,
	c cache.Cache,
	d digest.Digest,
	desc *ocispec.Descriptor,
) (string, error) {
	if _, err := digest.Parse(string(d)); err != nil {
		return "", err
	}
	if p, err := c.Get(d); err == nil {
		return p, nil
	} else if !errors.Is(err, cache.ErrNotFound) {
		return "", err
	}
	if src == nil {
		return "", fmt.Errorf("%w: %s", ErrOffline, d)
	}
	var fd ocispec.Descriptor
	if desc != nil {
		fd = *desc
	} else {
		var err error
		if fd, err = source.Resolve(ctx, src, string(d)); err != nil {
			return "", err
		}
	}
	if fd.Digest != ocidigest.Digest(d) {
		return "", &digest.MismatchError{Want: d, Got: digest.Digest(fd.Digest)}
	}
	rc, err := src.Fetch(ctx, fd)
	if err != nil {
		return "", err
	}
	defer rc.Close() //nolint:errcheck // read-only
	return c.Put(d, io.LimitReader(rc, fd.Size))
}

// ParsePlatform reads "<os>/<architecture>". Plugins are built for macOS and
// Linux only.
func ParsePlatform(s string) (Platform, error) {
	osName, arch, ok := strings.Cut(s, "/")
	if !ok || arch == "" || strings.Contains(arch, "/") {
		return Platform{}, fmt.Errorf("platform %q: want <os>/<architecture>", s)
	}
	if osName != "darwin" && osName != "linux" {
		return Platform{}, fmt.Errorf("platform %q: plugins are built for darwin and linux", s)
	}
	return Platform{OS: osName, Architecture: arch}, nil
}
