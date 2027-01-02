package capture

import "testing"

// spytify-tap.exe --set-volume sets the player's audio sessions (volume.h),
// to 0 and back for recorder.mute_ads. Windows keeps a volume set on a
// session for the player on that output, and its next session there starts
// from it, even once the session set is gone. volume_test.cpp gives the
// helper sessions of its own that do the same, on two outputs: the helper
// says each output it set, and sets the outputs named alone, so spytifyd can
// give the volume back to an output gone when the ad ended (#1147).
func TestWindowsTapVolume(t *testing.T) {
	runTapCases(t, buildTapTest(t, "volume_test.cpp"))
}
