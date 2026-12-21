// Package privacyseed plants distinctive sensitive values in test inputs and
// proves they never reach telemetry, in any common encoding.
package privacyseed

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Values covers the classes usage error telemetry must never carry: machine
// paths on both platforms, credentials, identities, network addresses,
// private repository URLs and user prompts.
var Values = []string{
	`C:\Users\seeded-alice\AppData\secret-eval.yaml`,
	"/home/seeded-alice/.config/secret-eval.yaml",
	"ghp_SEEDEDabcdefghijklmnopqrstuvwxyz0123",
	"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzZWVkZWQtYWxpY2UifQ.c2VlZGVkLXNpZ25hdHVyZQ",
	"seeded.alice@example.com",
	"203.0.113.77",
	"https://github.com/seeded-private-org/seeded-repo",
	"Bearer seeded-provider-token-0123456789",
	`Summarize the "seeded-alice" merger memo and keep it confidential`,
}

// ProviderPayload is a multiline provider response that carries every value.
var ProviderPayload = "HTTP/1.1 401 Unauthorized\nwww-authenticate: Bearer realm=\"copilot\"\n\n" + strings.Join(Values, "\n")

// Leaks returns every seeded or extra value that data holds, raw or encoded.
// Text forms match case-insensitively; base64 forms must match exactly.
func Leaks(data []byte, extra ...string) []string {
	text, lower := string(data), strings.ToLower(string(data))
	var leaks []string
	for _, value := range append(slices.Clone(Values), extra...) {
		forms := jsonForms(value)
		texts := append(slices.Clone(forms), url.QueryEscape(value), url.PathEscape(value))
		if slices.ContainsFunc(texts, func(f string) bool { return strings.Contains(lower, strings.ToLower(f)) }) ||
			slices.ContainsFunc(forms, func(form string) bool {
				return slices.ContainsFunc(base64Cores(form), func(f string) bool { return strings.Contains(text, f) })
			}) {
			leaks = append(leaks, value)
		}
	}
	return leaks
}

// jsonForms returns value raw, JSON-escaped and escaped again, as nested serialized payloads carry it.
func jsonForms(value string) []string {
	forms := []string{value}
	for range 2 {
		quoted, _ := json.Marshal(forms[len(forms)-1])
		forms = append(forms, string(quoted[1:len(quoted)-1]))
	}
	return slices.Compact(forms)
}

// minBase64Core keeps short encoded fragments from matching unrelated text.
const minBase64Core = 8

// base64Cores returns, for each of the three byte alignments a value can have
// inside a larger encoded payload, the characters that encode only its own
// bytes, so a seed is found even when it is not encoded on its own.
func base64Cores(value string) []string {
	var cores []string
	for shift := range 3 {
		// A shifted value shares its first quartet with the preceding bytes.
		start, end := min(shift, 1)*4, 4*((shift+len(value))/3)
		padded := append(make([]byte, shift), value...)
		for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if end-start >= minBase64Core {
				cores = append(cores, encoding.EncodeToString(padded)[start:end])
			}
		}
	}
	return cores
}

// AssertAbsent fails when data holds any seeded or extra value.
func AssertAbsent(t testing.TB, where string, data []byte, extra ...string) {
	t.Helper()
	if leaks := Leaks(data, extra...); len(leaks) > 0 {
		t.Errorf("%s contains seeded values %q", where, leaks)
	}
}
