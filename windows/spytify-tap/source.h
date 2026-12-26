// The output a recording's rate comes from (Source): pickRate chooses it and
// the rate (rate.h, #586) and says both, with the output's kind and state
// (#809) and its bus; sourceChanged says when the recording must start
// again. main.cpp includes this file where these lines were, after what
// they call: processTree, deviceOutput, defaultOutput and treeDevices,
// which internal/capture/tapoutput_windows_test.go gives devices of its own.

#pragma once

#include <windows.h>
#include <mmdeviceapi.h>

#include <atomic>
#include <set>
#include <string>
#include <vector>

#include "output.h"
#include "rate.h"

// Source is the output device a recording's rate comes from. It is never
// freed: the thread that follows it may outlive wmain's return.
struct Source {
  DWORD pid = 0;
  Output device;
  // routed is the device the player was sent to (route.h), empty for none:
  // where it will play, while it plays to none (routedTo).
  std::wstring routed;
  // waitSession, for --wait-session, ends the recording as soon as the
  // player's own process has an audio session, one it had by the time this
  // run started included: spytifyd could not send it to the cable before,
  // and asks again for the next run. A session of another process of its
  // tree does not end it: Windows would still give no output for the
  // player, and the next run would end at once again.
  bool waitSession = false;
  std::wstring defaultAtStart;
  std::atomic<bool> changed{false};
};

// pickRate chooses the rate to record at and the device it comes from
// (rate.h), and says which on stderr.
static DWORD pickRate(Source &s, DWORD given) {
  Output player, byDefault;
  IMMDeviceEnumerator *devices = nullptr;
  HRESULT hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (SUCCEEDED(hr)) {
    hr = defaultOutput(devices, byDefault);
    std::wstring playing;
    std::vector<std::wstring> sessions;
    treeDevices(devices, processTree(s.pid), playing, sessions);
    if (playing.empty()) playing = routedTo(s.routed, sessions);
    std::wstring id = playerDevice(playing, sessions, byDefault.id);
    if (!id.empty()) deviceOutput(devices, id, player);
    devices->Release();
  }
  Rate rate = chooseRate(given, player.rate, byDefault.rate);
  s.device = player.id.empty() ? byDefault : player;
  s.defaultAtStart = byDefault.id;
  unsigned long pid = s.pid;
  switch (rate.from) {
    case RateFrom::Given:
      fprintf(stderr, "spytify-tap: recording %lu at %lu Hz, as --rate asks\n", pid, rate.hz);
      break;
    case RateFrom::Player:
      fprintf(stderr, "spytify-tap: recording %lu at %lu Hz, the mix rate of %s\n", pid, rate.hz, player.name.c_str());
      break;
    case RateFrom::Default:
      fprintf(stderr, "spytify-tap: recording %lu at %lu Hz, the mix rate of %s, the default output\n", pid, rate.hz,
              byDefault.name.c_str());
      break;
    case RateFrom::Fallback:
      fprintf(stderr, "spytify-tap: recording %lu at %lu Hz: no output device gives its mix rate (0x%08lx)\n", pid, rate.hz,
              (unsigned long)hr);
      break;
  }
  if (!s.device.id.empty()) {
    std::string bus = busText(s.device.bus);
    fprintf(stderr, "spytify-tap: the output is %s, %s%s%s\n", kindText(s.device.kind), stateText(s.device.state), bus.empty() ? "" : ", ",
            bus.c_str());
  }
  return rate.hz;
}

// sourceChanged says whether the recording must start again at another
// rate: the player left the device the rate comes from, or that device is
// gone or mixes at another rate now. active says whether the player has an
// active audio session, volume its volume (treeDevices). tree is the
// player's process tree.
static bool sourceChanged(IMMDeviceEnumerator *devices, const Source &s, const std::set<DWORD> &tree, bool &active,
                          float &volume) {
  std::wstring playing;
  std::vector<std::wstring> sessions;
  Output byDefault, now;
  treeDevices(devices, tree, playing, sessions, &volume);
  active = !playing.empty();
  if (s.waitSession && hasSession(devices, s.pid)) {
    fprintf(stderr, "spytify-tap: process %lu has an audio session now\n", (unsigned long)s.pid);
    return true;
  }
  if (!active) playing = routedTo(s.routed, sessions);
  defaultOutput(devices, byDefault);
  if (moved(playing, s.device.id, byDefault.id, s.defaultAtStart)) {
    fprintf(stderr, "spytify-tap: the output device of process %lu changed\n", (unsigned long)s.pid);
    return true;
  }
  if (!s.device.id.empty()) deviceOutput(devices, s.device.id, now);
  if (now.state != s.device.state) {
    fprintf(stderr, "spytify-tap: the output is %s now\n", stateText(now.state));
    return true;
  }
  if (now.rate != s.device.rate) {
    fprintf(stderr, "spytify-tap: %s now mixes at %lu Hz\n", s.device.name.c_str(), (unsigned long)now.rate);
    return true;
  }
  return false;
}
