package baselinefailure

import "testing"

func TestDeliberateBaselineFailure(t *testing.T) {
	t.Fatal("fixture baseline failure")
}
