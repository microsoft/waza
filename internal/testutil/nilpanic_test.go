package testutil

import (
	"strings"
	"testing"
)

func TestExplicitNilPanicGuard(t *testing.T) {
	const guarded = `package example
func apply(opts ...func()) {
	for _, opt := range opts {
		if opt == nil {
			panic("nil option")
		}
		opt()
	}
}`
	const guard = `if opt == nil {
			panic("nil option")
		}`
	for _, tc := range []struct {
		name, source, wantError string
	}{
		{"explicit panic", guarded, ""},
		{"implicit nil call", strings.Replace(guarded, guard, "", 1), "must explicitly panic"},
		{"check after call", strings.Replace(guarded, guard+"\n\t\topt()", "opt()\n\t\t"+guard, 1), "must explicitly panic"},
		{"wrong variable", strings.Replace(guarded, "opt == nil", "opts == nil", 1), "must explicitly panic"},
		{"missing operation", strings.Replace(guarded, "opt()", "", 1), "operation opt() not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkExplicitNilPanic(tc.source, "apply", "opt", "nil option", "opt()")
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("checkExplicitNilPanic: got %v, want %q", err, tc.wantError)
			}
		})
	}
}
