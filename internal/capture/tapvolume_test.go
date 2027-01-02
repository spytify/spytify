package capture

import (
	"os/exec"
	"strings"
	"testing"
)

// volumeDriver runs the functions of windows/spytify-tap/volume.h on lines
// read from stdin and prints each answer.
//
// Input format per line:
//
//	pick <defaultDevice> <session>...
//	targets <defaultDevice> <value> <session>...
//
// where each <session> is <deviceId>:<state>:<volume> with state in
// {active, inactive, expired}, and "-" is an empty device id.
const volumeDriver = `#include "volume.h"

#include <cstdio>
#include <iostream>
#include <sstream>

static std::wstring id(const std::string &s) { return s == "-" ? std::wstring() : std::wstring(s.begin(), s.end()); }

static SessionInfo parseSession(const std::string &tok) {
  SessionInfo s;
  size_t p1 = tok.find(':');
  size_t p2 = tok.find(':', p1 + 1);
  s.deviceId = id(tok.substr(0, p1));
  std::string state = tok.substr(p1 + 1, p2 - p1 - 1);
  s.active = (state == "active");
  s.expired = (state == "expired");
  s.volume = std::stof(tok.substr(p2 + 1));
  return s;
}

int main() {
  std::string line;
  while (std::getline(std::cin, line)) {
    std::istringstream in(line);
    std::string op, def, tok;
    in >> op >> def;
    if (op == "pick") {
      std::vector<SessionInfo> sessions;
      while (in >> tok) sessions.push_back(parseSession(tok));
      float v = pickSessionVolume(sessions, id(def));
      char buf[32];
      snprintf(buf, sizeof buf, "%.3f", v);
      std::cout << buf << "\n";
    } else if (op == "targets") {
      float val = 0;
      in >> val;
      std::vector<SessionInfo> sessions;
      while (in >> tok) sessions.push_back(parseSession(tok));
      std::vector<size_t> idx = volumeTargets(sessions, id(def), val);
      if (idx.empty()) {
        std::cout << "-\n";
      } else {
        for (size_t i = 0; i < idx.size(); i++) {
          if (i > 0) std::cout << ",";
          std::cout << idx[i];
        }
        std::cout << "\n";
      }
    } else {
      std::cout << "?\n";
    }
  }
}
`

// Muting an ad must not set an inactive session on an output the player
// already left to 0 %, or that output stays at 0 % in the Volume Mixer if
// the inactive session disappears before the mute ends (#1147).
func TestTapVolumeTargetsOnlyLiveOutputWhenMutingAndRestoresZeroes(t *testing.T) {
	cases := []struct{ name, in, want string }{
		// pickSessionVolume
		{
			"reads the active session, not an earlier inactive session on the output left behind",
			"pick cable cable:inactive:0.0 headset:active:1.0",
			"1.000",
		},
		{
			"reads the active session even when an earlier inactive session is non-zero",
			"pick cable cable:inactive:0.5 headset:active:0.85",
			"0.850",
		},
		{
			"paused, reads the live session on the default output first",
			"pick headset cable:inactive:0.4 headset:inactive:0.9",
			"0.900",
		},
		{
			"paused, falls back to the first live session when none is on the default output",
			"pick speakers cable:inactive:0.4 headset:inactive:0.9",
			"0.400",
		},
		{
			"skips expired sessions when a live session exists",
			"pick cable cable:expired:0.0 headset:inactive:0.75",
			"0.750",
		},
		{
			"returns -1 when no session exists",
			"pick cable",
			"-1.000",
		},

		// volumeTargets when muting (value == 0)
		{
			"muting touches only the active session, leaving an inactive session on the old output untouched",
			"targets cable 0 cable:inactive:1.0 headset:active:1.0",
			"1",
		},
		{
			"muting touches all active sessions and skips inactive and expired ones",
			"targets cable 0 cable:inactive:1.0 headset:active:1.0 usb:active:1.0 old:expired:1.0",
			"1,2",
		},
		{
			"paused, muting touches only the default output, not other inactive outputs",
			"targets headset 0 cable:inactive:1.0 headset:inactive:1.0",
			"1",
		},
		{
			"paused, muting touches only the first live output when none is on the default output",
			"targets speakers 0 cable:inactive:1.0 headset:inactive:1.0",
			"0",
		},
		{
			"muting skips expired sessions even when no live session exists",
			"targets cable 0 cable:expired:1.0",
			"-",
		},

		// volumeTargets when raising or unmuting (value > 0)
		{
			"unmuting restores the active session and any inactive session left at 0 after a mid-ad switch",
			"targets cable 1 headset:inactive:0.0 cable:active:1.0",
			"0,1",
		},
		{
			"unmuting leaves an inactive session on another output alone when it is not at 0",
			"targets cable 1 cable:inactive:0.5 headset:active:0.0",
			"1",
		},
		{
			"paused, raising volume restores the default output and any other inactive session stuck at 0",
			"targets cable 1 headset:inactive:0.0 cable:inactive:0.4 speakers:inactive:0.8",
			"0,1",
		},
		{
			"raising volume skips expired sessions even if at 0",
			"targets cable 1 headset:expired:0.0 cable:active:0.0",
			"1",
		},
		{
			"no sessions gives no targets",
			"targets cable 1",
			"-",
		},
	}

	var in strings.Builder
	for _, c := range cases {
		in.WriteString(c.in + "\n")
	}
	cmd := exec.Command(rateHeaderProgram(t, volumeDriver))
	cmd.Stdin = strings.NewReader(in.String())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(got) != len(cases) {
		t.Fatalf("%d answers for %d cases:\n%s", len(got), len(cases), out)
	}
	for i, c := range cases {
		if g := strings.TrimSpace(got[i]); g != c.want {
			t.Errorf("%s: %q gives %q, want %q", c.name, c.in, g, c.want)
		}
	}
}
