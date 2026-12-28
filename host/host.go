// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package host is what a host (chaos-lab, kind-compose) embeds to get its
// plugins: one call, Plugin, returns the binary to run for a short address,
// from a dev override, or from the lock (pinning it first unless frozen).
//
// The host keeps its own config format and passes this package the parts it
// needs: what it requires, whom it trusts, its mirrors and dev overrides.
package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/family"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/resolve"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/trustroot"
	"github.com/blairham/plugin-registry/version"
)

// GitHubActionsIssuer is the OIDC issuer of GitHub Actions release workflows.
const GitHubActionsIssuer = "https://token.actions.githubusercontent.com"

var (
	// ErrNotRequired reports a plugin the config neither requires nor overrides.
	// A host falls back to finding it on PATH, as it did before the registry.
	ErrNotRequired = errors.New("plugin not required")
	// ErrIncompatible reports a plugin this host cannot run.
	ErrIncompatible = errors.New("incompatible plugin")
)

// Trust is one keyless trust policy, as a host config spells it.
type Trust struct {
	Namespace string `yaml:"namespace"`
	Issuer    string `yaml:"issuer"`
	Identity  string `yaml:"identity"`
	// FragmentIdentity is matched instead of Identity for a fragment; empty
	// means Identity.
	FragmentIdentity string `yaml:"fragmentIdentity,omitempty"`
}

// DefaultTrust trusts the namespace's own repositories, run on a release tag:
// their plugin publishing workflow (publish-plugin.yml) for a plugin, and that
// or their fragment publishing workflow (publish-fragment.yml) for a fragment.
// The tag a version must be signed from is checked as well
// (signature.SignedFrom: the repository's v<version>, or a tag naming the
// plugin and the version, such as a module's plugins/<name>/v<version>), so
// the identities end at "refs/tags/".
func DefaultTrust(namespace string) Trust {
	repo := `^https://github\.com/` + namespace + `/[^/]+/\.github/workflows/`
	return Trust{
		Namespace:        namespace,
		Issuer:           GitHubActionsIssuer,
		Identity:         repo + `publish-plugin\.yml@refs/tags/`,
		FragmentIdentity: repo + `publish-(plugin|fragment)\.yml@refs/tags/`,
	}
}

// Host is one host's view of its plugins.
//
// The fields are in the order the fieldalignment linter wants; its fixer drops
// doc comments when it reorders, so keep new fields in that order.
type Host struct {
	// Stderr receives notices: dev overrides, new pins, an unreachable index.
	// Default os.Stderr.
	Stderr io.Writer
	// Requires maps an address (short or full) to a version constraint.
	Requires map[string]string
	// Mirrors maps "<registry>/<namespace>" to the location to read it from:
	// another registry host, "http://host:port" for a plain-HTTP local
	// registry, or "oci-layout:///abs/dir".
	Mirrors map[string]string
	// DevOverrides maps an address to a binary or a Go module directory.
	DevOverrides map[string]string
	// Protocols maps a plugin kind of this host's own (an older address,
	// <host>/<kind>/<name>) to the protocol version the host speaks. The host
	// accepts that version and the one before it. A family registered for
	// the same type (<host>/<kind>) takes its place.
	Protocols map[string]int
	// Families are the protocol families the host speaks. A plugin of
	// another type, or of a family the host does not list, is refused.
	Families []family.Family
	// Frozen refuses to change the lock. Default: true when CI is set.
	Frozen *bool
	// Version is the host's own version; anything not X.Y.Z is a dev build.
	Version string
	// Namespace completes short addresses. Default "blairham".
	Namespace string
	// LockPath is the project's lock file.
	LockPath string
	// Cache is the plugin cache. Default: cache.DefaultDir().
	Cache cache.Cache
	// Name is the host's name as it appears in addresses: "chaos-lab".
	Name string
	// devFiles are the dev files LoadDev read, passed on by PluginEnv.
	devFiles []devFile
	// Trust lists keyless trust policies for plugins.
	// Default: DefaultTrust(Namespace).
	Trust []Trust
	// IndexTrust lists keyless trust policies for the plugin index.
	// Default: IndexTrust(namespace) for each namespace.
	IndexTrust []Trust
	// DevKeys are public keys trusted for plugins and indexes read from local
	// layouts, never from a registry.
	DevKeys []signature.Key
	// Platforms the lock must cover besides this machine's.
	Platforms []string
	// InUse returns the blobs the host's own records still run, whatever the
	// lock now pins: a binary a project recorded and will run again (say, to
	// tear down what it set up). Prune keeps them, and refuses to prune when
	// it errs. Optional.
	InUse func() ([]digest.Digest, error)
}

// Platform is this machine's platform.
func Platform() artifact.Platform {
	return artifact.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}
}

func (h *Host) stderr() io.Writer {
	if h.Stderr == nil {
		return os.Stderr
	}
	return h.Stderr
}

// notice writes one line for the user. A failed write to stderr has nowhere
// better to be reported, so it is dropped.
func (h *Host) notice(format string, args ...any) {
	_, _ = fmt.Fprintf(h.stderr(), format, args...) //nolint:errcheck // see above
}

func (h *Host) namespace() string {
	if h.Namespace == "" {
		return "blairham"
	}
	return h.Namespace
}

// IsFrozen reports whether this run may change the lock.
func (h *Host) IsFrozen() bool {
	if h.Frozen != nil {
		return *h.Frozen
	}
	return os.Getenv("CI") != ""
}

// Parse completes a short address with this host's defaults, telling a short
// address from a namespace-qualified one by the types of its families.
func (h *Host) Parse(s string) (address.Address, error) {
	fams, err := h.FamilySet()
	if err != nil {
		return address.Address{}, err
	}
	return address.Parse(s, address.Defaults{Namespace: h.namespace(), Types: fams.Types()})
}

// FamilySet is the host's families, registered: an error names an invalid
// one, or two that collide.
func (h *Host) FamilySet() (*family.Set, error) {
	s, err := family.NewSet(h.Families...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", h.Name, err)
	}
	return s, nil
}

// speaks checks that a is a plugin this host can run at all: one of its own
// kinds, or of a type one of its families is published under. It reads only
// the address; compatible checks what the plugin declares.
func (h *Host) speaks(a address.Address) error {
	fams, err := h.FamilySet()
	if err != nil {
		return err
	}
	if _, ok := fams.ForType(a.Type()); ok || a.Host == h.Name {
		return nil
	}
	return fmt.Errorf("%w: %s is a %s plugin; %s speaks %s",
		ErrIncompatible, a, a.Type(), h.Name, h.spoken(fams))
}

// spoken lists the types the host runs, for an error.
func (h *Host) spoken(fams *family.Set) string {
	types := fams.Types()
	for _, k := range slices.Sorted(maps.Keys(h.Protocols)) {
		if t := h.Name + "/" + k; !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	if len(types) == 0 {
		return "no plugin types"
	}
	return strings.Join(types, ", ")
}

func (h *Host) requirements() ([]resolve.Requirement, error) {
	keys := make([]string, 0, len(h.Requires))
	for k := range h.Requires {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]resolve.Requirement, 0, len(keys))
	for _, k := range keys {
		a, err := h.Parse(k)
		if err != nil {
			return nil, err
		}
		if serr := h.speaks(a); serr != nil {
			return nil, serr
		}
		c, err := version.ParseConstraint(h.Requires[k])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out = append(out, resolve.Requirement{Address: a, Constraint: c})
	}
	return out, nil
}

// Resolver returns the resolver this host's settings describe.
func (h *Host) Resolver() (*resolve.Resolver, error) {
	c, err := h.cache()
	if err != nil {
		return nil, err
	}
	tr, err := h.trustedRoot()
	if err != nil {
		return nil, err
	}
	trust := h.Trust
	if len(trust) == 0 {
		trust = []Trust{DefaultTrust(h.namespace())}
	}
	v := &signature.Verifier{Root: tr}
	for _, t := range trust {
		v.Policies = append(v.Policies, signature.Policy(t))
	}
	return &resolve.Resolver{Open: h.open, Verifier: &devKeyVerifier{Verifier: v, keys: h.DevKeys, h: h}, Cache: c}, nil
}

// location is where a's repository is read from, after mirrors.
func (h *Host) location(a address.Address) string {
	if m, ok := h.Mirrors[a.Registry+"/"+a.Namespace]; ok {
		return m
	}
	return a.Registry
}

// open reads a's repository. A mirror written "http://host:port" is a plain
// HTTP registry, for a local one; anything else is HTTPS or a layout.
func (h *Host) open(ctx context.Context, a address.Address) (source.Source, error) {
	loc := h.location(a)
	o := source.Options{Token: os.Getenv("GITHUB_TOKEN")}
	return source.Open(ctx, loc, a.Repository(), o)
}

// devKeyVerifier adds the dev keys to the verifier, but only for addresses
// whose mirror is a local layout: a dev key never vouches for anything read
// from a registry.
type devKeyVerifier struct {
	*signature.Verifier
	h    *Host
	keys []signature.Key
}

func (d *devKeyVerifier) Verify(
	ctx context.Context,
	src source.Source,
	a address.Address,
	v version.Version,
	idx digest.Digest,
) (lock.Signer, error) {
	sv := *d.Verifier
	if strings.HasPrefix(d.h.location(a), source.LayoutScheme) {
		sv.Keys = d.keys
	}
	return sv.Verify(ctx, src, a, v, idx)
}

// Lock reads the project's lock, covering this machine's platform and any the
// host config adds.
func (h *Host) Lock() (*lock.Lock, error) {
	l, _, err := lock.Read(h.LockPath)
	if err != nil {
		return nil, err
	}
	l.AddPlatform(Platform().String())
	for _, p := range h.Platforms {
		l.AddPlatform(p)
	}
	return l, nil
}

// Ensure pins whatever the config requires that the lock lacks, and writes the
// lock if anything changed. In frozen mode it changes nothing and fails if
// anything is missing.
func (h *Host) Ensure(ctx context.Context) ([]resolve.Change, error) {
	return h.change(ctx, func(r *resolve.Resolver, l *lock.Lock, reqs []resolve.Requirement) ([]resolve.Change, error) {
		return r.Ensure(ctx, l, reqs, h.IsFrozen())
	})
}

// Update moves pins within their constraints (only the named addresses, when
// any are given) and writes the lock.
func (h *Host) Update(ctx context.Context, only ...string) ([]resolve.Change, error) {
	if h.IsFrozen() {
		return nil, fmt.Errorf("%w: update changes the lock", lock.ErrFrozen)
	}
	full := make([]string, 0, len(only))
	for _, s := range only {
		a, err := h.Parse(s)
		if err != nil {
			return nil, err
		}
		full = append(full, a.String())
	}
	return h.change(ctx, func(r *resolve.Resolver, l *lock.Lock, reqs []resolve.Requirement) ([]resolve.Change, error) {
		return r.Update(ctx, l, reqs, full)
	})
}

func (h *Host) change(
	ctx context.Context,
	fn func(*resolve.Resolver, *lock.Lock, []resolve.Requirement) ([]resolve.Change, error),
) ([]resolve.Change, error) {
	reqs, err := h.requirements()
	if err != nil {
		return nil, err
	}
	r, err := h.Resolver()
	if err != nil {
		return nil, err
	}
	r.Advisor = &lazyAdvisor{ctx: ctx, h: h, docs: map[string]*index.Document{}}
	var changes []resolve.Change
	err = lock.Update(ctx, h.LockPath, func(l *lock.Lock) error {
		l.AddPlatform(Platform().String())
		for _, p := range h.Platforms {
			l.AddPlatform(p)
		}
		var ferr error
		changes, ferr = fn(r, l, reqs)
		return ferr
	})
	if err != nil {
		return nil, err
	}
	if rerr := h.recordLock(ctx); rerr != nil {
		h.notice("%s: could not record %s for cache prune: %v\n", h.Name, h.LockPath, rerr)
	}
	return changes, nil
}

// Plugin returns the binary to run for the plugin at addr (short or full).
//
//   - A dev override wins, announced on stderr.
//   - Otherwise the plugin must be required; it is pinned first if the lock
//     lacks it (unless frozen), then installed from the cache.
//   - A plugin neither required nor overridden is ErrNotRequired.
func (h *Host) Plugin(ctx context.Context, addr string) (string, error) {
	a, err := h.Parse(addr)
	if err != nil {
		return "", err
	}
	if p, ok, derr := h.devOverride(ctx, a); ok || derr != nil {
		return p, derr
	}
	if !h.required(a) {
		return "", fmt.Errorf("%w: %s", ErrNotRequired, a)
	}
	changes, err := h.Ensure(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range changes {
		h.notice("%s: locked %s\n", h.Name, c)
	}
	l, err := h.Lock()
	if err != nil {
		return "", err
	}
	r, err := h.Resolver()
	if err != nil {
		return "", err
	}
	got, err := r.Install(ctx, l, a, Platform())
	if err != nil {
		return "", err
	}
	if err := h.compatible(a, got.Config); err != nil {
		return "", err
	}
	return h.link(a, l.Plugins[a.String()].Version, got)
}

func (h *Host) required(a address.Address) bool {
	for k := range h.Requires {
		if b, err := h.Parse(k); err == nil && b == a {
			return true
		}
	}
	return false
}

// compatible checks the plugin's config against this host.
func (h *Host) compatible(a address.Address, c artifact.Config) error {
	if c.Host != a.Host || c.Kind != a.Kind || c.Name != a.Name {
		return fmt.Errorf("%w: %s is a %s %s %q, not what %s asked for", ErrIncompatible, a, c.Host, c.Kind, c.Name, a)
	}
	if err := h.speaks(a); err != nil {
		return err
	}
	if err := h.speaksProtocol(a, c); err != nil {
		return err
	}
	if c.MinHostVersion != "" && !isDevBuild(h.Version) {
		least, err := version.Parse(c.MinHostVersion)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrIncompatible, a, err)
		}
		have, err := version.Parse(strings.TrimPrefix(h.Version, "v"))
		if err == nil && have.Compare(least) < 0 {
			return fmt.Errorf("%w: %s needs %s %s or newer; this is %s: upgrade %s",
				ErrIncompatible, a, h.Name, least, h.Version, h.Name)
		}
	}
	return nil
}

// speaksProtocol checks the family and protocol the plugin declares against
// the family this host registered for its type, or, for one of the host's own
// kinds with no family, against Protocols.
func (h *Host) speaksProtocol(a address.Address, c artifact.Config) error {
	fams, err := h.FamilySet()
	if err != nil {
		return err
	}
	f, ok := fams.ForType(a.Type())
	if !ok {
		if c.Family != "" {
			return fmt.Errorf("%w: %w", ErrIncompatible, fams.Check(h.Name, a.String(), c.Family, c.Protocol))
		}
		if want, ok := h.Protocols[c.Kind]; ok && c.Protocol != want && c.Protocol != want-1 {
			return fmt.Errorf("%w: %s speaks protocol %d; %s %s speaks %d and accepts %d",
				ErrIncompatible, a, c.Protocol, h.Name, h.Version, want, want-1)
		}
		return nil
	}
	name := c.Family
	if name == "" {
		name = f.Name // an older plugin of a type the family took over
	}
	if name != f.Name {
		return fmt.Errorf("%w: %w", ErrIncompatible, &family.MismatchError{
			Host: h.Name, Plugin: a.String(), Family: name, Protocol: c.Protocol, HostFamilies: fams.Names(),
		})
	}
	if err := fams.Check(h.Name, a.String(), name, c.Protocol); err != nil {
		return fmt.Errorf("%w: %w", ErrIncompatible, err)
	}
	return nil
}

// isDevBuild reports a version that is not a release: never blocked by a
// plugin's minimum host version.
func isDevBuild(v string) bool {
	_, err := version.Parse(strings.TrimPrefix(v, "v"))
	return err != nil
}

// trustedRoot is the Sigstore trusted root keyless signatures chain to.
func (h *Host) trustedRoot() (*root.TrustedRoot, error) { return trustroot.Default() }

// InstallAll fetches every plugin the lock pins for this machine into the
// cache, checking each against this host, and returns how many there are.
func (h *Host) InstallAll(ctx context.Context) (int, error) {
	l, err := h.Lock()
	if err != nil {
		return 0, err
	}
	r, err := h.Resolver()
	if err != nil {
		return 0, err
	}
	for _, k := range slices.Sorted(maps.Keys(l.Plugins)) {
		a, perr := address.Parse(k, address.Defaults{})
		if perr != nil {
			return 0, perr
		}
		got, ierr := r.Install(ctx, l, a, Platform())
		if ierr != nil {
			return 0, fmt.Errorf("%s: %w", k, ierr)
		}
		if cerr := h.compatible(a, got.Config); cerr != nil {
			return 0, cerr
		}
		if _, lerr := h.link(a, l.Plugins[k].Version, got); lerr != nil {
			return 0, fmt.Errorf("%s: %w", k, lerr)
		}
	}
	return len(l.Plugins), nil
}

// link makes an installed plugin runnable at its readable path in the plugin
// directory, <namespace>/<type>/<name>/<version>/<name>-<kind>, so a process
// list or an error names the plugin rather than its digest. The type is
// hyphenated (cluster-provider, chaos-lab-provider) and whole: the directory
// is shared by every host, and two types that end in the same kind must not
// share a path.
func (h *Host) link(a address.Address, ver string, got artifact.Installed) (string, error) {
	c, err := h.cache()
	if err != nil {
		return "", err
	}
	typ := strings.ReplaceAll(a.Type(), "/", "-")
	return c.Link(got.Digest, filepath.Join(a.Namespace, typ, a.Name, ver, a.Name+"-"+a.Kind))
}
