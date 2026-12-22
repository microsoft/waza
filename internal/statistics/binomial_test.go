package statistics

import (
	"math"
	"testing"
)

func TestWilsonCI(t *testing.T) {
	tests := []struct {
		name             string
		successes, n     int
		wantLo, wantHi   float64
		wantObservedRate float64
	}{
		// Full-precision reference values preserve display rounding boundaries.
		{"none of three", 0, 3, 0.0, 0.5614970317550455, 0.0},
		{"all of three", 3, 3, 0.43850296824495455, 1.0, 1.0},
		{"two of three", 2, 3, 0.20765960080204765, 0.9385080552796037, 2.0 / 3.0},
		{"one of two", 1, 2, 0.09453120573423074, 0.9054687942657693, 0.5},
		{"half of ten", 5, 10, 0.236593090512564, 0.7634069094874361, 0.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ci := WilsonCI(tt.successes, tt.n, 0.95)
			if math.Abs(ci.Lower-tt.wantLo) > 1e-12 || math.Abs(ci.Upper-tt.wantHi) > 1e-12 {
				t.Errorf("WilsonCI(%d, %d) = [%.17g, %.17g], want [%.17g, %.17g]",
					tt.successes, tt.n, ci.Lower, ci.Upper, tt.wantLo, tt.wantHi)
			}
			if math.Abs(ci.Mean-tt.wantObservedRate) > 1e-9 {
				t.Errorf("Mean = %f, want observed rate %f", ci.Mean, tt.wantObservedRate)
			}
			if ci.ConfidenceLevel != 0.95 || ci.NumBootstraps != 0 {
				t.Errorf("unexpected metadata: %+v", ci)
			}
		})
	}
}

func TestWilsonCI_StaysInUnitIntervalAndNarrowsWithN(t *testing.T) {
	small := WilsonCI(2, 3, 0.95)
	large := WilsonCI(20, 30, 0.95)
	for _, ci := range []ConfidenceInterval{small, large} {
		if ci.Lower < 0 || ci.Upper > 1 || ci.Lower > ci.Mean || ci.Upper < ci.Mean {
			t.Errorf("interval must lie in [0, 1] and contain the observed rate: %+v", ci)
		}
	}
	if large.Upper-large.Lower >= small.Upper-small.Lower {
		t.Errorf("more trials should give a narrower interval: n=3 %+v, n=30 %+v", small, large)
	}
}

func TestWilsonCI_NoTrials(t *testing.T) {
	if ci := WilsonCI(0, 0, 0.95); ci != (ConfidenceInterval{}) {
		t.Errorf("expected zero interval for no trials, got %+v", ci)
	}
}

func TestPassHatK(t *testing.T) {
	tests := []struct {
		name            string
		successes, n, k int
		want            float64
	}{
		{"always passes", 3, 3, 3, 1.0},
		{"never passes", 0, 5, 1, 0.0},
		{"k=1 is the per-trial pass rate", 2, 3, 1, 2.0 / 3.0},
		{"two of three, k=2", 2, 3, 2, 1.0 / 3.0}, // C(2,2)/C(3,2)
		{"two of three, k=3", 2, 3, 3, 0.0},
		{"four of five, k=2", 4, 5, 2, 0.6}, // C(4,2)/C(5,2) = 6/10
		{"k above trials", 3, 3, 4, 0.0},
		{"k below one", 3, 3, 0, 0.0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PassHatK(tt.successes, tt.n, tt.k)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("PassHatK(%d, %d, %d) = %f, want %f", tt.successes, tt.n, tt.k, got, tt.want)
			}
		})
	}
}

func TestPassAtK(t *testing.T) {
	tests := []struct {
		name            string
		successes, n, k int
		want            float64
	}{
		{"always passes", 3, 3, 3, 1.0},
		{"never passes", 0, 5, 5, 0.0},
		{"k=1 is the per-trial pass rate", 2, 3, 1, 2.0 / 3.0},
		{"one of three, k=2", 1, 3, 2, 2.0 / 3.0}, // 1 - C(2,2)/C(3,2)
		{"one of three, k=3", 1, 3, 3, 1.0},
		{"one of five, k=2", 1, 5, 2, 0.4}, // 1 - C(4,2)/C(5,2) = 1 - 6/10
		{"failures fewer than k", 4, 5, 2, 1.0},
		{"k above trials", 3, 3, 4, 0.0},
		{"k below one", 3, 3, 0, 0.0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PassAtK(tt.successes, tt.n, tt.k)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("PassAtK(%d, %d, %d) = %f, want %f", tt.successes, tt.n, tt.k, got, tt.want)
			}
		})
	}
}

func TestPassAtKZeroPassesIsPositiveZero(t *testing.T) {
	for k := 1; k <= 3; k++ {
		if got := PassAtK(0, 3, k); got != 0 || math.Signbit(got) {
			t.Errorf("PassAtK(0, 3, %d) = %g, want +0", k, got)
		}
	}
}

func TestPassAtKKeepsPrecisionNearZero(t *testing.T) {
	// One pass in a million trials is 1e-6 at k=1 and about 2e-6 at k=2; 1 - product would lose digits.
	got := PassAtK(1, 1_000_000, 2)
	if want := 2.0 / 1_000_000; math.Abs(got-want)/want > 1e-13 {
		t.Errorf("PassAtK(1, 1e6, 2) = %g, want %g", got, want)
	}
}

func TestPassAtKAndPassHatKBracketTheCurve(t *testing.T) {
	for n := 1; n <= 12; n++ {
		for c := 0; c <= n; c++ {
			prevAt, prevHat := 0.0, 1.0
			for k := 1; k <= n; k++ {
				at, hat := PassAtK(c, n, k), PassHatK(c, n, k)
				if k == 1 && at != hat {
					t.Fatalf("n=%d c=%d: pass@1 %g != pass^1 %g", n, c, at, hat)
				}
				if at < prevAt-1e-12 || hat > prevHat+1e-12 || hat > at+1e-12 {
					t.Fatalf("n=%d c=%d k=%d: pass@k %g, pass^k %g not ordered", n, c, k, at, hat)
				}
				prevAt, prevHat = at, hat
			}
		}
	}
}
