package invoices

import (
	"math"
	"testing"
)

func TestUpperBound95(t *testing.T) {
	// Rule of three (§14.1): all n correct -> roughly 3/n.
	for _, n := range []int64{30, 150, 300, 600} {
		got := UpperBound95(0, n)
		if math.Abs(got-3/float64(n)) > 0.15*3/float64(n) {
			t.Errorf("UpperBound95(0, %d) = %.5f, want about %.5f", n, got, 3/float64(n))
		}
	}
	// "< 0.5% false reads" takes roughly 600 clean files (§14.2).
	if UpperBound95(0, 600) >= 0.0051 || UpperBound95(0, 500) < 0.005 {
		t.Errorf("0/600 should be just under 0.5%%, 0/500 above: %.5f, %.5f", UpperBound95(0, 600), UpperBound95(0, 500))
	}
	// Known value: k=2, n=50 -> Clopper-Pearson one-sided 95% upper bound ~ 0.1206.
	if got := UpperBound95(2, 50); math.Abs(got-0.1206) > 0.002 {
		t.Errorf("UpperBound95(2, 50) = %.4f, want ~0.1206", got)
	}
	if UpperBound95(0, 0) != 1 || UpperBound95(5, 5) != 1 {
		t.Error("degenerate cases should be 1")
	}
}
