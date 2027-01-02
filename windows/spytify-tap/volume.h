// The player's audio sessions: eachSession lists them, and sessionVolume
// reads or sets their volume, the player's slider in the Volume Mixer, for
// --get-volume and --set-volume. main.cpp includes this file where these
// lines were, after what they call: fail, processTree and the interface ids,
// which volume_test.cpp gives sessions of its own.

#pragma once

#include <windows.h>
#include <audiopolicy.h>
#include <mmdeviceapi.h>

#include <cstdio>
#include <set>
#include <string>

// eachSession calls f(device, session) for every audio session of the tree,
// on every active output device.
template <class F>
static HRESULT eachSession(IMMDeviceEnumerator *devices, const std::set<DWORD> &tree, F f) {
  IMMDeviceCollection *list = nullptr;
  HRESULT hr = devices->EnumAudioEndpoints(eRender, DEVICE_STATE_ACTIVE, &list);
  if (FAILED(hr)) return hr;
  UINT count = 0;
  list->GetCount(&count);
  for (UINT d = 0; d < count; d++) {
    IMMDevice *device = nullptr;
    IAudioSessionManager2 *manager = nullptr;
    IAudioSessionEnumerator *sessions = nullptr;
    if (FAILED(list->Item(d, &device))) continue;
    if (SUCCEEDED(device->Activate(kIAudioSessionManager2, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&manager))) &&
        SUCCEEDED(manager->GetSessionEnumerator(&sessions))) {
      int n = 0;
      sessions->GetCount(&n);
      for (int i = 0; i < n; i++) {
        IAudioSessionControl *control = nullptr;
        IAudioSessionControl2 *control2 = nullptr;
        DWORD owner = 0;
        if (SUCCEEDED(sessions->GetSession(i, &control)) &&
            SUCCEEDED(control->QueryInterface(kIAudioSessionControl2, reinterpret_cast<void **>(&control2))) &&
            SUCCEEDED(control2->GetProcessId(&owner)) && tree.count(owner)) {
          f(device, control);
        }
        if (control2) control2->Release();
        if (control) control->Release();
      }
    }
    if (sessions) sessions->Release();
    if (manager) manager->Release();
    device->Release();
  }
  list->Release();
  return S_OK;
}

// sessionVolume reads (set false) the master volume of the tree's first
// audio session, or sets the master volume of every audio session of the
// tree, on every active output device, or on the outputs named alone. It
// prints the id of each output it set a session on, one a line: Windows
// keeps a volume set on the player's session for the player on that output,
// and its next session there starts from it, even once that session is
// gone. So spytifyd gives the volume back to an output a mute left at 0, gone
// when the mute ended, once the player plays there again (#1147).
static int sessionVolume(DWORD pid, bool set, float value, const std::set<std::wstring> &outputs = {}) {
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  IMMDeviceEnumerator *devices = nullptr;
  hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (FAILED(hr)) return fail("MMDeviceEnumerator", hr);
  int found = 0;
  float first = 0;
  std::set<std::wstring> reached;
  hr = eachSession(devices, processTree(pid), [&](IMMDevice *device, IAudioSessionControl *control) {
    std::wstring output;
    LPWSTR id = nullptr;
    if (SUCCEEDED(device->GetId(&id))) {
      output = id;
      CoTaskMemFree(id);
    }
    if (!outputs.empty() && !outputs.count(output)) return;
    ISimpleAudioVolume *volume = nullptr;
    if (FAILED(control->QueryInterface(kISimpleAudioVolume, reinterpret_cast<void **>(&volume)))) return;
    if (set) {
      if (SUCCEEDED(volume->SetMasterVolume(value, nullptr))) reached.insert(output);
    } else if (found == 0) {
      volume->GetMasterVolume(&first);
    }
    found++;
    volume->Release();
  });
  if (FAILED(hr)) return fail("EnumAudioEndpoints", hr);
  devices->Release();
  if (found == 0) {
    fprintf(stderr, "spytify-tap: process %lu has no audio session yet\n", (unsigned long)pid);
    return 4;
  }
  if (!set) printf("%.3f\n", first);
  for (const std::wstring &output : reached) printf("%ls\n", output.c_str());
  return 0;
}
