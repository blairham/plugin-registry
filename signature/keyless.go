// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package signature

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/sign"
	"google.golang.org/protobuf/encoding/protojson"
)

// Public-good Sigstore instances.
const (
	DefaultFulcioURL = "https://fulcio.sigstore.dev"
	DefaultRekorURL  = "https://rekor.sigstore.dev"
)

// ErrNoIDToken reports a keyless signing attempt outside GitHub Actions, or in
// a job without "id-token: write".
var ErrNoIDToken = errors.New("no GitHub Actions OIDC token: run in a workflow job with permissions id-token: write")

// GitHubActionsIDToken asks the Actions runtime for an OIDC token whose
// audience is Sigstore. The job must grant "id-token: write".
func GitHubActionsIDToken(ctx context.Context, client *http.Client) (string, error) {
	reqURL, reqToken := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if reqURL == "" || reqToken == "" {
		return "", ErrNoIDToken
	}
	u, err := url.Parse(reqURL)
	if err != nil {
		return "", fmt.Errorf("ACTIONS_ID_TOKEN_REQUEST_URL: %w", err)
	}
	q := u.Query()
	q.Set("audience", "sigstore")
	u.RawQuery = q.Encode()
	// The Actions runtime sets this URL; it is the only OIDC endpoint there is.
	//nolint:gosec // see above
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+reqToken)
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req) //nolint:gosec // see above
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OIDC token request: %s: %s", resp.Status, bytes.TrimSpace(body))
	}
	var out struct {
		Value string `json:"value"`
	}
	if err = json.Unmarshal(body, &out); err != nil || out.Value == "" {
		return "", fmt.Errorf("OIDC token response: %w", errors.Join(err, errors.New("no value")))
	}
	return out.Value, nil
}

// Keyless signs with an ephemeral key, a Fulcio certificate for an OIDC
// identity, and a Rekor entry: what a release workflow does.
type Keyless struct {
	// Root checks the bundle before it is returned; nil skips that check.
	Root      root.TrustedMaterial
	IDToken   string
	FulcioURL string
	RekorURL  string
}

// Sign signs artifact and returns the bundle as JSON, ready for Attach.
func (k *Keyless) Sign(ctx context.Context, artifact []byte) ([]byte, error) {
	if k.IDToken == "" {
		return nil, ErrNoIDToken
	}
	kp, err := sign.NewEphemeralKeypair(nil)
	if err != nil {
		return nil, err
	}
	fulcio, rekor := k.FulcioURL, k.RekorURL
	if fulcio == "" {
		fulcio = DefaultFulcioURL
	}
	if rekor == "" {
		rekor = DefaultRekorURL
	}
	opts := sign.BundleOptions{
		Context: ctx,
		CertificateProvider: sign.NewFulcio(
			&sign.FulcioOptions{BaseURL: fulcio, Retries: 3, UserAgent: "plugin-registry"},
		),
		CertificateProviderOptions: &sign.CertificateProviderOptions{IDToken: k.IDToken},
		TransparencyLogs: []sign.Transparency{
			sign.NewRekor(&sign.RekorOptions{BaseURL: rekor, Retries: 3, UserAgent: "plugin-registry"}),
		},
		TrustedRoot: k.Root,
	}
	b, err := sign.Bundle(&sign.PlainData{DataReader: bytes.NewReader(artifact)}, kp, opts)
	if err != nil {
		return nil, fmt.Errorf("keyless signing: %w", err)
	}
	return protojson.Marshal(b)
}

// KeySigner signs with a stored key: developer mode.
type KeySigner struct{ Keypair sign.Keypair }

// Sign signs artifact and returns the bundle as JSON.
func (k KeySigner) Sign(ctx context.Context, artifact []byte) ([]byte, error) {
	return SignBundle(ctx, k.Keypair, artifact)
}

// Signer is what publish signs with.
type Signer interface {
	Sign(ctx context.Context, artifact []byte) ([]byte, error)
}
