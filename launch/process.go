// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// pipeGrace is how long a dead plugin's stdout and stderr stay open for what
// it last wrote. A process the plugin started can hold them open long after
// it, and go-plugin waits for their end before it lets go.
const pipeGrace = 2 * time.Second

// process runs a plugin for go-plugin as go-plugin's own runner does, and
// says when the process has exited and how. go-plugin's client cannot: it
// reports the exit only once stdout and stderr have ended too, which a child
// the plugin left behind puts off for as long as it lives, and it never
// gives the status.
type process struct {
	cmd            *exec.Cmd
	stdout, stderr io.ReadCloser
	done           chan struct{} // closed when the process has exited
	err            error         // Wait's answer; read it only after done
	status         string        // likewise
	host           string
}

func newProcess(cmd *exec.Cmd, host string) (*process, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	return &process{cmd: cmd, stdout: stdout, stderr: stderr, done: make(chan struct{}), host: host}, nil
}

// Start starts the plugin and the goroutine that waits for it.
func (p *process) Start(context.Context) error {
	if err := p.cmd.Start(); err != nil {
		return err
	}
	go func() {
		// Process.Wait, not Cmd.Wait: that closes the pipes under go-plugin.
		st, err := p.cmd.Process.Wait()
		switch {
		case err != nil:
			p.err, p.status = err, "exit status unknown: "+err.Error()
		default:
			p.status = st.String()
			if !st.Success() {
				p.err = errors.New(p.status)
			}
		}
		close(p.done)
		time.AfterFunc(pipeGrace, func() {
			_ = p.stdout.Close() //nolint:errcheck // the process is gone
			_ = p.stderr.Close() //nolint:errcheck // the process is gone
		})
	}()
	return nil
}

// Wait blocks until the process has exited.
func (p *process) Wait(context.Context) error {
	<-p.done
	return p.err
}

// Kill kills the process; killing one that has exited is not an error.
func (p *process) Kill(context.Context) error {
	if p.cmd.Process == nil {
		return nil
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

// Stdout is the process's stdout, which carries go-plugin's handshake.
func (p *process) Stdout() io.ReadCloser { return p.stdout }

// Stderr is the process's stderr.
func (p *process) Stderr() io.ReadCloser { return p.stderr }

// Name is the plugin's binary.
func (p *process) Name() string { return p.cmd.Path }

// ID is the process's pid.
func (p *process) ID() string {
	if p.cmd.Process == nil {
		return ""
	}
	return strconv.Itoa(p.cmd.Process.Pid)
}

// Diagnose says what to check when the plugin did not handshake.
func (p *process) Diagnose(context.Context) string {
	return fmt.Sprintf("is %s a %s plugin, built for this machine? Run it to see what it prints.", p.cmd.Path, p.host)
}

// PluginToHost is the identity: the plugin runs on this machine.
func (p *process) PluginToHost(network, addr string) (hostNet, hostAddr string, err error) {
	return network, addr, nil
}

// HostToPlugin is the identity: the plugin runs on this machine.
func (p *process) HostToPlugin(network, addr string) (pluginNet, pluginAddr string, err error) {
	return network, addr, nil
}
