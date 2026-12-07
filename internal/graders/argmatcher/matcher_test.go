package argmatcher

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestMatcherYAMLDecode(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		wantErr  string
		wantKind Kind
	}{
		{name: "equals string", yaml: `{equals: "hello"}`, wantKind: KindEquals},
		{name: "equals number", yaml: `{equals: 42}`, wantKind: KindEquals},
		{name: "equals object", yaml: `{equals: {a: 1, b: 2}}`, wantKind: KindEquals},
		{name: "regex", yaml: `{regex: "^auth"}`, wantKind: KindRegex},
		{name: "contains", yaml: `{contains: "abc"}`, wantKind: KindContains},
		{name: "range gte+lte", yaml: `{range: {gte: 1, lte: 5}}`, wantKind: KindRange},
		{name: "range gt only", yaml: `{range: {gt: 0}}`, wantKind: KindRange},
		{name: "json_schema", yaml: `{json_schema: {type: object, required: [a]}}`, wantKind: KindJSONSchema},

		{name: "empty matcher", yaml: `{}`, wantErr: "empty matcher"},
		{name: "two keys", yaml: `{regex: "a", contains: "b"}`, wantErr: "exactly one matcher kind"},
		{name: "unknown kind", yaml: `{wat: "x"}`, wantErr: "unknown matcher kind"},
		{name: "regex empty", yaml: `{regex: ""}`, wantErr: "non-empty pattern"},
		{name: "regex invalid", yaml: `{regex: "["}`, wantErr: "invalid regex"},
		{name: "contains empty", yaml: `{contains: ""}`, wantErr: "non-empty substring"},
		{name: "range no bounds", yaml: `{range: {}}`, wantErr: "at least one bound"},
		{name: "json_schema empty", yaml: `{json_schema: {}}`, wantErr: "non-empty schema"},
		{name: "json_schema invalid", yaml: `{json_schema: {type: "nonsense"}}`, wantErr: "invalid json_schema"},
		{name: "not a mapping", yaml: `"foo"`, wantErr: "expected mapping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m Matcher
			err := yaml.Unmarshal([]byte(tt.yaml), &m)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if m.Kind != tt.wantKind {
				t.Fatalf("kind = %q, want %q", m.Kind, tt.wantKind)
			}
		})
	}
}

func TestMatcherEquals(t *testing.T) {
	cases := []struct {
		name     string
		expected any
		actual   any
		want     bool
	}{
		{"string match", "hello", "hello", true},
		{"string mismatch", "hello", "world", false},
		{"int vs float", 42, 42.0, true},
		{"object match", map[string]any{"a": 1}, map[string]any{"a": 1.0}, true},
		{"object mismatch", map[string]any{"a": 1}, map[string]any{"a": 2}, false},
		{"nil match", nil, nil, true},
		{"array match", []any{1, 2}, []any{1, 2}, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m := &Matcher{Kind: KindEquals, Equals: tt.expected}
			ok, msg := m.Match(tt.actual)
			if ok != tt.want {
				t.Fatalf("want %v, got %v (%s)", tt.want, ok, msg)
			}
			if msg == "" {
				t.Fatal("expected non-empty message")
			}
		})
	}
}

func TestMatcherExactNumbers(t *testing.T) {
	adjacent := json.Number("9007199254740992")
	exact := json.Number("9007199254740993")

	equals := Matcher{Kind: KindEquals, Equals: exact}
	if ok, _ := equals.Match(exact); !ok {
		t.Fatal("expected exact adjacent integer to match")
	}
	if ok, _ := equals.Match(adjacent); ok {
		t.Fatal("expected adjacent integer to remain distinct")
	}

	regex := Matcher{Kind: KindRegex, Regex: "^9007199254740993$"}
	if err := regex.Compile(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := regex.Match(exact); !ok {
		t.Fatal("expected exact integer token in regex")
	}
}

func TestMatcherYAMLNumberCompatibilityAndPrecision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		actual any
		pass   bool
	}{
		{"decimal", `{equals: 9007199254740993.0}`, json.Number("9007199254740992"), true},
		{"decimal adjacent", `{equals: 9007199254740993.0}`, json.Number("9007199254740993"), false},
		{"nested decimal", `{equals: {count: 9007199254740993.0}}`,
			map[string]any{"count": json.Number("9007199254740992")}, true},
		{"merged decimal", `{equals: {<<: {count: 9007199254740993.0}}}`,
			map[string]any{"count": json.Number("9007199254740992")}, true},
		{"tagged float leading zero", `{equals: !!float 012}`, json.Number("10"), true},
		{"tagged float leading zero near miss", `{equals: !!float 012}`, json.Number("12"), false},
		{"leading plus", `{equals: +1}`, json.Number("1"), true},
		{"leading dot", `{equals: .5}`, json.Number("0.5"), true},
		{"leading zero decimal", `{equals: 00.5}`, json.Number("0.5"), true},
		{"underscore", `{equals: 1_000}`, json.Number("1000"), true},
		{"equals aliased number", `{equals: &n +1}`, json.Number("1"), true},
		{"range leading plus", `{range: {gte: +1}}`, json.Number("1"), true},
		{"range leading dot", `{range: {lte: .5}}`, json.Number("0.5"), true},
		{"range leading zero decimal", `{range: {gte: 00.5}}`, json.Number("0.5"), true},
		{"range underscore", `{range: {gte: 1_000}}`, json.Number("1000"), true},
		{"range aliased bounds", `{range: {gte: &n +1, lte: *n}}`, json.Number("1"), true},
		{"range merged bounds", `{range: {<<: {gte: 1}, lte: 2}}`, json.Number("1"), true},
		{"range merged aliases", `{range: {<<: &bounds {gte: &n +1}, lte: *n}}`, json.Number("1"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			if err := yaml.Unmarshal([]byte(tc.config), &matcher); err != nil {
				t.Fatal(err)
			}
			ok, message := matcher.Match(tc.actual)
			if ok != tc.pass {
				t.Fatalf("want %v, got %v (%s)", tc.pass, ok, message)
			}
		})
	}
}

func TestMatcherYAMLRangeIntegerBoundsStayExact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		actual json.Number
		pass   bool
	}{
		{"gte exact", `{range: {gte: 9007199254740993}}`, json.Number("9007199254740993"), true},
		{"gte adjacent lower", `{range: {gte: 9007199254740993}}`, json.Number("9007199254740992"), false},
		{"gt exact boundary", `{range: {gt: 9007199254740993}}`, json.Number("9007199254740993"), false},
		{"gt adjacent upper", `{range: {gt: 9007199254740993}}`, json.Number("9007199254740994"), true},
		{"lte exact", `{range: {lte: 9007199254740993}}`, json.Number("9007199254740993"), true},
		{"lte adjacent upper", `{range: {lte: 9007199254740993}}`, json.Number("9007199254740994"), false},
		{"lt exact boundary", `{range: {lt: 9007199254740993}}`, json.Number("9007199254740993"), false},
		{"lt adjacent lower", `{range: {lt: 9007199254740993}}`, json.Number("9007199254740992"), true},
		{"ordinary float retains rounded gte", `{range: {gte: 9007199254740993.0}}`, json.Number("9007199254740992"), true},
		{"ordinary float retains rounded lte", `{range: {lte: 9007199254740993.0}}`, json.Number("9007199254740993"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			require.NoError(t, yaml.Unmarshal([]byte(tc.config), &matcher))
			for _, candidate := range []Matcher{matcher, roundTripMatcher(t, matcher)} {
				ok, message := candidate.Match(tc.actual)
				require.Equal(t, tc.pass, ok, message)
			}
		})
	}
}

func TestMatcherYAMLRangeIntegerBoundsCompareNativeFloatExactly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		pass   bool
	}{
		{"lte exact float64 boundary", `{range: {lte: 9223372036854775808}}`, true},
		{"lt exact float64 boundary", `{range: {lt: 9223372036854775808}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			require.NoError(t, yaml.Unmarshal([]byte(tc.config), &matcher))
			ok, message := matcher.Match(float64(1 << 63))
			require.Equal(t, tc.pass, ok, message)
		})
	}
}

func TestMatcherYAMLRangeSpecialFloatBoundsRetainFloatSemantics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		pass   bool
	}{
		{"gte positive infinity rejects finite value", `{range: {gte: .inf}}`, false},
		{"lte positive infinity accepts finite value", `{range: {lte: .inf}}`, true},
		{"gte negative infinity accepts finite value", `{range: {gte: -.inf}}`, true},
		{"lte negative infinity rejects finite value", `{range: {lte: -.inf}}`, false},
		{"gte NaN accepts finite value", `{range: {gte: .nan}}`, true},
		{"gt NaN accepts finite value", `{range: {gt: .nan}}`, true},
		{"lte NaN accepts finite value", `{range: {lte: .nan}}`, true},
		{"lt NaN accepts finite value", `{range: {lt: .nan}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			require.NoError(t, yaml.Unmarshal([]byte(tc.config), &matcher))
			ok, message := matcher.Match(json.Number("0"))
			require.Equal(t, tc.pass, ok, message)
		})
	}
}

func roundTripMatcher(t *testing.T, matcher Matcher) Matcher {
	t.Helper()
	data, err := json.Marshal(matcher)
	require.NoError(t, err)
	var restored Matcher
	require.NoError(t, json.Unmarshal(data, &restored))
	return restored
}

func TestMatcherYAMLRejectsTaggedNumberTypeMismatch(t *testing.T) {
	for _, config := range []string{`{equals: !!int 1.5}`, `{range: {gte: !!int 1.5}}`} {
		var matcher Matcher
		err := yaml.Unmarshal([]byte(config), &matcher)
		if err == nil {
			t.Fatal("expected tagged integer type mismatch to fail")
		}
	}
}

func TestMatcherYAMLRangeCompatibilityControls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		actual any
		pass   bool
	}{
		{"alias near miss", `{range: {gte: &n +1, lte: *n}}`, json.Number("0.5"), false},
		{"plus near miss", `{range: {gte: +1}}`, json.Number("0.999"), false},
		{"leading dot near miss", `{range: {lte: .5}}`, json.Number("0.501"), false},
		{"underscore near miss", `{range: {gte: 1_000}}`, json.Number("999"), false},
		{"merge lower near miss", `{range: {<<: {gte: 1}, lte: 2}}`, json.Number("0.5"), false},
		{"merge upper near miss", `{range: {gte: 1, <<: {lte: 2}}}`, json.Number("3"), false},
		{"merge direct override", `{range: {<<: {gte: 1}, gte: 0}}`, json.Number("0"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			err := yaml.Unmarshal([]byte(tc.config), &matcher)
			if err != nil {
				t.Fatal(err)
			}
			ok, message := matcher.Match(tc.actual)
			if ok != tc.pass {
				t.Fatalf("want %v, got %v (%s)", tc.pass, ok, message)
			}
		})
	}

	var wrapper struct {
		Original Matcher `yaml:"original"`
		Alias    Matcher `yaml:"alias"`
	}
	requireYAML := func(source string) {
		t.Helper()
		if err := yaml.Unmarshal([]byte(source), &wrapper); err != nil {
			t.Fatal(err)
		}
		for _, matcher := range []*Matcher{&wrapper.Original, &wrapper.Alias} {
			if ok, message := matcher.Match(json.Number("1")); !ok {
				t.Fatalf("aliased matcher did not expand: %s", message)
			}
		}
	}
	requireYAML("original: &matcher {range: {gte: 1}}\nalias: *matcher\n")
}

func TestMatcherYAMLRejectsMalformedRangeNumbers(t *testing.T) {
	for _, config := range []string{
		`{range: {gte: "1"}}`,
		`{range: {gte: true}}`,
		`{range: {gte: 1..5}}`,
	} {
		t.Run(config, func(t *testing.T) {
			var matcher Matcher
			err := yaml.Unmarshal([]byte(config), &matcher)
			if err == nil {
				t.Fatal("expected malformed range number to fail")
			}
			if !strings.Contains(err.Error(), "argmatcher range") {
				t.Fatalf("expected range-specific configuration error, got %v", err)
			}
		})
	}
}

func TestMatcherYAMLRejectsCyclicAliases(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
	}{
		{"nested equals", `{equals: {nested: &loop {self: *loop}}}`},
		{"nested sequence", `{equals: [&loop [*loop]]}`},
		{"merged equals", `{equals: {<<: &loop {self: *loop}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			err := yaml.Unmarshal([]byte(tc.config), &matcher)
			if err == nil {
				t.Fatal("expected cyclic alias error")
			}
			if !strings.Contains(err.Error(), "cyclic YAML alias") &&
				!strings.Contains(err.Error(), "anchor") {
				t.Fatalf("expected explicit cyclic alias configuration error, got %v", err)
			}
		})
	}
}

func TestMatcherYAMLRejectsExcessiveAliases(t *testing.T) {
	config := `{equals: [` +
		`&a ["lol"], ` +
		`&b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a], ` +
		`&c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b], ` +
		`&d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c], ` +
		`&e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d], ` +
		`&f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e], ` +
		`&g [*f, *f, *f, *f, *f, *f, *f, *f, *f, *f]` +
		`]}`

	var matcher Matcher
	err := yaml.Unmarshal([]byte(config), &matcher)
	if err == nil {
		t.Fatal("expected excessive alias expansion to fail")
	}
	if !strings.Contains(err.Error(), "alias") {
		t.Fatalf("expected decoder alias-limit error, got %v", err)
	}
}

func TestMatcherRegex(t *testing.T) {
	m := &Matcher{Kind: KindRegex, Regex: "^auth"}
	if err := m.Compile(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Match("auth-login"); !ok {
		t.Fatal("expected match")
	}
	if ok, _ := m.Match("login"); ok {
		t.Fatal("expected no match")
	}
	// non-string value falls back to JSON encoding
	if ok, _ := m.Match(map[string]any{"x": 1}); ok {
		t.Fatal("expected no match for object")
	}
}

func TestMatcherContains(t *testing.T) {
	m := &Matcher{Kind: KindContains, Contains: "hello"}
	if err := m.Compile(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Match("say hello world"); !ok {
		t.Fatal("expected match")
	}
	if ok, _ := m.Match("goodbye"); ok {
		t.Fatal("expected no match")
	}
}

func TestMatcherRange(t *testing.T) {
	f := func(v float64) *float64 {
		number := v
		return &number
	}
	m := &Matcher{Kind: KindRange, Range: &RangeSpec{GTE: f(1), LTE: f(5)}}
	if err := m.Compile(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Match(3); !ok {
		t.Fatal("expected 3 in range")
	}
	if ok, _ := m.Match(0); ok {
		t.Fatal("expected 0 below range")
	}
	if ok, _ := m.Match(6); ok {
		t.Fatal("expected 6 above range")
	}
	if ok, _ := m.Match("not a number"); ok {
		t.Fatal("expected non-numeric rejection")
	}

	// exclusive bounds
	m2 := &Matcher{Kind: KindRange, Range: &RangeSpec{GT: f(0), LT: f(10)}}
	_ = m2.Compile()
	if ok, _ := m2.Match(0); ok {
		t.Fatal("gt boundary should fail")
	}
	if ok, _ := m2.Match(10); ok {
		t.Fatal("lt boundary should fail")
	}
	if ok, _ := m2.Match(5); !ok {
		t.Fatal("5 within exclusive bounds")
	}
}

func TestMatcherJSONSchema(t *testing.T) {
	m := &Matcher{
		Kind: KindJSONSchema,
		JSONSchema: map[string]any{
			"type":     "object",
			"required": []any{"name"},
			"properties": map[string]any{
				"name": map[string]any{"type": "string"},
				"age":  map[string]any{"type": "integer", "minimum": 0},
			},
		},
	}
	if err := m.Compile(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Match(map[string]any{"name": "alice", "age": 30}); !ok {
		t.Fatal("expected valid")
	}
	if ok, _ := m.Match(map[string]any{"age": 30}); ok {
		t.Fatal("expected required-field failure")
	}
	if ok, _ := m.Match(map[string]any{"name": "a", "age": -1}); ok {
		t.Fatal("expected minimum failure")
	}
}

func TestMatcherJSONRoundTrip(t *testing.T) {
	src := `{"regex":"^auth"}`
	var m Matcher
	if err := json.Unmarshal([]byte(src), &m); err != nil {
		t.Fatal(err)
	}
	if m.Kind != KindRegex || m.Regex != "^auth" {
		t.Fatalf("unexpected matcher: %+v", m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != src {
		t.Fatalf("round trip mismatch: got %s want %s", out, src)
	}
}

func TestMatcherJSONRejectsMultipleKinds(t *testing.T) {
	var m Matcher
	err := json.Unmarshal([]byte(`{"regex":"a","contains":"b"}`), &m)
	if err == nil || !strings.Contains(err.Error(), "exactly one matcher kind") {
		t.Fatalf("expected multi-kind error, got %v", err)
	}
}

func TestMatcherZeroValueErrors(t *testing.T) {
	var m Matcher
	ok, msg := m.Match("x")
	if ok || msg == "" {
		t.Fatalf("zero matcher must fail, got ok=%v msg=%q", ok, msg)
	}
}
