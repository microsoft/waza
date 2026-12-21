package provenance

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	"github.com/sigstore/rekor/pkg/generated/models"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/sign"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/tlog"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

const frozenKeylessV130 = "testdata/keyless-sigstore-go-v1.3.0"

func readBundleTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)], err = os.ReadFile(path)
		return err
	}))
	require.NotEmpty(t, files)
	return files
}

// The frozen bundle was produced by sigstore-go v1.3.0 before the upgrade, so
// this proves previously published keyless provenance still verifies offline.
func TestKeylessVerifiesFrozenSigstoreGoV130Bundle(t *testing.T) {
	trust, err := os.ReadFile(filepath.Join(frozenKeylessV130, "trusted_root.json"))
	require.NoError(t, err)
	verifier, err := NewKeylessVerifier(trust, testWorkflowIdentity, "", testOIDCIssuer)
	require.NoError(t, err)
	const keyID = "sha256:f22dab4f86986e63309705bff134f46228f34d03b318e8984d4b132e865b9f61"

	src, closeSrc, err := OpenDir(filepath.Join(frozenKeylessV130, "bundle"))
	require.NoError(t, err)
	report := Verify(src, Options{Verifier: verifier, ExpectImageDigest: testImageDigest, ExpectWazaVersion: "0.42.0"})
	require.NoError(t, closeSrc())
	require.Equal(t, "verified", report.Status, "%+v", report.Failures())
	require.Equal(t, ModeSigstoreKeyless, report.Signer.Mode)
	require.Equal(t, keyID, report.Signer.KeyID)
	require.True(t, report.Signer.Trusted)

	files := readBundleTree(t, filepath.Join(frozenKeylessV130, "bundle"))
	var evidence protobundle.Bundle
	require.NoError(t, protojson.Unmarshal(files[SigstoreEvidencePath], &evidence))
	require.Equal(t, keylessMediaType, evidence.GetMediaType())

	// Verification is bound to log time, not the verifier's clock.
	synctest.Test(t, func(t *testing.T) {
		require.Equal(t, "verified", verifyFiles(t, files, Options{Verifier: verifier}).Status)
		time.Sleep(20 * 365 * 24 * time.Hour)
		require.Equal(t, "verified", verifyFiles(t, files, Options{Verifier: verifier}).Status)
	})

	for _, name := range []string{"bad SET", "bad checkpoint", "tampered payload", "tampered certificate", "tampered terminal", "wrong identity"} {
		t.Run(name, func(t *testing.T) {
			tampered := readBundleTree(t, filepath.Join(frozenKeylessV130, "bundle"))
			var b protobundle.Bundle
			require.NoError(t, protojson.Unmarshal(tampered[SigstoreEvidencePath], &b))
			entry := b.VerificationMaterial.TlogEntries[0]
			v := verifier
			switch name {
			case "bad SET":
				entry.InclusionPromise.SignedEntryTimestamp[0] ^= 1
			case "bad checkpoint":
				entry.InclusionProof.Checkpoint.Envelope += "wrong"
			case "tampered certificate":
				cert := b.VerificationMaterial.GetCertificate()
				require.NotNil(t, cert)
				cert.RawBytes[len(cert.RawBytes)-1] ^= 1
			case "tampered payload":
				var envelope Envelope
				require.NoError(t, json.Unmarshal(tampered[EnvelopePath], &envelope))
				payload, err := base64.StdEncoding.DecodeString(envelope.Payload)
				require.NoError(t, err)
				envelope.Payload = base64.StdEncoding.EncodeToString(append(payload, ' '))
				b.GetDsseEnvelope().Payload = append(payload, ' ')
				tampered[EnvelopePath], err = json.Marshal(envelope)
				require.NoError(t, err)
			case "tampered terminal":
				tampered["artifacts/objects/terminal.json"] = append(tampered["artifacts/objects/terminal.json"], ' ')
			case "wrong identity":
				v, err = NewKeylessVerifier(trust, testWorkflowIdentity+"-wrong", "", testOIDCIssuer)
				require.NoError(t, err)
			}
			tampered[SigstoreEvidencePath], err = protojson.Marshal(&b)
			require.NoError(t, err)
			r := verifyFiles(t, tampered, Options{Verifier: v})
			require.Equal(t, "failed", r.Status, "%+v", r)
			if name == "tampered terminal" {
				require.Equal(t, "passed", failure(r, "signature").Status)
				require.Equal(t, "failed", failure(r, "outcome").Status)
				return
			}
			require.Equal(t, "signature_invalid", failure(r, "signature").Code)
			require.Nil(t, r.Predicate, "unverified claims must not appear as verified evidence")
		})
	}
}

// issuingFulcio issues a certificate for whatever key production signing uses.
type issuingFulcio struct {
	parent *x509.Certificate
	key    crypto.Signer
	calls  atomic.Int32
}

func (f *issuingFulcio) GetCertificate(_ context.Context, key sign.Keypair, opts *sign.CertificateProviderOptions) ([]byte, error) {
	f.calls.Add(1)
	if opts.IDToken != "fake-oidc-token" {
		return nil, errors.New("unexpected token")
	}
	identity, err := url.Parse(testWorkflowIdentity)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(10 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		URIs:            []*url.URL{identity},
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}, Value: []byte(testOIDCIssuer)}},
	}
	return x509.CreateCertificate(rand.Reader, template, f.parent, key.GetPublicKey(), f.key)
}

// decodeProposedDSSE extracts the certificate, envelope and signature from a
// Rekor v1 dsse proposed entry.
func decodeProposedDSSE(body []byte) (*x509.Certificate, *dsse.Envelope, []byte, error) {
	var proposed struct {
		Kind string `json:"kind"`
		Spec struct {
			ProposedContent struct {
				Envelope  string   `json:"envelope"`
				Verifiers [][]byte `json:"verifiers"`
			} `json:"proposedContent"`
		} `json:"spec"`
	}
	var envelope dsse.Envelope
	if json.Unmarshal(body, &proposed) != nil || proposed.Kind != "dsse" || len(proposed.Spec.ProposedContent.Verifiers) != 1 ||
		json.Unmarshal([]byte(proposed.Spec.ProposedContent.Envelope), &envelope) != nil || len(envelope.Signatures) != 1 {
		return nil, nil, nil, errors.New("unexpected proposed entry")
	}
	block, _ := pem.Decode(proposed.Spec.ProposedContent.Verifiers[0])
	if block == nil {
		return nil, nil, nil, errors.New("missing certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, nil, nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(envelope.Signatures[0].Sig)
	if err != nil {
		return nil, nil, nil, err
	}
	envelope.Signatures = []dsse.Signature{{Sig: envelope.Signatures[0].Sig}}
	return cert, &envelope, sig, nil
}

// rekorV1Entry returns a Rekor v1 create-entry response signed by the virtual log.
func rekorV1Entry(virtual *ca.VirtualSigstore, body []byte) (string, []byte, error) {
	cert, envelope, sig, err := decodeProposedDSSE(body)
	if err != nil {
		return "", nil, err
	}
	integrated := time.Now().Unix()
	entry, err := virtual.GenerateTlogEntry(cert, envelope, sig, integrated, false)
	if err != nil {
		return "", nil, err
	}
	tle := entry.TransparencyLogEntry()
	proof, err := virtual.GetInclusionProof(tle.CanonicalizedBody)
	if err != nil {
		return "", nil, err
	}
	encodedBody := base64.StdEncoding.EncodeToString(tle.CanonicalizedBody)
	logID := hex.EncodeToString(tle.LogId.KeyId)
	set, err := virtual.RekorSignPayload(tlog.RekorPayload{Body: encodedBody, IntegratedTime: integrated, LogIndex: tle.LogIndex, LogID: logID})
	if err != nil {
		return "", nil, err
	}
	leaf := sha256.Sum256(append([]byte{0}, tle.CanonicalizedBody...))
	uuid := hex.EncodeToString(leaf[:])
	response, err := json.Marshal(models.LogEntry{uuid: models.LogEntryAnon{
		Body: encodedBody, IntegratedTime: &integrated, LogID: &logID, LogIndex: &tle.LogIndex,
		Verification: &models.LogEntryAnonVerification{InclusionProof: proof, SignedEntryTimestamp: set},
	}})
	return uuid, response, err
}

// rekorV1Server answers the Rekor v1 create-entry API with valid log evidence,
// so the real sigstore-go Rekor client parses a success.
func rekorV1Server(virtual *ca.VirtualSigstore, calls *atomic.Int32) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/log/entries" || r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		uuid, response, err := rekorV1Entry(virtual, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", uuid)
		w.Header().Set("Location", "/api/v1/log/entries/"+uuid)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(response)
	}))
}

// Retains the production ephemeral keypair and sigstore-go Rekor v1 client;
// only the network endpoints are local.
func TestKeylessGenerateVerifyWithEphemeralKeyAndRekorV1Client(t *testing.T) {
	virtual, err := ca.NewVirtualSigstore()
	require.NoError(t, err)
	logs := virtual.RekorLogs()
	for id, log := range logs {
		log.ID, err = hex.DecodeString(id)
		require.NoError(t, err)
	}
	rootCert, rootKey, err := ca.GenerateRootCa()
	require.NoError(t, err)
	intermediate, intermediateKey, err := ca.GenerateFulcioIntermediate(rootCert, rootKey)
	require.NoError(t, err)
	trust, err := root.NewTrustedRoot(root.TrustedRootMediaType01, []root.CertificateAuthority{&root.FulcioCertificateAuthority{
		Root: rootCert, Intermediates: []*x509.Certificate{intermediate}, URI: "https://fulcio.localhost",
	}}, nil, nil, logs)
	require.NoError(t, err)
	trustJSON, err := trust.MarshalJSON()
	require.NoError(t, err)

	created, err := NewKeylessSigner(trustJSON)
	require.NoError(t, err)
	signer, ok := created.(*keylessSigner)
	require.True(t, ok)
	require.IsType(t, &sign.EphemeralKeypair{}, signer.key, "production key must be retained")
	var rekorCalls atomic.Int32
	server := rekorV1Server(virtual, &rekorCalls)
	defer server.Close()
	fulcio := &issuingFulcio{parent: intermediate, key: intermediateKey}
	signer.options.CertificateProvider = fulcio
	signer.options.TransparencyLogs = []sign.Transparency{sign.NewRekor(&sign.RekorOptions{
		BaseURL: server.URL, Version: 1, Timeout: keylessRequestTimeout, Transport: server.Client().Transport,
	})}
	signer.token = func(context.Context) (string, error) { return "fake-oidc-token", nil }

	bundle, err := Generate(t.Context(), newFixture(t).input, signer)
	require.NoError(t, err)
	require.EqualValues(t, 1, fulcio.calls.Load())
	require.EqualValues(t, 1, rekorCalls.Load())

	verifier, err := NewKeylessVerifier(trustJSON, testWorkflowIdentity, "", testOIDCIssuer)
	require.NoError(t, err)
	report := verifyFiles(t, bundle.Files, Options{Verifier: verifier, ExpectImageDigest: testImageDigest})
	require.Equal(t, "verified", report.Status, "%+v", report.Failures())
	require.Equal(t, signer.KeyID(), report.Signer.KeyID)
	require.EqualValues(t, 1, rekorCalls.Load(), "verification must stay offline")

	var evidence protobundle.Bundle
	require.NoError(t, protojson.Unmarshal(bundle.Files[SigstoreEvidencePath], &evidence))
	evidence.VerificationMaterial.TlogEntries[0].InclusionPromise.SignedEntryTimestamp[0] ^= 1
	bundle.Files[SigstoreEvidencePath], err = protojson.Marshal(&evidence)
	require.NoError(t, err)
	r := verifyFiles(t, bundle.Files, Options{Verifier: verifier})
	require.Equal(t, "failed", r.Status)
	require.Equal(t, "signature_invalid", failure(r, "signature").Code)
}
