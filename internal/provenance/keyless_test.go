package provenance

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	rekorclient "github.com/sigstore/rekor/pkg/client"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/sign"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/tlog"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	testWorkflowIdentity = "https://github.com/example/waza/.github/workflows/sign.yml@refs/heads/main"
	testOIDCIssuer       = "https://token.actions.githubusercontent.com"
)

type fakeKeypair struct{ key *ecdsa.PrivateKey }

func (*fakeKeypair) GetHashAlgorithm() protocommon.HashAlgorithm {
	return protocommon.HashAlgorithm_SHA2_256
}
func (*fakeKeypair) GetSigningAlgorithm() protocommon.PublicKeyDetails {
	return protocommon.PublicKeyDetails_PKIX_ECDSA_P256_SHA_256
}
func (*fakeKeypair) GetHint() []byte                  { return nil }
func (*fakeKeypair) GetKeyAlgorithm() string          { return "ECDSA" }
func (k *fakeKeypair) GetPublicKey() crypto.PublicKey { return &k.key.PublicKey }
func (k *fakeKeypair) GetPublicKeyPem() (string, error) {
	der, err := x509.MarshalPKIXPublicKey(k.GetPublicKey())
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}
func (k *fakeKeypair) SignData(ctx context.Context, data []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	hash := sha256.Sum256(data)
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, hash[:])
	return sig, hash[:], err
}

type fakeFulcio struct {
	cert  *x509.Certificate
	calls int
}

func (f *fakeFulcio) GetCertificate(_ context.Context, key sign.Keypair, opts *sign.CertificateProviderOptions) ([]byte, error) {
	f.calls++
	publicKey, ok := f.cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || opts.IDToken != "fake-oidc-token" || !publicKey.Equal(key.GetPublicKey()) {
		return nil, errors.New("fake Fulcio rejected token or key")
	}
	return f.cert.Raw, nil
}

type fakeRekor struct {
	ca     *ca.VirtualSigstore
	cert   *x509.Certificate
	calls  int
	mutate func(*protobundle.Bundle)
}

func (r *fakeRekor) GetTransparencyLogEntry(_ context.Context, _ []byte, b *protobundle.Bundle) error {
	r.calls++
	e := b.GetDsseEnvelope()
	if e == nil || len(e.Signatures) != 1 {
		return errors.New("missing fake Rekor DSSE input")
	}
	envelope := &dsse.Envelope{
		PayloadType: e.PayloadType, Payload: base64.StdEncoding.EncodeToString(e.Payload),
		Signatures: []dsse.Signature{{Sig: base64.StdEncoding.EncodeToString(e.Signatures[0].Sig)}},
	}
	entry, err := r.ca.GenerateTlogEntry(r.cert, envelope, e.Signatures[0].Sig, time.Now().Unix(), true)
	if err != nil {
		return err
	}
	logEntry := entry.TransparencyLogEntry()
	logEntry.KindVersion = &protorekor.KindVersion{Kind: "dsse", Version: "0.0.1"}
	set, err := r.ca.RekorSignPayload(tlog.RekorPayload{
		Body:           base64.StdEncoding.EncodeToString(logEntry.CanonicalizedBody),
		IntegratedTime: logEntry.IntegratedTime, LogIndex: logEntry.LogIndex,
		LogID: hex.EncodeToString(logEntry.LogId.KeyId),
	})
	if err != nil {
		return err
	}
	logEntry.InclusionPromise = &protorekor.InclusionPromise{SignedEntryTimestamp: set}
	b.VerificationMaterial.TlogEntries = append(b.VerificationMaterial.TlogEntries, logEntry)
	if r.mutate != nil {
		r.mutate(b)
	}
	return nil
}

func fakeKeyless(t *testing.T) (*keylessSigner, []byte, *fakeFulcio, *fakeRekor) {
	t.Helper()
	virtual, err := ca.NewVirtualSigstore()
	require.NoError(t, err)
	logs := virtual.RekorLogs()
	for id, log := range logs {
		log.ID, err = hex.DecodeString(id)
		require.NoError(t, err)
	}
	trust, err := root.NewTrustedRoot(root.TrustedRootMediaType01,
		virtual.FulcioCertificateAuthorities(), nil, nil, logs)
	require.NoError(t, err)
	trustJSON, err := trust.MarshalJSON()
	require.NoError(t, err)
	created, err := NewKeylessSigner(trustJSON)
	require.NoError(t, err)
	signer, ok := created.(*keylessSigner)
	require.True(t, ok)
	cert, private, err := virtual.GenerateLeafCert(testWorkflowIdentity, testOIDCIssuer)
	require.NoError(t, err)
	key, ok := private.(*ecdsa.PrivateKey)
	require.True(t, ok)
	signer.key = &fakeKeypair{key}
	der, err := x509.MarshalPKIXPublicKey(signer.key.GetPublicKey())
	require.NoError(t, err)
	signer.keyID = "sha256:" + sha256Hex(der)
	fulcio := &fakeFulcio{cert: cert}
	rekor := &fakeRekor{ca: virtual, cert: cert}
	signer.options.CertificateProvider = fulcio
	signer.options.TransparencyLogs = []sign.Transparency{rekor}
	signer.token = func(context.Context) (string, error) { return "fake-oidc-token", nil }
	return signer, trustJSON, fulcio, rekor
}

func TestKeylessGenerateVerifyOffline(t *testing.T) {
	signer, trust, fulcio, rekor := fakeKeyless(t)
	fixture := newFixture(t)
	bundle, err := Generate(t.Context(), fixture.input, signer)
	require.NoError(t, err)
	require.Equal(t, 1, fulcio.calls)
	require.Equal(t, 1, rekor.calls)
	require.NotEmpty(t, bundle.Files[SigstoreEvidencePath])
	var original protobundle.Bundle
	require.NoError(t, protojson.Unmarshal(bundle.Files[SigstoreEvidencePath], &original))
	require.Equal(t, "application/vnd.dev.sigstore.bundle.v0.3+json", original.GetMediaType())
	require.Len(t, original.GetVerificationMaterial().GetTlogEntries(), 1)
	entry := original.GetVerificationMaterial().GetTlogEntries()[0]
	require.NotNil(t, entry.GetInclusionProof())
	require.NotEmpty(t, entry.GetInclusionProof().GetCheckpoint().GetEnvelope())
	require.NotEmpty(t, entry.GetInclusionPromise().GetSignedEntryTimestamp())

	verifier, err := NewKeylessVerifier(trust, testWorkflowIdentity, "", testOIDCIssuer)
	require.NoError(t, err)
	// Verification must not consult ambient service configuration or network.
	signer.token = func(context.Context) (string, error) { t.Fatal("verification fetched OIDC"); return "", nil }
	beforeFulcio, beforeRekor := fulcio.calls, rekor.calls
	report := verifyFiles(t, bundle.Files, Options{Verifier: verifier, ExpectImageDigest: testImageDigest})
	require.Equal(t, "verified", report.Status, "%+v", report.Failures())
	require.Equal(t, beforeFulcio, fulcio.calls)
	require.Equal(t, beforeRekor, rekor.calls)
	require.Equal(t, ModeSigstoreKeyless, report.Signer.Mode)

	otherSigner, untrustedRoot, _, _ := fakeKeyless(t)
	require.NotEqual(t, signer.KeyID(), otherSigner.KeyID())
	// Swap only the Fulcio CA so certificate-chain rejection is covered independently of log trust.
	originalTrust, err := root.NewTrustedRootFromJSON(trust)
	require.NoError(t, err)
	otherTrust, err := root.NewTrustedRootFromJSON(untrustedRoot)
	require.NoError(t, err)
	rebuildRoot := func(cas []root.CertificateAuthority) []byte {
		t.Helper()
		rebuilt, err := root.NewTrustedRoot(root.TrustedRootMediaType01, cas, nil, nil, originalTrust.RekorLogs())
		require.NoError(t, err)
		data, err := rebuilt.MarshalJSON()
		require.NoError(t, err)
		return data
	}
	rebuiltVerifier, err := NewKeylessVerifier(rebuildRoot(originalTrust.FulcioCertificateAuthorities()), testWorkflowIdentity, "", testOIDCIssuer)
	require.NoError(t, err)
	rebuiltReport := verifyFiles(t, bundle.Files, Options{Verifier: rebuiltVerifier})
	require.Equal(t, "verified", rebuiltReport.Status, "%+v", rebuiltReport.Failures())
	wrongCARoot := rebuildRoot(otherTrust.FulcioCertificateAuthorities())
	for name, test := range map[string]struct {
		root, identity, regexp, issuer, reason string
	}{
		"wrong identity": {identity: testWorkflowIdentity + "-wrong", issuer: testOIDCIssuer},
		"wrong issuer":   {identity: testWorkflowIdentity, issuer: "https://wrong.example"},
		"wrong root":     {root: string(untrustedRoot), identity: testWorkflowIdentity, issuer: testOIDCIssuer},
		"wrong CA only":  {root: string(wrongCARoot), identity: testWorkflowIdentity, issuer: testOIDCIssuer, reason: "failed to verify leaf certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			rootData := trust
			if test.root != "" {
				rootData = []byte(test.root)
			}
			v, err := NewKeylessVerifier(rootData, test.identity, test.regexp, test.issuer)
			require.NoError(t, err)
			r := verifyFiles(t, bundle.Files, Options{Verifier: v})
			require.Equal(t, "failed", r.Status)
			require.Equal(t, "signature_invalid", failure(r, "signature").Code)
			if test.reason != "" {
				require.Contains(t, failure(r, "signature").Message, test.reason)
			}
		})
	}
	for _, name := range []string{"missing evidence", "missing log", "legacy media type", "legacy media type without proof", "missing proof", "missing checkpoint", "empty checkpoint", "bad checkpoint", "missing SET", "empty SET", "bad SET", "second entry missing proof", "second entry missing checkpoint", "second entry missing SET", "tampered payload", "tampered both payloads", "substituted evidence", "tampered terminal"} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(bundle.Files)
			var evidence protobundle.Bundle
			require.NoError(t, protojson.Unmarshal(files[SigstoreEvidencePath], &evidence))
			switch name {
			case "missing evidence":
				delete(files, SigstoreEvidencePath)
			case "missing log":
				evidence.VerificationMaterial.TlogEntries = nil
			case "legacy media type", "legacy media type without proof":
				evidence.MediaType = "application/vnd.dev.sigstore.bundle+json;version=0.1"
				if name == "legacy media type without proof" {
					evidence.VerificationMaterial.TlogEntries[0].InclusionProof = nil
				}
			case "missing proof":
				evidence.VerificationMaterial.TlogEntries[0].InclusionProof = nil
			case "missing checkpoint":
				evidence.VerificationMaterial.TlogEntries[0].InclusionProof.Checkpoint = nil
			case "empty checkpoint":
				evidence.VerificationMaterial.TlogEntries[0].InclusionProof.Checkpoint.Envelope = ""
			case "bad checkpoint":
				evidence.VerificationMaterial.TlogEntries[0].InclusionProof.Checkpoint.Envelope += "wrong"
			case "missing SET":
				evidence.VerificationMaterial.TlogEntries[0].InclusionPromise = nil
			case "empty SET":
				evidence.VerificationMaterial.TlogEntries[0].InclusionPromise.SignedEntryTimestamp = nil
			case "bad SET":
				evidence.VerificationMaterial.TlogEntries[0].InclusionPromise.SignedEntryTimestamp[0] ^= 1
			case "second entry missing proof", "second entry missing checkpoint", "second entry missing SET":
				second := proto.CloneOf(evidence.VerificationMaterial.TlogEntries[0])
				switch name {
				case "second entry missing proof":
					second.InclusionProof = nil
				case "second entry missing checkpoint":
					second.InclusionProof.Checkpoint = nil
				case "second entry missing SET":
					second.InclusionPromise = nil
				}
				evidence.VerificationMaterial.TlogEntries = append(evidence.VerificationMaterial.TlogEntries, second)
			case "tampered payload", "tampered both payloads":
				var envelope Envelope
				require.NoError(t, json.Unmarshal(files[EnvelopePath], &envelope))
				payload, err := base64.StdEncoding.DecodeString(envelope.Payload)
				require.NoError(t, err)
				envelope.Payload = base64.StdEncoding.EncodeToString(append(payload, ' '))
				files[EnvelopePath], err = json.Marshal(envelope)
				require.NoError(t, err)
				if name == "tampered both payloads" {
					evidence.GetDsseEnvelope().Payload = append(payload, ' ')
				}
			case "tampered terminal":
				path := bundle.Statement.Predicate.Outcome.Artifact.Path
				files[path] = append(bytes.Clone(files[path]), ' ')
			case "substituted evidence":
				other, _, _, _ := fakeKeyless(t)
				substitute, err := Generate(t.Context(), fixture.input, other)
				require.NoError(t, err)
				files[SigstoreEvidencePath] = substitute.Files[SigstoreEvidencePath]
			}
			if name != "missing evidence" && name != "substituted evidence" {
				files[SigstoreEvidencePath], err = protojson.Marshal(&evidence)
				require.NoError(t, err)
			}
			r := verifyFiles(t, files, Options{Verifier: verifier})
			require.Equal(t, "failed", r.Status, "%+v", r)
			if name == "tampered terminal" {
				require.Equal(t, "passed", failure(r, "signature").Status)
				require.Equal(t, "failed", failure(r, "outcome").Status)
			} else {
				require.Equal(t, "failed", failure(r, "signature").Status)
				if name != "missing evidence" {
					require.Equal(t, "signature_invalid", failure(r, "signature").Code)
				}
				require.Nil(t, r.Predicate, "unverified claims must not appear as verified evidence")
			}
		})
	}
	// A fully scoped regex is an alternative-valid policy.
	regex, err := NewKeylessVerifier(trust, "", `^https://github\.com/example/waza/\.github/workflows/sign\.yml@refs/heads/main$`, testOIDCIssuer)
	require.NoError(t, err)
	require.Equal(t, "verified", verifyFiles(t, bundle.Files, Options{Verifier: regex}).Status)
}

func TestKeylessRejectsIncompleteEvidenceAtGeneration(t *testing.T) {
	for name, mutate := range map[string]func(*protobundle.Bundle){
		"legacy media type": func(b *protobundle.Bundle) {
			b.MediaType = "application/vnd.dev.sigstore.bundle+json;version=0.1"
		},
		"missing proof": func(b *protobundle.Bundle) {
			b.VerificationMaterial.TlogEntries[0].InclusionProof = nil
		},
		"missing checkpoint": func(b *protobundle.Bundle) {
			b.VerificationMaterial.TlogEntries[0].InclusionProof.Checkpoint = nil
		},
		"missing SET": func(b *protobundle.Bundle) {
			b.VerificationMaterial.TlogEntries[0].InclusionPromise = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			signer, _, _, rekor := fakeKeyless(t)
			rekor.mutate = mutate
			bundle, err := Generate(t.Context(), newFixture(t).input, signer)
			require.ErrorIs(t, err, ErrSignerUnavailable)
			require.Nil(t, bundle)
		})
	}
}

func TestKeylessTrustPolicyRequired(t *testing.T) {
	_, trust, _, _ := fakeKeyless(t)
	for _, test := range []struct{ identity, regexp, issuer string }{
		{"", "", testOIDCIssuer}, {testWorkflowIdentity, "", ""},
		{testWorkflowIdentity, "^.*$", testOIDCIssuer}, {"", ".*", testOIDCIssuer},
		{"", "^[invalid$", testOIDCIssuer},
	} {
		_, err := NewKeylessVerifier(trust, test.identity, test.regexp, test.issuer)
		require.Error(t, err)
	}
	_, err := NewKeylessVerifier(nil, testWorkflowIdentity, "", testOIDCIssuer)
	require.Error(t, err)
}

func TestKeylessSigningTrustAdmission(t *testing.T) {
	for _, name := range []string{"matching", "no CA", "no log", "empty"} {
		t.Run(name, func(t *testing.T) {
			signer, trustJSON, fulcio, rekor := fakeKeyless(t)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(trustJSON, &fields))
			if name == "no CA" || name == "empty" {
				fields["certificateAuthorities"] = json.RawMessage("[]")
			}
			if name == "no log" || name == "empty" {
				fields["tlogs"] = json.RawMessage("[]")
			}
			trustJSON, err := json.Marshal(fields)
			require.NoError(t, err)
			trust, err := root.NewTrustedRootFromJSON(trustJSON)
			require.NoError(t, err, "the negative control must still be a correctly typed root")
			created, err := NewKeylessSigner(trustJSON)
			if name == "matching" {
				require.NoError(t, err)
				require.NotNil(t, created)
			} else {
				require.ErrorIs(t, err, ErrSignerUnavailable)
				require.ErrorContains(t, err, "at least one Fulcio CA and one Rekor log")
				require.Nil(t, created)
				_, err = NewKeylessVerifier(trustJSON, testWorkflowIdentity, "", testOIDCIssuer)
				require.NoError(t, err, "signing admission must not tighten offline root parsing")
			}
			signer.options.TrustedRoot = trust
			tokenCalls := 0
			signer.token = func(context.Context) (string, error) {
				tokenCalls++
				return "fake-oidc-token", nil
			}
			bundle, err := Generate(t.Context(), newFixture(t).input, signer)
			if name == "matching" {
				require.NoError(t, err)
				require.NotNil(t, bundle)
				require.Equal(t, 1, tokenCalls)
				require.Equal(t, 1, fulcio.calls)
				require.Equal(t, 1, rekor.calls)
			} else {
				require.ErrorIs(t, err, ErrSignerUnavailable)
				require.ErrorContains(t, err, "at least one Fulcio CA and one Rekor log")
				require.Nil(t, bundle)
				require.Zero(t, tokenCalls)
				require.Zero(t, fulcio.calls)
				require.Zero(t, rekor.calls)
			}
		})
	}
}

func TestGitHubOIDCTokenRequest(t *testing.T) {
	for _, name := range []string{"success", "denied", "empty token", "oversized", "redirect"} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				require.Equal(t, "sigstore", r.URL.Query().Get("audience"))
				require.Equal(t, "existing", r.URL.Query().Get("query"))
				require.Equal(t, "Bearer fake-request-secret", r.Header.Get("Authorization"))
				switch name {
				case "denied":
					http.Error(w, "fake-request-secret", http.StatusForbidden)
				case "empty token":
					_, _ = fmt.Fprint(w, `{"value":""}`)
				case "oversized":
					_, _ = fmt.Fprint(w, strings.Repeat("x", maxOIDCResponseBytes+1))
				case "redirect":
					w.Header().Set("Location", "/redirected")
					w.WriteHeader(http.StatusFound)
				default:
					_, _ = fmt.Fprint(w, `{"value":"fake-oidc-token"}`)
				}
			}))
			defer server.Close()
			client := server.Client()
			baseTransport := client.Transport
			target, err := url.Parse(server.URL)
			require.NoError(t, err)
			client.Transport = tokenTransport(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "oidc.actions.githubusercontent.com", r.URL.Hostname())
				redirected := r.Clone(r.Context())
				redirected.URL.Host = target.Host
				return baseTransport.RoundTrip(redirected)
			})
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			env := map[string]string{"GITHUB_ACTIONS": "true", "ACTIONS_ID_TOKEN_REQUEST_URL": "https://oidc.actions.githubusercontent.com?query=existing", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "fake-request-secret"}
			token, err := requestGithubOIDCToken(t.Context(), func(key string) string { return env[key] }, client)
			require.Equal(t, 1, requests)
			if name == "success" {
				require.NoError(t, err)
				require.Equal(t, "fake-oidc-token", token)
			} else {
				require.ErrorIs(t, err, ErrSignerUnavailable)
				require.NotContains(t, err.Error(), "fake-request-secret")
				require.Empty(t, token)
			}
		})
	}
}

type tokenTransport func(*http.Request) (*http.Response, error)

func (f tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestKeylessGenerateOIDCContextError(t *testing.T) {
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			signer, _, fulcio, rekor := fakeKeyless(t)
			input := newFixture(t).input
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				const secret = "fake-request-secret"
				env := map[string]string{
					"GITHUB_ACTIONS": "true", "ACTIONS_ID_TOKEN_REQUEST_URL": "https://oidc.actions.githubusercontent.com",
					"ACTIONS_ID_TOKEN_REQUEST_TOKEN": secret,
				}
				calls := 0
				client := &http.Client{Transport: tokenTransport(func(req *http.Request) (*http.Response, error) {
					calls++
					require.NoError(t, req.Context().Err())
					require.Equal(t, "Bearer "+secret, req.Header.Get("Authorization"))
					if errors.Is(want, context.Canceled) {
						cancel()
					}
					<-req.Context().Done()
					require.ErrorIs(t, req.Context().Err(), want)
					return nil, fmt.Errorf("transport detail %s: %w", secret, req.Context().Err())
				})}
				signer.token = func(ctx context.Context) (string, error) {
					return requestGithubOIDCToken(ctx, func(key string) string { return env[key] }, client)
				}

				bundle, err := Generate(ctx, input, signer)
				require.Equal(t, 1, calls)
				require.Nil(t, bundle)
				require.Zero(t, fulcio.calls)
				require.Zero(t, rekor.calls)
				require.ErrorIs(t, err, ErrSignerUnavailable)
				require.NotContains(t, err.Error(), secret)
				require.ErrorIs(t, err, want)
			})
		})
	}
}

type tokenBody struct{ *strings.Reader }

func (tokenBody) Close() error { return errors.New("private-close-detail") }

func TestGitHubOIDCResponseCloseFailure(t *testing.T) {
	client := &http.Client{Transport: tokenTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: tokenBody{strings.NewReader(`{"value":"fake-oidc-token"}`)}}, nil
	})}
	env := map[string]string{"GITHUB_ACTIONS": "true", "ACTIONS_ID_TOKEN_REQUEST_URL": "https://oidc.actions.githubusercontent.com", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "fake-secret"}
	token, err := requestGithubOIDCToken(t.Context(), func(key string) string { return env[key] }, client)
	require.ErrorIs(t, err, ErrSignerUnavailable)
	require.Empty(t, token)
	require.NotContains(t, err.Error(), "private-close-detail")
}

func TestGitHubOIDCRejectsUntrustedEndpoints(t *testing.T) {
	client := &http.Client{Transport: tokenTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("OIDC credentials sent to an untrusted endpoint")
		return nil, errors.New("unexpected network")
	})}
	for _, endpoint := range []string{
		"http://oidc.actions.githubusercontent.com",
		"https://attacker.example",
		"https://oidc.actions.githubusercontent.com.attacker.example",
		"https://oidc.actions.githubusercontent.com:444",
		"https://secret@oidc.actions.githubusercontent.com",
	} {
		env := map[string]string{"GITHUB_ACTIONS": "true", "ACTIONS_ID_TOKEN_REQUEST_URL": endpoint, "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "fake-secret"}
		_, err := requestGithubOIDCToken(t.Context(), func(key string) string { return env[key] }, client)
		require.ErrorIs(t, err, ErrSignerUnavailable)
		require.NotContains(t, err.Error(), "fake-secret")
	}
}

func TestGitHubOIDCRejectsRedirects(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.actions.githubusercontent.com")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "fake-request-secret")
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, target := range []string{
			"http://oidc.actions.githubusercontent.com/redirected",
			"https://attacker.oidc.actions.githubusercontent.com/redirected",
			"https://attacker.example/redirected",
		} {
			t.Run(fmt.Sprintf("%d/%s", status, target), func(t *testing.T) {
				requests := 0
				original := http.DefaultTransport
				http.DefaultTransport = tokenTransport(func(request *http.Request) (*http.Response, error) {
					requests++
					require.Equal(t, "https://oidc.actions.githubusercontent.com?audience=sigstore", request.URL.String())
					require.Equal(t, "Bearer fake-request-secret", request.Header.Get("Authorization"))
					return &http.Response{
						StatusCode: status, Header: http.Header{"Location": []string{target}},
						Body: http.NoBody, Request: request,
					}, nil
				})
				t.Cleanup(func() { http.DefaultTransport = original })
				token, err := githubOIDCToken(t.Context())
				require.ErrorIs(t, err, ErrSignerUnavailable)
				require.NotContains(t, err.Error(), "fake-request-secret")
				require.Empty(t, token)
				require.Equal(t, 1, requests, "the production OIDC client must not follow redirects")
			})
		}
	}
}

func TestKeylessFulcioRedirectPolicy(t *testing.T) {
	type redirectCase struct {
		name      string
		locations []string
		allowed   bool
	}
	cases := []redirectCase{
		{"ordinary", nil, true},
		{"relative", []string{"/redirected"}, true},
		{"same origin", []string{"https://fulcio.sigstore.dev/redirected"}, true},
		{"explicit default port", []string{"https://fulcio.sigstore.dev:443/redirected"}, true},
		{"downgrade", []string{"http://fulcio.sigstore.dev/redirected"}, false},
		{"subdomain", []string{"https://attacker.fulcio.sigstore.dev/redirected"}, false},
		{"different port", []string{"https://fulcio.sigstore.dev:444/redirected"}, false},
		{"different host", []string{"https://attacker.example/redirected"}, false},
		{"credentials", []string{"https://fake-secret@fulcio.sigstore.dev/redirected"}, false},
		{"later downgrade", []string{"/redirected", "http://fulcio.sigstore.dev/final"}, false},
	}
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%d/%s", status, tc.name), func(t *testing.T) {
				signer, trust, fulcio, rekor := fakeKeyless(t)
				input := newFixture(t).input
				certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fulcio.cert.Raw}))
				response, err := json.Marshal(map[string]any{
					"signedCertificateDetachedSct": map[string]any{
						"chain": map[string]any{"certificates": []string{certificate}},
					},
				})
				require.NoError(t, err)
				type observedRequest struct {
					URL           string
					Method        string
					Authorization string
					Body          string
				}
				var requests []observedRequest
				signer.options.CertificateProvider = &keylessFulcio{
					baseURL: "https://fulcio.sigstore.dev",
					transport: tokenTransport(func(request *http.Request) (*http.Response, error) {
						var body []byte
						if request.Body != nil {
							body, err = io.ReadAll(request.Body)
							require.NoError(t, err)
							require.NoError(t, request.Body.Close())
						}
						requests = append(requests, observedRequest{
							request.URL.String(), request.Method, request.Header.Get("Authorization"), string(body),
						})
						if len(requests) <= len(tc.locations) {
							return &http.Response{
								StatusCode: status, Header: http.Header{"Location": []string{tc.locations[len(requests)-1]}},
								Body: http.NoBody, Request: request,
							}, nil
						}
						return &http.Response{
							StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response)), Request: request,
						}, nil
					}),
				}
				token := "fake." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"local-test"}`)) + ".fake-secret"
				signer.token = func(context.Context) (string, error) { return token, nil }
				bundle, err := Generate(t.Context(), input, signer)
				if !tc.allowed {
					require.Len(t, requests, len(tc.locations), "unsafe redirect reached the transport: %+v", requests)
					require.ErrorIs(t, err, ErrSignerUnavailable)
					require.NotContains(t, err.Error(), token)
					require.NotContains(t, err.Error(), "fake-secret")
					require.Nil(t, bundle)
					require.Zero(t, rekor.calls)
					return
				}
				require.NoError(t, err)
				require.Len(t, requests, len(tc.locations)+1)
				for i, request := range requests {
					require.Equal(t, "Bearer "+token, request.Authorization)
					require.NotContains(t, request.Body, token, "Fulcio uses the ID token in the header, not the JSON body")
					if i == 0 || status == 307 || status == 308 {
						require.Equal(t, http.MethodPost, request.Method)
						require.JSONEq(t, requests[0].Body, request.Body)
					} else {
						require.Equal(t, http.MethodGet, request.Method)
						require.Empty(t, request.Body)
					}
				}
				require.Equal(t, 1, rekor.calls)
				verifier, err := NewKeylessVerifier(trust, testWorkflowIdentity, "", testOIDCIssuer)
				require.NoError(t, err)
				report := verifyFiles(t, bundle.Files, Options{Verifier: verifier})
				require.Equal(t, "verified", report.Status, "%+v", report.Failures())
			})
		}
	}
}

func TestKeylessRekorRedirectDoesNotCarryOIDCToken(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			signer, _, fulcio, _ := fakeKeyless(t)
			input := newFixture(t).input
			type observedRequest struct {
				plaintext     bool
				method        string
				path          string
				authorization string
				body          []byte
				readError     error
			}
			requests := make(chan observedRequest, 2)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				requests <- observedRequest{true, request.Method, request.URL.Path, request.Header.Get("Authorization"), body, err}
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer target.Close()
			source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				requests <- observedRequest{false, request.Method, request.URL.Path, request.Header.Get("Authorization"), body, err}
				w.Header().Set("Location", target.URL)
				w.WriteHeader(status)
			}))
			defer source.Close()
			pool := x509.NewCertPool()
			pool.AddCert(source.Certificate())
			client, err := rekorclient.GetRekorClient(source.URL,
				rekorclient.WithTLSConfig(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}),
				rekorclient.WithRetryCount(0),
			)
			require.NoError(t, err)
			signer.options.TransparencyLogs = []sign.Transparency{sign.NewRekor(&sign.RekorOptions{
				BaseURL: source.URL, Version: 1, Timeout: keylessRequestTimeout, Client: client.Entries,
			})}
			bundle, err := Generate(t.Context(), input, signer)
			require.ErrorIs(t, err, ErrSignerUnavailable, "the fake destination intentionally returns no log evidence")
			require.Nil(t, bundle)
			require.Equal(t, 1, fulcio.calls)
			require.Len(t, requests, 2, "both HTTPS and redirected plaintext requests must be exercised")
			initial, redirected := <-requests, <-requests
			require.False(t, initial.plaintext)
			require.True(t, redirected.plaintext)
			require.Equal(t, http.MethodPost, initial.method)
			require.Equal(t, "/api/v1/log/entries", initial.path)
			require.NotEmpty(t, initial.body)
			var proposed struct {
				Kind string `json:"kind"`
			}
			require.NoError(t, json.Unmarshal(initial.body, &proposed))
			require.Equal(t, "dsse", proposed.Kind)
			for _, request := range []observedRequest{initial, redirected} {
				require.NoError(t, request.readError)
				require.Empty(t, request.authorization)
				require.NotContains(t, string(request.body), "fake-oidc-token")
			}
			if status == 307 || status == 308 {
				require.Equal(t, http.MethodPost, redirected.method)
				require.JSONEq(t, string(initial.body), string(redirected.body))
			} else {
				require.Equal(t, http.MethodGet, redirected.method)
				require.Empty(t, redirected.body)
			}
		})
	}
}

func TestKeylessSignerConcurrentReuse(t *testing.T) {
	signer, trust, _, _ := fakeKeyless(t)
	verifier, err := NewKeylessVerifier(trust, testWorkflowIdentity, "", testOIDCIssuer)
	require.NoError(t, err)
	f := newFixture(t)
	type result struct {
		bundle *Bundle
		err    error
	}
	results := make(chan result, 3)
	var group sync.WaitGroup
	for i := range 3 {
		group.Go(func() {
			input := f.input
			input.WazaVersion = fmt.Sprintf("0.42.%d", i)
			bundle, err := Generate(t.Context(), input, signer)
			results <- result{bundle, err}
		})
	}
	group.Wait()
	close(results)
	seen := map[string]bool{}
	for result := range results {
		require.NoError(t, result.err)
		report := verifyFiles(t, result.bundle.Files, Options{Verifier: verifier})
		require.Equal(t, "verified", report.Status, "%+v", report.Failures())
		require.False(t, seen[report.Predicate.Waza.Version])
		seen[report.Predicate.Waza.Version] = true
	}
	require.Len(t, seen, 3)
}

type observedSigningContext struct {
	context.Context
	doneCalled     chan struct{}
	deadlineCalled chan struct{}
}

func (c *observedSigningContext) Done() <-chan struct{} {
	select {
	case c.doneCalled <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func (c *observedSigningContext) Deadline() (time.Time, bool) {
	select {
	case c.deadlineCalled <- struct{}{}:
	default:
	}
	return c.Context.Deadline()
}

func TestKeylessSignerTimeoutStartsAfterQueue(t *testing.T) {
	signer, _, fulcio, rekor := fakeKeyless(t)
	input := newFixture(t).input
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observed := &observedSigningContext{
		Context: ctx, doneCalled: make(chan struct{}, 1), deadlineCalled: make(chan struct{}, 1),
	}
	signer.gate <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, err := Generate(observed, input, signer)
		done <- err
	}()
	select {
	case <-observed.doneCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("signer did not start waiting for the gate")
	}
	select {
	case <-observed.deadlineCalled:
		t.Fatal("signer started its timeout before acquiring the gate")
	default:
	}
	<-signer.gate
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("signer did not finish after acquiring the gate")
	}
	select {
	case <-observed.deadlineCalled:
	default:
		t.Fatal("signer did not start its timeout after acquiring the gate")
	}
	require.Equal(t, 1, fulcio.calls)
	require.Equal(t, 1, rekor.calls)
}

func TestKeylessSignerCanceledQueuedCall(t *testing.T) {
	signer, _, fulcio, rekor := fakeKeyless(t)
	input := newFixture(t).input
	entered, release := make(chan struct{}), make(chan struct{})
	firstContext, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	tokenCalls := 0
	signer.token = func(ctx context.Context) (string, error) {
		tokenCalls++
		if tokenCalls == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "fake-oidc-token", nil
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := Generate(firstContext, input, signer)
		firstDone <- err
	}()
	<-entered
	queuedContext, cancelQueued := context.WithCancel(t.Context())
	defer cancelQueued()
	queuedDone := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := Generate(queuedContext, input, signer)
		queuedDone <- err
	}()
	<-started
	cancelQueued()
	select {
	case err := <-queuedDone:
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, ErrSignerUnavailable)
	case <-time.After(2 * time.Second):
		cancelFirst()
		if err := <-firstDone; err != nil {
			t.Logf("active signer cleanup returned an error: %v", err)
		}
		if err := <-queuedDone; err != nil {
			t.Logf("queued signer cleanup returned an error: %v", err)
		}
		t.Fatal("canceled caller remained queued behind the active signer")
	}
	close(release)
	require.NoError(t, <-firstDone, "canceling a queued caller must not cancel the active caller")
	_, err := Generate(t.Context(), input, signer)
	require.NoError(t, err, "the signer must remain usable after cancellation")
	require.Equal(t, 2, tokenCalls)
	require.Equal(t, 2, fulcio.calls)
	require.Equal(t, 2, rekor.calls)
}

func TestKeylessGeneratePreservesOIDCCancellation(t *testing.T) {
	signer, _, fulcio, rekor := fakeKeyless(t)
	input := newFixture(t).input
	signer.token = githubOIDCToken
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.actions.githubusercontent.com")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "fake-request-secret")

	originalTransport := http.DefaultTransport
	entered := make(chan struct{})
	http.DefaultTransport = tokenTransport(func(request *http.Request) (*http.Response, error) {
		close(entered)
		<-request.Context().Done()
		return nil, request.Context().Err()
	})
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		bundle, err := Generate(ctx, input, signer)
		if bundle != nil {
			done <- errors.New("canceled OIDC acquisition emitted a bundle")
			return
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("OIDC request did not start")
	}
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrSignerUnavailable)
		require.ErrorIs(t, err, context.Canceled)
		require.NotContains(t, err.Error(), "fake-request-secret")
	case <-time.After(2 * time.Second):
		t.Fatal("canceled OIDC acquisition did not stop")
	}
	require.Zero(t, fulcio.calls)
	require.Zero(t, rekor.calls)
}

func TestKeylessSignerCancelsFulcioRequest(t *testing.T) {
	signer, _, fulcio, rekor := fakeKeyless(t)
	input := newFixture(t).input
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fulcio.cert.Raw}))
	response, err := json.Marshal(map[string]any{
		"signedCertificateDetachedSct": map[string]any{
			"chain": map[string]any{"certificates": []string{certificate}},
		},
	})
	require.NoError(t, err)
	entered := make(chan *http.Request, 1)
	testContext := t.Context()
	calls := 0
	signer.options.CertificateProvider = &keylessFulcio{
		baseURL: "https://fulcio.sigstore.dev",
		transport: tokenTransport(func(request *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				entered <- request
				select {
				case <-request.Context().Done():
					return nil, request.Context().Err()
				case <-testContext.Done():
					return nil, testContext.Err()
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response))}, nil
		}),
	}
	token := "fake." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"local-test"}`)) + ".fake-secret"
	signer.token = func(context.Context) (string, error) { return token, nil }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		bundle, err := Generate(ctx, input, signer)
		if bundle != nil {
			done <- errors.New("canceled signing emitted a bundle")
			return
		}
		done <- err
	}()
	request := <-entered
	require.Equal(t, "https://fulcio.sigstore.dev/api/v2/signingCert", request.URL.String())
	require.Equal(t, "Bearer "+token, request.Header.Get("Authorization"))
	require.NoError(t, request.Context().Err())
	deadline, ok := request.Context().Deadline()
	require.True(t, ok, "the context-bound request must retain its timeout")
	require.Greater(t, time.Until(deadline), time.Duration(0))
	require.LessOrEqual(t, time.Until(deadline), keylessRequestTimeout)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, ErrSignerUnavailable)
		require.NotContains(t, err.Error(), token)
	case <-time.After(2 * time.Second):
		t.Fatal("Fulcio request did not abort on cancellation")
	}
	require.Equal(t, 1, calls)
	require.Zero(t, rekor.calls)
	bundle, err := Generate(t.Context(), input, signer)
	require.NoError(t, err, "the next call must use a fresh Fulcio context")
	require.NotNil(t, bundle)
	require.Equal(t, 2, calls)
	require.Equal(t, 1, rekor.calls)
}

func TestKeylessUnavailableBeforeSigning(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
	token, err := githubOIDCToken(t.Context())
	require.Empty(t, token)
	require.ErrorIs(t, err, ErrSignerUnavailable)
	signer, _, _, _ := fakeKeyless(t)
	fixture := newFixture(t)
	signer.token = githubOIDCToken
	_, err = Generate(t.Context(), fixture.input, signer)
	require.ErrorIs(t, err, ErrSignerUnavailable)
	// Invalid execution inputs must be rejected before requesting OIDC.
	signer.token = func(context.Context) (string, error) { t.Fatal("invalid input requested OIDC"); return "", nil }
	fixture.input.Request = bytes.Repeat([]byte("invalid"), 2)
	_, err = Generate(t.Context(), fixture.input, signer)
	require.Error(t, err)
}
