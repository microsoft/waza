package privacyseed

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The detector must catch every form it claims to, or every privacy test
// that relies on it passes vacuously.
func TestLeaksDetectsEveryEncodedForm(t *testing.T) {
	quoted, _ := json.Marshal(map[string]string{"m": ProviderPayload})
	twice, _ := json.Marshal(map[string]string{"body": string(quoted)})
	for name, data := range map[string]string{
		"raw": "x" + Values[0] + "x", "upper": strings.ToUpper(Values[0]),
		"query escaped": url.QueryEscape(Values[6]), "path escaped": url.PathEscape(Values[0]),
		"base64":          base64.StdEncoding.EncodeToString([]byte(Values[2])),
		"raw url base64":  base64.RawURLEncoding.EncodeToString([]byte(Values[7])),
		"shifted base64":  base64.StdEncoding.EncodeToString([]byte("x" + Values[0])),
		"multiline shift": base64.URLEncoding.EncodeToString([]byte("a\n" + Values[1] + "\ncd")),
	} {
		assert.NotEmpty(t, Leaks([]byte(data)), name)
	}
	assert.Equal(t, Values, Leaks(quoted), "every value, including quoted prompt text, is found JSON-escaped")
	assert.Equal(t, Values, Leaks(twice), "a JSON payload serialized again")
	assert.Equal(t, Values, Leaks([]byte(base64.StdEncoding.EncodeToString(quoted))), "base64 of a JSON payload")
	assert.Equal(t, []string{"dynamic"}, Leaks([]byte("a dynamic value"), "dynamic"))
	assert.Empty(t, Leaks([]byte("unrelated text"), "ab"), "a short value yields no empty encoded form")
	assert.Empty(t, Leaks([]byte(`{"error_code":"run_spec_invalid","command":"run","os":"windows"}`)))
}
