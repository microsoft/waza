package releasepolicy

import (
	"encoding/json"
	"math"
	"math/big"
	"testing"
)

func assessTestOutcomes(t *testing.T, accept string, margin json.Number, failing Arm) Decision {
	t.Helper()
	p := testPolicy(t, 8)
	p.Design.Accept, p.Design.Margin = accept, margin
	p = sealTestPolicy(t, p)
	receipts := dimensionReceipts(t, p)
	if failing != "" {
		for _, trial := range receipts[failing].Trials {
			*trial.FirstPass, *trial.RetryPass = false, false
		}
	}
	d, err := Assess(p, receipts)
	if err != nil || d.Estimate == nil || d.Lower == nil || d.Upper == nil || d.HalfWidth == nil {
		t.Fatalf("missing statistical interval: %+v err=%v", d, err)
	}
	// Eight equal clusters at alpha .05 with one contrast meet the precision limit.
	want := math.Sqrt(2 * math.Log(40) / 8)
	if math.Abs(*d.HalfWidth-want) > 1e-12 || math.Abs(*d.Lower-(*d.Estimate-want)) > 1e-12 ||
		math.Abs(*d.Upper-(*d.Estimate+want)) > 1e-12 {
		t.Fatalf("estimate=%g interval=[%g, %g] half-width=%g, want radius %g",
			*d.Estimate, *d.Lower, *d.Upper, *d.HalfWidth, want)
	}
	return d
}

func TestAssessDecisionOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, accept string
		margin       json.Number
		failing      Arm
		estimate     float64
		state        string
		accepted     bool
	}{
		{"regression", "noninferiority", "0.01", Candidate, -1, "regression", false},
		{"improvement", "improvement", "0.01", Baseline, 1, "improvement", true},
		{"straddles_margin", "noninferiority", "0.1", Candidate, -1, "inconclusive", false},
		{"improvement_requires_positive_lower", "improvement", "1", "", 0, "inconclusive", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := assessTestOutcomes(t, tc.accept, tc.margin, tc.failing)
			if *d.Estimate != tc.estimate || d.Statistics.State != tc.state || d.Accepted != tc.accepted {
				t.Fatalf("estimate=%g state=%s accepted=%t, want %g %s %t",
					*d.Estimate, d.Statistics.State, d.Accepted, tc.estimate, tc.state, tc.accepted)
			}
		})
	}
}

func TestAssessNoninferiorityAtMargin(t *testing.T) {
	// At zero difference the lower bound is one outward rounding step
	// beyond the negative allocation-only radius. Seal a fresh design at that tie.
	ref := assessTestOutcomes(t, "noninferiority", "1", "")
	margin := new(big.Rat).SetFloat64(math.Nextafter(*ref.HalfWidth, math.Inf(1)))
	d := assessTestOutcomes(t, "noninferiority", json.Number(margin.FloatString(80)), "")
	if *d.Estimate != 0 || new(big.Rat).SetFloat64(-*d.Lower).Cmp(margin) != 0 {
		t.Fatalf("expected exact tie: estimate=%g lower=%g margin=%s", *d.Estimate, *d.Lower, margin)
	}
	if d.Statistics.State != "noninferiority" || !d.Accepted {
		t.Fatalf("noninferiority at the margin: %+v", d)
	}

	// Tightening the exact margin must matter even when the float64 is unchanged.
	tighter := new(big.Rat).Sub(margin, big.NewRat(1, 1_000_000_000_000_000_000))
	d = assessTestOutcomes(t, "noninferiority", json.Number(tighter.FloatString(80)), "")
	if d.Statistics.State != "inconclusive" || d.Accepted {
		t.Fatalf("accepted just outside the margin: %+v", d)
	}
}
