// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package hostcmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/cli"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/hostcmd"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
)

const short = "chaos-lab/provider/kind-compose"

type env struct {
	cmds     map[string]cli.CommandFactory
	opts     hostcmd.Options
	out, err *bytes.Buffer
	registry string
	lockPath string
	pub      []byte
	priv     []byte
}

func setup(t *testing.T) *env {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CHAOS_LAB_DEV_OVERRIDES", "")
	t.Setenv("PLUGIN_REGISTRY_DEV_OVERRIDES", "")
	t.Setenv("CI", "")
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		out: &bytes.Buffer{}, err: &bytes.Buffer{},
		registry: t.TempDir(), lockPath: filepath.Join(t.TempDir(), "chaos-lab.lock"),
		pub: pub, priv: priv,
	}
	cacheDir := t.TempDir()
	e.opts = hostcmd.Options{
		Name:  "chaos-lab",
		Group: "providers",
		UI:    &cli.BasicUi{Writer: e.out, ErrorWriter: e.err},
		Out:   e.out,
		Host: func() (*host.Host, error) {
			h := &host.Host{
				Name: "chaos-lab", Version: "0.9.0", Namespace: "acme",
				Requires:  map[string]string{short: "^0.7"},
				Mirrors:   map[string]string{"ghcr.io/acme": source.LayoutScheme + e.registry},
				DevKeys:   []signature.Key{{Namespace: "acme", PEM: e.pub}},
				LockPath:  e.lockPath,
				Cache:     cache.Cache{Dir: cacheDir},
				Stderr:    e.err,
				Protocols: map[string]int{"provider": 1},
			}
			return h, h.LoadDev()
		},
	}
	e.cmds = hostcmd.Commands(e.opts)
	return e
}

func (e *env) publish(t *testing.T, v string) {
	t.Helper()
	a, _ := address.Parse(short, address.Defaults{Namespace: "acme"})
	dst, err := source.Open(t.Context(), source.LayoutScheme+e.registry, a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := artifact.Publish(t.Context(), dst,
		artifact.Config{Host: "chaos-lab", Kind: "provider", Name: "kind-compose", Version: v, Protocol: 1},
		[]artifact.Binary{{Platform: host.Platform(), Data: []byte("binary " + v)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := signature.LoadKeypair(e.priv)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := content.FetchAll(t.Context(), dst, d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := signature.SignBundle(t.Context(), kp, idx)
	if err != nil {
		t.Fatal(err)
	}
	if err = signature.Attach(t.Context(), dst, d, b); err != nil {
		t.Fatal(err)
	}
}

// run runs one command and returns its exit code; output accumulates.
func (e *env) run(t *testing.T, name string, args ...string) int {
	t.Helper()
	f, ok := e.cmds[name]
	if !ok {
		t.Fatalf("no command %q", name)
	}
	c, err := f()
	if err != nil {
		t.Fatal(err)
	}
	return c.Run(args)
}

func (e *env) expect(t *testing.T, code int, name string, args ...string) string {
	t.Helper()
	e.out.Reset()
	e.err.Reset()
	if got := e.run(t, name, args...); got != code {
		t.Fatalf("%s %v exited %d; want %d\nstdout: %s\nstderr: %s", name, args, got, code, e.out, e.err)
	}
	return e.out.String() + e.err.String()
}

const kafka = "chaos-lab/fragment/kafka"

// publishFragment puts a dev-key-signed kafka fragment beside the plugin,
// needing the plugin at plugins when that is set.
func (e *env) publishFragment(t *testing.T, v, plugins string) {
	t.Helper()
	a, _ := address.Parse(kafka, address.Defaults{Namespace: "acme"})
	dst, err := source.Open(t.Context(), source.LayoutScheme+e.registry, a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := artifact.FragmentConfig{Name: "kafka", Version: v, Schema: artifact.FragmentSchema}
	if plugins != "" {
		cfg.Requires.Plugins = map[string]string{short: plugins}
	}
	d, err := artifact.PublishFragment(t.Context(), dst, cfg, []byte("kafka "+v), nil)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := signature.LoadKeypair(e.priv)
	if err != nil {
		t.Fatal(err)
	}
	m, err := content.FetchAll(t.Context(), dst, d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := signature.SignBundle(t.Context(), kp, m)
	if err != nil {
		t.Fatal(err)
	}
	if err = signature.Attach(t.Context(), dst, d, b); err != nil {
		t.Fatal(err)
	}
}

// withFragments rebuilds the commands with a host that uses kafka at c.
func (e *env) withFragments(c string) {
	e.opts.Fragments = func() ([]host.FragmentUse, error) {
		return []host.FragmentUse{{Name: "events", From: kafka, Version: c}}, nil
	}
	e.cmds = hostcmd.Commands(e.opts)
}

func TestInitAndUpdatePinFragments(t *testing.T) {
	e := setup(t)
	e.publish(t, "0.7.0")
	e.publishFragment(t, "2.0.0", "^0.7")
	e.withFragments("^2")

	if out := e.expect(t, 1, "init", "-locked"); !strings.Contains(out, "frozen") {
		t.Fatalf("init -locked with no lock: %s", out)
	}
	out := e.expect(t, 0, "init")
	if !strings.Contains(out, "ghcr.io/acme/"+kafka) || !strings.Contains(out, "2.0.0") {
		t.Fatalf("init did not pin the fragment: %s", out)
	}
	if out = e.expect(t, 0, "init", "-locked"); strings.Contains(out, "Wrote") {
		t.Fatalf("init -locked with a full lock changed it: %s", out)
	}

	// Naming a fragment moves only the fragment; naming nothing moves both.
	e.publish(t, "0.7.1")
	e.publishFragment(t, "2.1.0", "^0.7")
	out = e.expect(t, 0, "update", kafka)
	if !strings.Contains(out, "2.0.0 -> 2.1.0") || strings.Contains(out, "0.7.1") {
		t.Fatalf("update %s: %s", kafka, out)
	}
	if out = e.expect(t, 0, "update"); !strings.Contains(out, "0.7.0 -> 0.7.1") {
		t.Fatalf("update: %s", out)
	}
	if out = e.expect(t, 0, "update"); !strings.Contains(out, "Nothing to change") {
		t.Fatalf("update with nothing new: %s", out)
	}
}

func TestInitNamesAPluginAFragmentNeeds(t *testing.T) {
	e := setup(t)
	e.publish(t, "0.7.0")
	e.publishFragment(t, "2.0.0", "^0.8") // the project requires ^0.7
	e.withFragments("^2")
	if out := e.expect(t, 1, "init"); !strings.Contains(out, "0.7.0") || !strings.Contains(out, "^0.8") {
		t.Fatalf("init with a fragment the pinned plugin cannot serve: %s", out)
	}
}

func TestTheCommandsTogether(t *testing.T) {
	e := setup(t)
	e.publish(t, "0.7.0")

	if out := e.expect(t, 1, "init", "-locked"); !strings.Contains(out, "frozen") {
		t.Fatalf("init -locked with no lock: %s", out)
	}
	if out := e.expect(t, 0, "init"); !strings.Contains(out, "0.7.0") || !strings.Contains(out, "1 plugin(s) ready") {
		t.Fatalf("init: %s", out)
	}
	if out := e.expect(t, 0, "init", "-locked"); !strings.Contains(out, "1 plugin(s) ready") {
		t.Fatalf("init -locked with a lock: %s", out)
	}
	out := e.expect(t, 0, "providers list")
	if !strings.Contains(out, "ghcr.io/acme/"+short) || !strings.Contains(out, "^0.7") || !strings.Contains(out, "yes") {
		t.Fatalf("list: %s", out)
	}
	p := strings.TrimSpace(e.expect(t, 0, "providers path", short))
	if b, _ := os.ReadFile(p); string(b) != "binary 0.7.0" {
		t.Fatalf("path %q holds %q", p, b)
	}

	e.publish(t, "0.7.1")
	if out = e.expect(t, 0, "update"); !strings.Contains(out, "0.7.0 -> 0.7.1") {
		t.Fatalf("update: %s", out)
	}
	if out = e.expect(t, 0, "update"); !strings.Contains(out, "Nothing to change") {
		t.Fatalf("update with nothing new: %s", out)
	}

	mirror := t.TempDir()
	if out = e.expect(t, 0, "providers mirror", mirror); !strings.Contains(out, "Mirrored 1 plugin(s)") {
		t.Fatalf("mirror: %s", out)
	}
	if out = e.expect(t, 0, "cache prune"); !strings.Contains(out, "Removed 3 cached blob(s)") {
		t.Fatalf("prune after moving off 0.7.0 (its manifest, config and binary): %s", out)
	}

	// Developer mode, through the commands.
	bin := filepath.Join(t.TempDir(), "kind-compose-provider")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	e.expect(t, 0, "dev link", short, bin)
	if out = e.expect(t, 0, "dev list"); !strings.Contains(out, bin) {
		t.Fatalf("dev list: %s", out)
	}
	if got := strings.TrimSpace(e.out.String()); !strings.Contains(got, bin) {
		t.Fatalf("dev list output %q", got)
	}
	out = e.expect(t, 0, "providers path", short)
	if !strings.Contains(out, "DEV OVERRIDE") || !strings.HasPrefix(e.out.String(), bin) {
		t.Fatalf("path with an override: %s", out)
	}
	// The link went in the file every host reads; -host-only puts one in
	// chaos-lab's own, and unlink takes it out of both.
	for name, args := range map[string][]string{
		devconfig.Shared: nil,
		"chaos-lab":      {"-host-only", short, bin},
	} {
		if args != nil {
			e.expect(t, 0, "dev link", args...)
		}
		p, err := devconfig.Path(name)
		if err != nil {
			t.Fatal(err)
		}
		if d, err := devconfig.Load(p); err != nil || len(d.Overrides) != 1 {
			t.Fatalf("%s's dev file after dev link: %+v, %v", name, d, err)
		}
	}
	e.expect(t, 0, "dev unlink", short)
	e.expect(t, 1, "dev unlink", short)

	pubPath := filepath.Join(t.TempDir(), "dev.pub.pem")
	if err := os.WriteFile(pubPath, e.pub, 0o600); err != nil {
		t.Fatal(err)
	}
	if out = e.expect(t, 0, "dev trust", "acme", pubPath); !strings.Contains(out, "Trusting") {
		t.Fatalf("dev trust: %s", out)
	}

	// Usage errors exit 1 with the help.
	if out = e.expect(t, 1, "providers path"); !strings.Contains(out, "Usage: chaos-lab providers path") {
		t.Fatalf("usage: %s", out)
	}
}
