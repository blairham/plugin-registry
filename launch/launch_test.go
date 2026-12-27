// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package launch_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/blairham/plugin-registry/family"
	"github.com/blairham/plugin-registry/launch"
)

// The test binary is its own plugin: run with modeEnv set, it serves a gRPC
// health service as a plugin of the test family instead of running tests.
const (
	modeEnv     = "LAUNCH_TEST_MODE"
	serviceEnv  = "LAUNCH_TEST_SERVICE"
	dispenseKey = "health"
)

func testFamily(protocols ...int) family.Family {
	return family.Family{
		Name:      "test-health",
		Type:      "test/health",
		Protocols: protocols,
		Cookie:    family.Cookie{Key: "LAUNCH_TEST_PLUGIN", Value: "test-health"},
	}
}

// healthPlugin is a family's go-plugin adapter: the gRPC health service.
type healthPlugin struct {
	goplugin.NetRPCUnsupportedPlugin
	srv *health.Server
}

// The health service under its own name: go-plugin serves the real one.
const service = "acme.test.Health"

func (p *healthPlugin) GRPCServer(_ *goplugin.GRPCBroker, s *grpc.Server) error {
	desc := healthpb.Health_ServiceDesc
	desc.ServiceName = service
	s.RegisterService(&desc, p.srv)
	return nil
}

func (p *healthPlugin) GRPCClient(_ context.Context, _ *goplugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return healthClient{c}, nil
}

// healthClient is the family's client: Check on the renamed service.
type healthClient struct{ c *grpc.ClientConn }

func (h healthClient) Check(ctx context.Context, svc string) (healthpb.HealthCheckResponse_ServingStatus, error) {
	var r healthpb.HealthCheckResponse
	err := h.c.Invoke(ctx, "/"+service+"/Check", &healthpb.HealthCheckRequest{Service: svc}, &r)
	return r.GetStatus(), err
}

func TestMain(m *testing.M) {
	mode := os.Getenv(modeEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	if !launch.Launched(testFamily(1)) {
		fmt.Fprintln(os.Stderr, "not launched as a plugin")
		os.Exit(1)
	}
	srv := health.NewServer()
	srv.SetServingStatus(os.Getenv(serviceEnv), healthpb.HealthCheckResponse_SERVING)
	p := &healthPlugin{srv: srv}
	switch mode {
	case "v1-v2":
		launch.Serve(testFamily(1), 2, dispenseKey, nil, map[int]goplugin.PluginSet{
			1: {dispenseKey: p}, 2: {dispenseKey: p},
		})
	case "v3":
		launch.Serve(testFamily(1), 3, dispenseKey, p, nil)
	case "exit":
		fmt.Fprintln(os.Stderr, "exiting on purpose")
		os.Exit(3)
	case "die":
		// Serves, then dies under the host, as a crashed plugin does.
		time.AfterFunc(500*time.Millisecond, func() { os.Exit(3) })
		launch.Serve(testFamily(1), 1, dispenseKey, p, nil)
	}
	os.Exit(0)
}

func spec(mode string, protocols ...int) launch.Spec {
	return launch.Spec{
		Family:   testFamily(protocols...),
		Path:     os.Args[0],
		Name:     "ghcr.io/acme/test/health/" + mode,
		Dispense: dispenseKey,
		Plugin:   &healthPlugin{},
		Env:      []string{modeEnv + "=" + mode},
	}
}

func newManager(t *testing.T) (*launch.Manager, *syncBuffer) {
	t.Helper()
	var stderr syncBuffer
	m := launch.New(launch.Options{Host: "acme", Stderr: &stderr})
	t.Cleanup(m.Close)
	return m, &stderr
}

func check(t *testing.T, p *launch.Plugin, svc string) {
	t.Helper()
	c, err := launch.As[healthClient](p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	st, err := c.Check(ctx, svc)
	if err != nil || st != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("Check(%q) = %v, %v; want SERVING", svc, st, err)
	}
}

func TestLaunchNegotiatesTheNewestCommonVersion(t *testing.T) {
	m, _ := newManager(t)
	for _, tt := range []struct {
		protocols []int
		want      int
	}{{[]int{1, 2}, 2}, {[]int{1}, 1}, {[]int{2, 4}, 2}} {
		s := spec("v1-v2", tt.protocols...)
		s.Env = append(s.Env, serviceEnv+"=acme.Svc")
		p, err := m.Launch(t.Context(), s)
		if err != nil {
			t.Fatalf("host speaks %v: %v", tt.protocols, err)
		}
		if p.Protocol() != tt.want {
			t.Errorf("host speaks %v: negotiated %d; want %d", tt.protocols, p.Protocol(), tt.want)
		}
		check(t, p, "acme.Svc") // Spec.Env reached the plugin
	}
}

func TestOptionsEnvReachesThePlugin(t *testing.T) {
	var stderr syncBuffer
	m := launch.New(launch.Options{Host: "acme", Stderr: &stderr, Env: []string{serviceEnv + "=from.Options"}})
	t.Cleanup(m.Close)
	p, err := m.Launch(t.Context(), spec("v1-v2", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	check(t, p, "from.Options")
}

func TestProtocolMismatchNamesBothSides(t *testing.T) {
	m, _ := newManager(t)
	_, err := m.Launch(t.Context(), spec("v3", 1, 2))
	var mm *family.MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("Launch = %v; want a *family.MismatchError", err)
	}
	want := "ghcr.io/acme/test/health/v3 serves test-health protocol 3; acme speaks test-health protocol 1 or 2"
	if err.Error() != want {
		t.Fatalf("Launch:\n got %v\nwant %s", err, want)
	}
}

func TestPluginThatDoesNotHandshake(t *testing.T) {
	m, stderr := newManager(t)
	s := spec("exit", 1)
	s.StartTimeout = 10 * time.Second
	_, err := m.Launch(t.Context(), s)
	if !errors.Is(err, launch.ErrLaunch) {
		t.Fatalf("Launch = %v; want ErrLaunch", err)
	}
	// Its own stderr reached the host's.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(stderr.String(), "exiting on purpose") {
		if time.Now().After(deadline) {
			t.Fatalf("the plugin's stderr did not reach the host: %q", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExitIsReportedWithItsStatus(t *testing.T) {
	m, _ := newManager(t)
	p, err := m.Launch(t.Context(), spec("die", 1))
	if err != nil {
		t.Fatal(err)
	}
	if p.ExitStatus() != "" {
		t.Fatalf("ExitStatus before exit = %q", p.ExitStatus())
	}
	select {
	case <-p.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("Exited not closed after the plugin died")
	}
	if got := p.ExitStatus(); got != "exit status 3" {
		t.Fatalf("ExitStatus = %q; want exit status 3", got)
	}
}

func TestKill(t *testing.T) {
	m, _ := newManager(t)
	p, err := m.Launch(t.Context(), spec("v1-v2", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	p.Kill() // go-plugin asks it to stop, then kills it
	select {
	case <-p.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("Exited not closed after Kill")
	}
	p.Kill() // killing it again is harmless
}

func TestCloseStopsEveryPlugin(t *testing.T) {
	m, _ := newManager(t)
	ps := make([]*launch.Plugin, 0, 3)
	for range 3 {
		p, err := m.Launch(t.Context(), spec("v1-v2", 1, 2))
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, p)
	}
	m.Close()
	for i, p := range ps {
		select {
		case <-p.Exited():
		case <-time.After(10 * time.Second):
			t.Fatalf("plugin %d still running after Close", i)
		}
	}
	m.Close() // a second Close is harmless
	// One launched after Close is stopped at once.
	p, err := m.Launch(t.Context(), spec("v1-v2", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("a plugin launched after Close is still running")
	}
}

func TestCanceledContext(t *testing.T) {
	m, _ := newManager(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Launch(ctx, spec("v1-v2", 1, 2)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Launch = %v; want context.Canceled", err)
	}
}

func TestAsTheWrongType(t *testing.T) {
	m, _ := newManager(t)
	p, err := m.Launch(t.Context(), spec("v1-v2", 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := launch.As[fmt.Stringer](p); !errors.Is(err, launch.ErrLaunch) {
		t.Fatalf("As[fmt.Stringer] = %v; want ErrLaunch", err)
	}
}

func TestInvalidSpec(t *testing.T) {
	m, _ := newManager(t)
	s := spec("v1-v2")
	if _, err := m.Launch(t.Context(), s); err == nil {
		t.Fatal("a family with no protocols launched")
	}
	s = spec("v1-v2", 1)
	s.Plugin = nil
	if _, err := m.Launch(t.Context(), s); !errors.Is(err, launch.ErrLaunch) {
		t.Fatalf("no plugin set: %v; want ErrLaunch", err)
	}
}

// syncBuffer is a bytes.Buffer safe to write from go-plugin's goroutines.
type syncBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
