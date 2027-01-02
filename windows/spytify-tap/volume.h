// Which audio sessions of the player's process tree --get-volume,
// --set-volume and followSource read or change. Nothing here calls Windows,
// so this computer's C++ compiler tests it (internal/capture/tapvolume_test.go).
//
// When the player moves from one output device to another, it can leave an
// inactive audio session on the output it left. Setting that inactive session
// to 0 while muting an ad persists 0 % on the old output in the Volume Mixer,
// so if the inactive session disappears before the mute ends, the player
// returns to that output at 0 % (#1147).
//
// Muting (value <= 0) therefore touches only active sessions (or, when the
// player has no active session, the single output it would play to, matching
// playerDevice in rate.h). Raising or restoring volume (value > 0) touches
// active sessions (or that single output when paused) plus any inactive
// session currently at 0 %, so a player that moved to another output mid-ad
// still gets its old output restored.

#pragma once

#include <cstddef>
#include <string>
#include <vector>

struct SessionInfo {
  std::wstring deviceId;
  bool active = false;
  bool expired = false;
  float volume = -1.0f;
};

// pickSessionVolume returns the master volume of the session the player plays
// to: an active session first, else a live session on defaultDevice, else the
// first live session, else the first session with a readable volume, or -1
// when none has one.
inline float pickSessionVolume(const std::vector<SessionInfo> &sessions, const std::wstring &defaultDevice) {
  for (const auto &s : sessions) {
    if (!s.expired && s.active && s.volume >= 0.0f) return s.volume;
  }
  if (!defaultDevice.empty()) {
    for (const auto &s : sessions) {
      if (!s.expired && s.deviceId == defaultDevice && s.volume >= 0.0f) return s.volume;
    }
  }
  for (const auto &s : sessions) {
    if (!s.expired && s.volume >= 0.0f) return s.volume;
  }
  for (const auto &s : sessions) {
    if (s.volume >= 0.0f) return s.volume;
  }
  return -1.0f;
}

// volumeTargets returns the indices of sessions whose master volume
// --set-volume value should set. Expired sessions are skipped.
inline std::vector<size_t> volumeTargets(const std::vector<SessionInfo> &sessions, const std::wstring &defaultDevice,
                                         float value) {
  std::vector<size_t> out;
  bool hasActive = false;
  for (const auto &s : sessions) {
    if (!s.expired && s.active) {
      hasActive = true;
      break;
    }
  }
  const bool muting = value <= 0.0f;
  if (hasActive) {
    for (size_t i = 0; i < sessions.size(); i++) {
      const auto &s = sessions[i];
      if (s.expired) continue;
      if (s.active) {
        out.push_back(i);
      } else if (!muting && s.volume >= 0.0f && s.volume < 0.001f) {
        out.push_back(i);
      }
    }
    return out;
  }

  bool hasChosen = false;
  std::wstring chosen;
  if (!defaultDevice.empty()) {
    for (const auto &s : sessions) {
      if (!s.expired && s.deviceId == defaultDevice) {
        chosen = s.deviceId;
        hasChosen = true;
        break;
      }
    }
  }
  if (!hasChosen) {
    for (const auto &s : sessions) {
      if (!s.expired) {
        chosen = s.deviceId;
        hasChosen = true;
        break;
      }
    }
  }
  if (!hasChosen) return out;

  for (size_t i = 0; i < sessions.size(); i++) {
    const auto &s = sessions[i];
    if (s.expired) continue;
    if (s.deviceId == chosen) {
      out.push_back(i);
    } else if (!muting && s.volume >= 0.0f && s.volume < 0.001f) {
      out.push_back(i);
    }
  }
  return out;
}
