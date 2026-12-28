// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package hostcmd is the command set every host shares, as hashicorp/cli
// commands: init, update, the plugin group (list, search, path, mirror),
// cache prune, and dev (link, unlink, list, trust). A host merges Commands
// into its own command map.
package hostcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/hashicorp/cli"
	flags "github.com/jessevdk/go-flags"

	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/resolve"
)

// Options wires the commands to one host.
type Options struct {
	// UI reports errors and results.
	UI cli.Ui
	// Out receives tables.
	Out io.Writer
	// Host builds the host from its config, for the project in the current
	// directory. It is called once per command run.
	Host func() (*host.Host, error)
	// Name is the host's command name: "chaos-lab".
	Name string
	// Group names the plugin subcommands: "providers" gives "providers list".
	Group string
	// Fragments, when set, returns the fragments the project uses directly.
	// init then pins them (transitively) after its plugins, and update moves
	// their pins too. A host with no fragments leaves it nil.
	//
	// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the
	// plugin blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
	Fragments func() ([]host.FragmentUse, error) //nolint:staticcheck // deprecated with it
}

// Commands returns the shared commands, keyed as hashicorp/cli expects.
func Commands(o Options) map[string]cli.CommandFactory {
	g := o.Group
	if g == "" {
		g = "plugins"
	}
	cmd := func(name, synopsis, help string, run func(*command, []string) int) cli.CommandFactory {
		return func() (cli.Command, error) {
			return &command{o: o, name: name, synopsis: synopsis, help: help, run: run}, nil
		}
	}
	return map[string]cli.CommandFactory{
		"init": cmd("init", "Pin, verify and fetch every required plugin", `Usage: {{host}} init [-locked]

  Resolves every required plugin the lock does not pin yet, verifies its
  signature, fetches it for this machine, and writes the lock. Then names
  any pinned version that has since been yanked.

  -locked
    Change nothing: fail if the lock does not already answer every
    requirement. The default when CI is set.
`, runInit),
		"update": cmd("update", "Move pins to the newest versions their constraints allow",
			`Usage: {{host}} update [<address>...]

  Moves each pin (or only the named ones) to the newest version its
  constraint allows, verifies it, and writes the lock. A version whose tag
  now names different content is refused, not followed.
`, runUpdate),
		g + " list": cmd(g+" list", "Show required, locked, cached and overridden plugins",
			"Usage: {{host}} "+g+" list\n", runList),
		g + " search": cmd(g+" search", "Search the plugin index",
			"Usage: {{host}} "+g+" search [-namespace=<ns>] <text>\n", runSearch),
		g + " path": cmd(g+" path", "Print the binary a plugin runs from",
			"Usage: {{host}} "+g+" path <address>\n\n  Installs the pinned version first if the cache lacks it.\n", runPath),
		g + " mirror": cmd(g+" mirror", "Copy everything the lock pins to a directory",
			`Usage: {{host}} `+g+` mirror <dir>

  Writes every pinned version, for every platform the lock covers, with
  its signatures and the plugin index, to an OCI layout at <dir>. Point a
  mirror at oci-layout://<dir> to resolve from it with no network.
`, runMirror),
		"cache prune": cmd("cache prune", "Remove cached plugins no lock on this machine pins",
			"Usage: {{host}} cache prune\n", runPrune),
		"dev link": cmd("dev link", "Run a local build in place of a plugin",
			`Usage: {{host}} dev link [-host-only] <address> <path>

  <path> is a binary, or a Go module directory that is built when its
  sources change. The lock is never touched; a frozen run (CI) refuses
  to start with an override set.

  The override goes in the dev file every host reads, so every CLI that
  runs the plugin runs this build. With -host-only it goes in {{host}}'s
  own, which wins over the shared one.
`, runDevLink),
		"dev unlink": cmd("dev unlink", "Stop overriding a plugin", "Usage: {{host}} dev unlink <address>\n", runDevUnlink),
		"dev list":   cmd("dev list", "List dev overrides and trusted dev keys", "Usage: {{host}} dev list\n", runDevList),
		"dev trust": cmd("dev trust", "Trust a dev signing key for local layouts",
			`Usage: {{host}} dev trust [-host-only] <namespace> <public-key.pem>

  Trusts signatures made with this key on plugins and indexes read from a
  local OCI layout, never from a registry. plugin-registry dev keygen
  makes the key. Every host trusts it, or with -host-only {{host}} alone.
`, runDevTrust),
	}
}

type command struct {
	run      func(*command, []string) int
	o        Options
	name     string
	synopsis string
	help     string
}

func (c *command) Synopsis() string { return c.synopsis }
func (c *command) Help() string     { return strings.ReplaceAll(c.help, "{{host}}", c.o.Name) }
func (c *command) Run(args []string) int {
	return c.run(c, args)
}

func (c *command) fail(err error) int {
	c.o.UI.Error(c.o.Name + " " + c.name + ": " + err.Error())
	return 1
}

func (c *command) usage(err error) int {
	if err != nil {
		c.o.UI.Error(err.Error())
	}
	c.o.UI.Error(c.Help())
	return 1
}

// ctx is canceled on SIGINT or SIGTERM.
func ctx() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// ParseFlags parses args into opts with go-flags. It accepts -flag as well as
// --flag, as the hosts' own commands do.
func ParseFlags(opts any, args []string) ([]string, error) {
	norm := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			norm = append(norm, args[i:]...)
			break
		}
		if len(a) > 2 && a[0] == '-' && a[1] != '-' && a[2] != '=' {
			a = "-" + a
		}
		norm = append(norm, a)
	}
	rest, err := flags.NewParser(opts, flags.PassDoubleDash).ParseArgs(norm)
	var fe *flags.Error
	if errors.As(err, &fe) {
		return nil, errors.New(fe.Message)
	}
	return rest, err
}

type noOptions struct{}

func printChanges(c *command, h *host.Host, changes []fmt.Stringer) {
	if len(changes) == 0 {
		c.o.UI.Output("Nothing to change; " + h.LockPath + " already answers every requirement.")
		return
	}
	for _, ch := range changes {
		c.o.UI.Output("  " + ch.String())
	}
	c.o.UI.Output("Wrote " + h.LockPath + ".")
}

func runInit(c *command, args []string) int {
	var opts struct {
		Locked bool `long:"locked"`
	}
	if rest, err := ParseFlags(&opts, args); err != nil || len(rest) != 0 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	if opts.Locked {
		frozen := true
		h.Frozen = &frozen
	}
	ctx, stop := ctx()
	defer stop()
	changes, err := h.Ensure(ctx)
	if err != nil {
		return c.fail(err)
	}
	all := stringers(changes)
	if c.o.Fragments != nil {
		uses, ferr := c.o.Fragments()
		if ferr != nil {
			return c.fail(ferr)
		}
		res, ferr := h.EnsureFragments(ctx, uses) //nolint:staticcheck // kept until hosts move off fragments
		if ferr != nil {
			return c.fail(ferr)
		}
		all = append(all, stringers(res.Changes)...)
	}
	if !h.IsFrozen() {
		printChanges(c, h, all)
	}
	fetched, err := h.InstallAll(ctx)
	if err != nil {
		return c.fail(err)
	}
	c.o.UI.Output(fmt.Sprintf("%d plugin(s) ready for %s.", fetched, host.Platform()))
	return warnYanked(ctx, c, h)
}

func warnYanked(ctx context.Context, c *command, h *host.Host) int {
	warn, err := h.YankedPins(ctx)
	if err != nil {
		return c.fail(err)
	}
	for _, w := range warn {
		c.o.UI.Warn("Warning: " + w + "; run update to move off it.")
	}
	return 0
}

func runUpdate(c *command, args []string) int {
	only, err := ParseFlags(&noOptions{}, args)
	if err != nil {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	ctx, stop := ctx()
	defer stop()
	if c.o.Fragments == nil {
		changes, uerr := h.Update(ctx, only...)
		if uerr != nil {
			return c.fail(uerr)
		}
		printChanges(c, h, stringers(changes))
		return 0
	}
	plugins, fragments, err := splitByKind(h, only)
	if err != nil {
		return c.fail(err)
	}
	var all []fmt.Stringer
	// Named addresses update only their own kind; none named updates both.
	if len(only) == 0 || len(plugins) > 0 {
		changes, uerr := h.Update(ctx, plugins...)
		if uerr != nil {
			return c.fail(uerr)
		}
		all = stringers(changes)
	}
	if len(only) == 0 || len(fragments) > 0 {
		uses, ferr := c.o.Fragments()
		if ferr != nil {
			return c.fail(ferr)
		}
		res, ferr := h.UpdateFragments(ctx, uses, fragments...) //nolint:staticcheck // kept until hosts move off fragments
		if ferr != nil {
			return c.fail(ferr)
		}
		all = append(all, stringers(res.Changes)...)
	}
	printChanges(c, h, all)
	return 0
}

// splitByKind sorts the addresses update was given into plugins and
// fragments, by each address's kind.
func splitByKind(h *host.Host, only []string) (plugins, fragments []string, err error) {
	for _, s := range only {
		a, perr := h.Parse(s)
		if perr != nil {
			return nil, nil, perr
		}
		if a.Kind == resolve.FragmentKind {
			fragments = append(fragments, s)
		} else {
			plugins = append(plugins, s)
		}
	}
	return plugins, fragments, nil
}

func runList(c *command, args []string) int {
	if rest, err := ParseFlags(&noOptions{}, args); err != nil || len(rest) != 0 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	st, err := h.Status()
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.o.Out, 0, 4, 2, ' ', 0)
	//nolint:errcheck // tabwriter buffers; Flush reports write errors
	fmt.Fprintln(w, "ADDRESS\tREQUIRES\tLOCKED\tCACHED\tDEV OVERRIDE")
	for _, s := range st {
		cached, locked := "no", s.Locked
		if s.Cached {
			cached = "yes"
		}
		if s.Stale {
			locked += " (unused)"
		}
		//nolint:errcheck // see above
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.Address, dash(s.Constraint), dash(locked), cached, dash(s.Override))
	}
	if err = w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func runSearch(c *command, args []string) int {
	var opts struct {
		Namespace string `long:"namespace"`
	}
	rest, err := ParseFlags(&opts, args)
	if err != nil || len(rest) != 1 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	ns := opts.Namespace
	if ns == "" {
		ns = h.Namespace
	}
	if ns == "" {
		ns = "blairham"
	}
	ctx, stop := ctx()
	defer stop()
	d, err := h.Index(ctx, ns)
	if err != nil {
		return c.fail(fmt.Errorf("reading the %s plugin index: %w", ns, err))
	}
	w := tabwriter.NewWriter(c.o.Out, 0, 4, 2, ' ', 0)
	//nolint:errcheck // tabwriter buffers; Flush reports write errors
	fmt.Fprintln(w, "PLUGIN\tLATEST\tDESCRIPTION")
	for _, k := range d.Search(rest[0]) {
		latest, _ := d.Latest(k)
		//nolint:errcheck // see above
		fmt.Fprintf(w, "%s/%s\t%s\t%s\n", ns, k, dash(latest), d.Plugins[k].Description)
	}
	if err = w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func runPath(c *command, args []string) int {
	rest, err := ParseFlags(&noOptions{}, args)
	if err != nil || len(rest) != 1 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	ctx, stop := ctx()
	defer stop()
	p, err := h.Plugin(ctx, rest[0])
	if err != nil {
		return c.fail(err)
	}
	c.o.UI.Output(p)
	return 0
}

func runMirror(c *command, args []string) int {
	rest, err := ParseFlags(&noOptions{}, args)
	if err != nil || len(rest) != 1 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	ctx, stop := ctx()
	defer stop()
	copied, err := h.Mirror(ctx, rest[0])
	if err != nil {
		return c.fail(err)
	}
	for _, s := range copied {
		c.o.UI.Output("  " + s)
	}
	c.o.UI.Output(fmt.Sprintf("Mirrored %d plugin(s) to %s.", len(copied), rest[0]))
	return 0
}

func runPrune(c *command, args []string) int {
	if rest, err := ParseFlags(&noOptions{}, args); err != nil || len(rest) != 0 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	ctx, stop := ctx()
	defer stop()
	removed, err := h.Prune(ctx)
	if err != nil {
		return c.fail(err)
	}
	c.o.UI.Output(fmt.Sprintf("Removed %d cached blob(s).", len(removed)))
	return 0
}

// devOptions choose which dev file a dev command edits.
type devOptions struct {
	HostOnly bool `long:"host-only"`
}

// devName is the dev file a dev command edits: the one every host reads, or
// with -host-only this host's own.
func devName(c *command, o devOptions) string {
	if o.HostOnly {
		return c.o.Name
	}
	return devconfig.Shared
}

// devFile loads a dev file for editing.
func devFile(name string) (*devconfig.File, string, error) {
	p, err := devconfig.Path(name)
	if err != nil {
		return nil, "", err
	}
	f, err := devconfig.Load(p)
	return f, p, err
}

// devNames are the dev files this host reads, its own first.
func devNames(c *command) []string {
	if c.o.Name == devconfig.Shared {
		return []string{c.o.Name}
	}
	return []string{c.o.Name, devconfig.Shared}
}

func runDevLink(c *command, args []string) int {
	var o devOptions
	rest, err := ParseFlags(&o, args)
	if err != nil || len(rest) != 2 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	a, err := h.Parse(rest[0])
	if err != nil {
		return c.fail(err)
	}
	f, p, err := devFile(devName(c, o))
	if err != nil {
		return c.fail(err)
	}
	if err = f.Link(a.String(), rest[1]); err != nil {
		return c.fail(err)
	}
	if err = f.Save(p); err != nil {
		return c.fail(err)
	}
	c.o.UI.Output(fmt.Sprintf("%s now runs %s (%s).", a, f.Overrides[a.String()], p))
	return 0
}

func runDevUnlink(c *command, args []string) int {
	rest, err := ParseFlags(&noOptions{}, args)
	if err != nil || len(rest) != 1 {
		return c.usage(err)
	}
	h, err := c.o.Host()
	if err != nil {
		return c.fail(err)
	}
	a, err := h.Parse(rest[0])
	if err != nil {
		return c.fail(err)
	}
	// From every file this host reads, under whichever spelling it was
	// written with.
	removed := false
	for _, name := range devNames(c) {
		f, p, ferr := devFile(name)
		if ferr != nil {
			return c.fail(ferr)
		}
		if !f.Unlink(a.String()) && !f.Unlink(rest[0]) {
			continue
		}
		removed = true
		if err = f.Save(p); err != nil {
			return c.fail(err)
		}
	}
	if !removed {
		return c.fail(fmt.Errorf("%s is not overridden", a))
	}
	c.o.UI.Output(fmt.Sprintf("%s runs its pinned version again.", a))
	return 0
}

func runDevList(c *command, args []string) int {
	if rest, err := ParseFlags(&noOptions{}, args); err != nil || len(rest) != 0 {
		return c.usage(err)
	}
	for _, name := range devNames(c) {
		f, p, err := devFile(name)
		if err != nil {
			return c.fail(err)
		}
		c.o.UI.Output(p + ":")
		if len(f.Overrides) == 0 && len(f.Keys) == 0 {
			c.o.UI.Output("  nothing overridden, no dev keys trusted")
			continue
		}
		w := tabwriter.NewWriter(c.o.Out, 0, 4, 2, ' ', 0)
		for _, a := range slices.Sorted(maps.Keys(f.Overrides)) {
			//nolint:errcheck // tabwriter buffers; Flush reports write errors
			fmt.Fprintf(w, "  override\t%s\t%s\n", a, f.Overrides[a])
		}
		for _, k := range f.Keys {
			//nolint:errcheck // see above
			fmt.Fprintf(w, "  key\t%s\t%s\n", k.Namespace, k.Path)
		}
		if err = w.Flush(); err != nil {
			return c.fail(err)
		}
	}
	return 0
}

func runDevTrust(c *command, args []string) int {
	var o devOptions
	rest, err := ParseFlags(&o, args)
	if err != nil || len(rest) != 2 {
		return c.usage(err)
	}
	f, p, err := devFile(devName(c, o))
	if err != nil {
		return c.fail(err)
	}
	if err = f.Trust(rest[0], rest[1]); err != nil {
		return c.fail(err)
	}
	if err = f.Save(p); err != nil {
		return c.fail(err)
	}
	c.o.UI.Output(fmt.Sprintf("Trusting %s for %s plugins read from local layouts (%s).", rest[1], rest[0], p))
	return 0
}

func stringers[T fmt.Stringer](in []T) []fmt.Stringer {
	out := make([]fmt.Stringer, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}
