// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package source_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blairham/plugin-registry/source"
)

// A token goes only to the host it is for, over HTTPS: a mirror or a
// publish destination on any other host never receives it, even when that
// host asks for credentials.
func TestTokenGoesOnlyToItsHost(t *testing.T) {
	var sent atomic.Pointer[string]
	none := ""
	sent.Store(&none)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "" {
			sent.Store(&a)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"acme/x","tags":["1.0.0"]}`))
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")

	list := func(o source.Options) string {
		t.Helper()
		sent.Store(&none)
		o.HTTPClient = srv.Client()
		o.Token = "secret"
		s, err := source.Open(t.Context(), host, "acme/x", o)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = source.Tags(t.Context(), s)
		return *sent.Load()
	}

	if got := list(source.Options{}); got != "" {
		t.Errorf("a host other than %s received %q", source.GitHubRegistry, got)
	}
	if got := list(source.Options{TokenHost: host}); got == "" {
		t.Error("the token's own host received no credentials")
	}
}
