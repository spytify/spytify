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
  std::wstring defaultAtStart;
  std::atomic<bool> changed{false};
};

// pickRate chooses the rate to record at and the device it comes from
// (rate.h), and says which on stderr, then that device's kind, the
// channels it mixes, and whether it records them in mono or in stereo
// (recordChannels), never with its name, and its endpoint id.
static DWORD pickRate(Source &s, DWORD given) {
  Output player, byDefault;
  IMMDeviceEnumerator *devices = nullptr;
  HRESULT hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (SUCCEEDED(hr)) {
    hr = defaultOutput(devices, byDefault);
    std::wstring playing;
    std::vector<std::wstring> sessions;
    treeDevices(devices, processTree(s.pid), playing, sessions);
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
  if (s.device.channels > 0) {
    unsigned n = s.device.channels;
    fprintf(stderr, "spytify-tap: the output mixes %u channel%s: recording in %s\n", n, n == 1 ? "" : "s",
            recordChannels(n) == 1 ? "mono" : "stereo");
  }
  // With its endpoint id, the window opens the output's page in Windows'
  // Sound settings. spytifyd neither logs it nor keeps it for the health.
  if (!s.device.id.empty()) fprintf(stderr, "spytify-tap: the output's endpoint is %s\n", utf8(s.device.id.c_str()).c_str());
  return rate.hz;
}

// sourceChanged says whether the recording must start again at another
// rate or in other channels: the player left the device the rate comes
// from, or that device is gone, mixes at another rate now, or mixes one
// channel where it mixed more, or the reverse. active says whether the player has an
// active audio session, volume its volume (treeDevices). tree is the
// player's process tree.
static bool sourceChanged(IMMDeviceEnumerator *devices, const Source &s, const std::set<DWORD> &tree, bool &active,
                          float &volume) {
  std::wstring playing;
  std::vector<std::wstring> sessions;
  Output byDefault, now;
  treeDevices(devices, tree, playing, sessions, &volume);
  active = !playing.empty();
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
  if (recordChannels(now.channels) != recordChannels(s.device.channels)) {
    fprintf(stderr, "spytify-tap: the output now mixes %u channel%s\n", now.channels, now.channels == 1 ? "" : "s");
    return true;
  }
  return false;
}
