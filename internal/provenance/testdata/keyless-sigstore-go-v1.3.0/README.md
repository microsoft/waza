# Frozen sigstore-go v1.3.0 keyless bundle

Produced before the sigstore-go v1.4.2 upgrade, from Waza commit
`881873c15b6da311fe8bf991006c72136c3545b1` (sigstore-go v1.3.0, Rekor v1.6.5).
A temporary test in `internal/provenance` called `fakeKeyless` and
`newFixture`, generated the bundle with `Generate`, verified it, and wrote it
with `Bundle.WriteDir` together with the trusted root.

- `bundle/`: the Waza provenance bundle, including `sigstore.bundle.json`
  (bundle media type v0.3 with a Rekor v1 inclusion proof, checkpoint and
  signed entry timestamp).
- `trusted_root.json`: the throwaway virtual Sigstore root for that bundle.

Signer policy: identity
`https://github.com/example/waza/.github/workflows/sign.yml@refs/heads/main`,
issuer `https://token.actions.githubusercontent.com`. The private keys were
test-only and discarded. These files are exact-byte oracles; do not regenerate
them with a newer sigstore-go.
