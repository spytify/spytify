package core

import "testing"

func TestPlaceOnLinux(t *testing.T) {
	f := outputFacts(t.TempDir(), nil, false)
	if f["output.drive"] != "fixed" || f["output.fs"] == "" || f["output.cloud"] != "none" {
		t.Errorf("facts %v", f)
	}
	oneOf(t, f, "output.music", "home", "elsewhere")
}
