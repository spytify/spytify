package cable

import "testing"

func TestABuildWithoutThePackageOffersNothing(t *testing.T) {
	if Offered() {
		t.Error("offered with no setup in the build")
	}
}
