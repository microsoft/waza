package schemas_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

type faultEntry struct {
	ErrorCode string `json:"error_code"`
	Fault     string `json:"fault"`
	Service   string `json:"service"`
	Hint      string `json:"hint"`
}

func taxonomyCodes(t *testing.T, raw string) []string {
	t.Helper()
	var doc struct {
		Entries []struct {
			ErrorCode string `json:"error_code"`
		}
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	codes := make([]string, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		codes = append(codes, e.ErrorCode)
	}
	return codes
}

// publishedFaults merges the faults lists of taxonomy 1.2 (codes 1.0 through
// 1.2) and taxonomy 1.3 (its own codes).
func publishedFaults(t *testing.T) map[string]faultEntry {
	t.Helper()
	published := map[string]faultEntry{}
	for _, raw := range []string{schemas.UsageErrorTelemetryTaxonomy12JSON, schemas.UsageErrorTelemetryTaxonomy13JSON} {
		var doc struct {
			FaultClasses map[string]string `json:"fault_classes"`
			Faults       []faultEntry      `json:"faults"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		for _, class := range []string{"user", "external", "waza"} {
			require.Contains(t, doc.FaultClasses, class)
		}
		for _, f := range doc.Faults {
			require.NotContains(t, published, f.ErrorCode, "one faults item per code")
			published[f.ErrorCode] = f
		}
	}
	return published
}

// Every code in taxonomies 1.0 through 1.3 has exactly one faults item, and
// every registered code is published with the same fault, service and hint.
// Taxonomy 1.3 stays open until the v0.43.0 cut, so its contract can publish
// a code before the CLI layer that registers it; earlier codes must all be
// registered.
func TestUsageErrorFaultsMatchRegistry(t *testing.T) {
	published := publishedFaults(t)
	var taxonomy []string
	for _, raw := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON,
		schemas.UsageErrorTelemetryTaxonomy12JSON, schemas.UsageErrorTelemetryTaxonomy13JSON} {
		taxonomy = append(taxonomy, taxonomyCodes(t, raw)...)
	}
	require.ElementsMatch(t, taxonomy, slices.Collect(maps.Keys(published)),
		"every taxonomy code has a fault, and no fault names an unknown code")

	registered := map[string]bool{}
	for _, spec := range usagetelemetry.RegisteredErrors() {
		registered[string(spec.Code)] = true
		f, ok := published[string(spec.Code)]
		require.True(t, ok, "registered code %s is not published", spec.Code)
		require.Equal(t, faultEntry{string(spec.Code), string(spec.Fault), spec.Service, spec.Hint}, f)
	}
	open := map[string]bool{}
	for _, code := range taxonomyCodes(t, schemas.UsageErrorTelemetryTaxonomy13JSON) {
		open[code] = true
	}
	for code := range published {
		require.True(t, registered[code] || open[code], "published code %s is not registered", code)
	}
}

// The troubleshooting page lists every code the CLI reports, which is every
// registered code, with its published fault and hint.
func TestTroubleshootingPageListsEveryCode(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "site", "src", "content", "docs", "reference", "errors.mdx"))
	require.NoError(t, err)
	lines := strings.Split(strings.ReplaceAll(string(page), "\r\n", "\n"), "\n")
	codeRow := regexp.MustCompile("^\\| `[a-z0-9_]+` \\| (user|external|waza)( \\(.+\\))? \\| .+ \\|$")
	rows := 0
	for _, line := range lines {
		if codeRow.MatchString(line) {
			rows++
		}
	}
	published := publishedFaults(t)
	registered := usagetelemetry.RegisteredErrors()
	require.Equal(t, len(registered), rows, "one table row per registered code")
	for _, spec := range registered {
		f, ok := published[string(spec.Code)]
		require.True(t, ok, "registered code %s is published", spec.Code)
		fault := f.Fault
		if f.Service != "" {
			fault = fmt.Sprintf("%s (%s)", fault, f.Service)
		}
		require.Contains(t, lines, fmt.Sprintf("| `%s` | %s | %s |", f.ErrorCode, fault, f.Hint))
	}
}
