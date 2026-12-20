package privacyseed

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The detector must catch every form it claims to, or every privacy test
// that relies on it passes vacuously.
func TestLeaksDetectsEveryEncodedForm(t *testing.T) {
	quoted, _ := json.Marshal(map[string]string{"m": ProviderPayload})
	twice, _ := json.Marshal(map[string]string{"body": string(quoted)})
	for _, data := range []string{"x" + Values[0] + "x", strings.ToUpper(Values[0]), url.QueryEscape(Values[6]), url.PathEscape(Values[0])} {
		assert.NotEmpty(t, Leaks([]byte(data)), data)
	}
	assert.Equal(t, Values, Leaks(quoted), "every value, including quoted prompt text, is found JSON-escaped")
	assert.Equal(t, Values, Leaks(twice), "a JSON payload serialized again")
	assert.Equal(t, Values, Leaks([]byte(base64.StdEncoding.EncodeToString(quoted))), "base64 of a JSON payload")
	assert.Equal(t, []string{"dynamic"}, Leaks([]byte("a dynamic value"), "dynamic"))
	assert.Empty(t, Leaks([]byte("unrelated text"), "ab"), "a short value yields no empty encoded form")
	assert.Empty(t, Leaks([]byte(`{"error_code":"run_spec_invalid","command":"run","os":"windows"}`)))
}

// No alignment inside a larger base64 payload, in any alphabet, may hide a seed.
func TestLeaksFindsBase64SeedsAtEveryAlignment(t *testing.T) {
	for _, value := range Values {
		for n := range 6 {
			for _, prefix := range [][]byte{bytes.Repeat([]byte{0xFF}, n), []byte("\x9c\x3b\xe1\x52\x07")[:n]} {
				for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
					encoded := encoding.EncodeToString(slices.Concat(prefix, []byte(value), []byte("\xfe!")))
					assert.Contains(t, Leaks([]byte(encoded)), value, "prefix %x", prefix)
				}
			}
		}
	}
}
