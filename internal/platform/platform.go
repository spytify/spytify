// Package platform picks the capture and metadata backends of the running
// OS, or the fake player for tests and demos (fake.go), which a build with
// -tags release, as the download's, leaves out.
package platform

// Backends are the OS backends; Logf receives their diagnostics.
type Backends struct {
	Logf func(format string, args ...any)
	// TapHelper is the macOS capture helper path ("" = next to spytifyd).
	TapHelper string
	// MuteOutput reads player.mute_output when a session starts.
	MuteOutput func() bool
	// KeepAwake reads recorder.keep_awake when a session starts, for the
	// macOS capture helper, which keeps the computer awake there.
	KeepAwake func() bool
	// ProtectOutput reads player.protect_output when a session starts, on
	// Windows and Linux; on Windows, StateDir keeps the player's own output
	// meanwhile.
	ProtectOutput func() bool
	StateDir      string
}

func (b Backends) mute() bool { return b.MuteOutput != nil && b.MuteOutput() }

func (b Backends) keepAwake() bool { return b.KeepAwake != nil && b.KeepAwake() }

func (b Backends) logf(format string, args ...any) {
	if b.Logf != nil {
		b.Logf(format, args...)
	}
}
