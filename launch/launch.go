// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package launch is the plugin host every CLI shares: it starts a plugin
// binary with hashicorp/go-plugin over gRPC, does the handshake with the
// plugin's family cookie, negotiates the protocol version from the ones the
// host speaks, routes the plugin's logs, says when the process exits and
// how, and stops every plugin it started.
//
// A host keeps its own contract (the gRPC service and its go-plugin
// adapter) and its own family registration; launch is what runs them.
//
//	m := launch.New(launch.Options{Host: "chaos-lab", Stderr: os.Stderr})
//	defer m.Close()
//	p, err := m.Launch(ctx, launch.Spec{Family: fam, Path: bin, Dispense: "environment", Plugin: &EnvironmentPlugin{}})
//	client, err := launch.As[EnvironmentClient](p)
//
// The plugin's side is Serve.
package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
	"github.com/hashicorp/go-plugin/runner"

	"github.com/blairham/plugin-registry/family"
)

// ErrLaunch reports a plugin that could not be started or did not hand over
// what its family serves.
var ErrLaunch = errors.New("plugin launch failed")

// Options are a host's settings for every plugin it launches.
type Options struct {
	// Stderr receives the plugins' own stderr, line by line. Default os.Stderr.
	Stderr io.Writer
	// Logger receives go-plugin's own log. Default: warnings and errors,
	// to Stderr, named "plugin".
	Logger hclog.Logger
	// Host is the host's name, for errors: "chaos-lab".
	Host string
	// SocketDir is where go-plugin makes the plugins' unix sockets. Default:
	// go-plugin's own temporary directory.
	SocketDir string
	// Env is added to every plugin's environment.
	Env []string
}

// Spec is one plugin to launch.
type Spec struct {
	// Plugin is the go-plugin adapter the family is dispensed through, for
	// every protocol version the family lists. Versioned takes its place
	// when versions differ.
	Plugin goplugin.Plugin
	// Versioned maps a protocol version to its plugin set; a version the
	// family does not list is ignored.
	Versioned map[int]goplugin.PluginSet
	// Name names the plugin in errors: its address. Default: Path.
	Name string
	// Path is the binary.
	Path string
	// Dispense is the key the plugin serves its family under.
	Dispense string
	// Family is the family the host speaks the plugin as.
	Family family.Family
	// Env is added to this plugin's environment, after Options.Env.
	Env []string
	// StartTimeout is how long the handshake may take. Default: go-plugin's
	// one minute.
	StartTimeout time.Duration
}

// Manager launches a host's plugins and stops them.
type Manager struct {
	opts    Options
	started []*goplugin.Client
	mu      sync.Mutex
	closed  bool
}

// New returns a Manager with o's settings.
func New(o Options) *Manager {
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Logger == nil {
		o.Logger = hclog.New(&hclog.LoggerOptions{Name: "plugin", Output: o.Stderr, Level: hclog.Warn})
	}
	return &Manager{opts: o}
}

// Plugin is a launched plugin process.
type Plugin struct {
	client    *goplugin.Client
	proc      *process
	dispensed any
	name      string
	protocol  int
}

// Dispensed is what the plugin's adapter returned: its gRPC client.
func (p *Plugin) Dispensed() any { return p.dispensed }

// Protocol is the protocol version the host and the plugin agreed on.
func (p *Plugin) Protocol() int { return p.protocol }

// Name is the plugin's name, as the Spec gave it.
func (p *Plugin) Name() string { return p.name }

// Exited is closed once the plugin's process has exited, which may be long
// before go-plugin notices: a child the plugin left behind can hold its
// output open.
func (p *Plugin) Exited() <-chan struct{} { return p.proc.done }

// ExitStatus is how the process exited ("exit status 3", "signal: killed"),
// once Exited is closed; "" before.
func (p *Plugin) ExitStatus() string {
	select {
	case <-p.proc.done:
		return p.proc.status
	default:
		return ""
	}
}

// Kill stops the plugin and returns when it is gone. Killing one that has
// exited is not an error.
func (p *Plugin) Kill() { p.client.Kill() }

// As is the plugin's dispensed client as a T: the family's gRPC client type.
func As[T any](p *Plugin) (T, error) {
	t, ok := p.dispensed.(T)
	if !ok {
		var zero T
		return zero, fmt.Errorf("%w: %s dispensed %T, not %T", ErrLaunch, p.name, p.dispensed, zero)
	}
	return t, nil
}

// Launch starts the plugin, does the handshake, negotiates the protocol and
// dispenses the family's client. A plugin speaking a version the family does
// not list is a *family.MismatchError naming both sides.
func (m *Manager) Launch(ctx context.Context, s Spec) (*Plugin, error) {
	if err := s.Family.Validate(); err != nil {
		return nil, err
	}
	if s.Name == "" {
		s.Name = s.Path
	}
	versions := m.versions(s)
	if len(versions) == 0 {
		return nil, fmt.Errorf("%w: %s: no plugin set for any %s protocol %v",
			ErrLaunch, s.Name, s.Family.Name, s.Family.Protocols)
	}
	var proc *process
	cfg := &goplugin.ClientConfig{
		HandshakeConfig: goplugin.HandshakeConfig{
			ProtocolVersion:  uint(s.Family.Newest()), //nolint:gosec // validated to be 1 or more
			MagicCookieKey:   s.Family.Cookie.Key,
			MagicCookieValue: s.Family.Cookie.Value,
		},
		VersionedPlugins: versions,
		RunnerFunc: func(_ hclog.Logger, spec *exec.Cmd, _ string) (runner.Runner, error) {
			cmd := exec.Command(s.Path) //nolint:gosec,noctx // a verified plugin; go-plugin owns its lifetime
			cmd.Env = slices.Concat(spec.Env, m.opts.Env, s.Env)
			cmd.Stdin = spec.Stdin
			p, err := newProcess(cmd, m.opts.Host)
			if err != nil {
				return nil, err
			}
			proc = p
			return p, nil
		},
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
		Logger:           m.opts.Logger,
		Stderr:           m.opts.Stderr,
		StartTimeout:     s.StartTimeout,
		// Managed, so goplugin.CleanupClients reaches it too when a host
		// is interrupted before Close runs.
		Managed: true,
	}
	if m.opts.SocketDir != "" {
		cfg.UnixSocketConfig = &goplugin.UnixSocketConfig{TempDir: m.opts.SocketDir}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client := goplugin.NewClient(cfg)
	// Canceling ctx during the handshake stops the plugin; once launched, its
	// lifetime is the manager's.
	stop := context.AfterFunc(ctx, client.Kill)
	rpc, err := client.Client()
	stop()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		client.Kill()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrLaunch, s.Name, context.Cause(ctx))
		}
		return nil, m.handshakeError(s, err)
	}
	m.track(client)
	raw, err := rpc.Dispense(s.Dispense)
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("%w: %s: dispense %s: %w", ErrLaunch, s.Name, s.Dispense, err)
	}
	return &Plugin{client: client, proc: proc, dispensed: raw, name: s.Name, protocol: client.NegotiatedVersion()}, nil
}

// versions are the plugin sets for the protocol versions the family lists.
func (m *Manager) versions(s Spec) map[int]goplugin.PluginSet {
	out := map[int]goplugin.PluginSet{}
	for _, v := range s.Family.Protocols {
		switch {
		case s.Versioned != nil:
			if set, ok := s.Versioned[v]; ok {
				out[v] = set
			}
		case s.Plugin != nil:
			out[v] = goplugin.PluginSet{s.Dispense: s.Plugin}
		}
	}
	return out
}

// incompatible is go-plugin's refusal of a plugin's protocol version.
var incompatible = regexp.MustCompile(`incompatible API version with plugin\. Plugin version: (\d+)`)

func (m *Manager) handshakeError(s Spec, err error) error {
	if sub := incompatible.FindStringSubmatch(err.Error()); sub != nil {
		p, _ := strconv.Atoi(sub[1]) //nolint:errcheck // the pattern matched digits
		return &family.MismatchError{
			Host: m.opts.Host, Plugin: s.Name, Family: s.Family.Name, Protocol: p, HostProtocols: s.Family.Protocols,
		}
	}
	return fmt.Errorf("%w: %s: %w", ErrLaunch, s.Name, err)
}

func (m *Manager) track(c *goplugin.Client) {
	m.mu.Lock()
	closed := m.closed
	if !closed {
		m.started = append(m.started, c)
	}
	m.mu.Unlock()
	if closed {
		c.Kill()
	}
}

// Close stops every plugin the manager started, all at once, and returns
// when they are gone. It is safe to call more than once and from another
// goroutine, such as a signal handler; a plugin launched after it is stopped
// at once.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	started := m.started
	m.started = nil
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range started {
		wg.Go(c.Kill)
	}
	wg.Wait()
}
