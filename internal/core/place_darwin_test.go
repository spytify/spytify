package core

import "testing"

// A folder on the system's disk: fixed, APFS, in no cloud.
func TestPlaceOnMacOS(t *testing.T) {
	f := outputFacts(t.TempDir(), nil, false)
	if f["output.drive"] != "fixed" || f["output.fs"] != "apfs" || f["output.cloud"] != "none" {
		t.Errorf("facts %v", f)
	}
	oneOf(t, f, "output.music", "home", "elsewhere")
}
