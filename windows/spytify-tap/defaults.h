// The default outputs and inputs. Windows makes a sound device it just
// installed the default one, so a virtual cable would leave the user with no
// sound and a silent microphone: --save-defaults writes them to a file before
// a cable goes in, and --restore-defaults puts them back after. Windows
// documents no call to set them; this is the one its Sound settings make.
// main.cpp includes this file.

#pragma once

#include <windows.h>
#include <mmdeviceapi.h>

#include <cstdio>
#include <string>

static const GUID kPolicyConfigClient = {0x870af99c, 0x171d, 0x4f9e, {0xaf, 0x0d, 0xe6, 0x3d, 0xf4, 0x0c, 0x2b, 0xc9}};
static const GUID kPolicyConfig = {0xf8679f50, 0x850a, 0x41cf, {0x9c, 0x72, 0x43, 0x0f, 0x29, 0x02, 0x90, 0xc8}};
// SetDefaultEndpoint's place: after IUnknown's 3 methods and 10 others.
constexpr int kSetDefaultEndpoint = 13;

static std::wstring defaultOf(IMMDeviceEnumerator *devices, EDataFlow flow, ERole role) {
  std::wstring out;
  IMMDevice *device = nullptr;
  LPWSTR id = nullptr;
  if (FAILED(devices->GetDefaultAudioEndpoint(flow, role, &device))) return out;
  if (SUCCEEDED(device->GetId(&id))) {
    out = id;
    CoTaskMemFree(id);
  }
  device->Release();
  return out;
}

// defaults saves the six defaults (output and input, for each role) in file,
// or restores them from it. A device that is gone is passed over.
static int defaults(const wchar_t *file, bool restore) {
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  IMMDeviceEnumerator *devices = nullptr;
  hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (FAILED(hr)) return fail("MMDeviceEnumerator", hr);
  FILE *f = _wfopen(file, restore ? L"rb" : L"wb");
  if (!f) {
    fprintf(stderr, "spytify-tap: cannot open the file of the default devices\n");
    return 1;
  }
  IUnknown *policy = nullptr;
  if (restore && FAILED(hr = CoCreateInstance(kPolicyConfigClient, nullptr, CLSCTX_ALL, kPolicyConfig, reinterpret_cast<void **>(&policy)))) {
    fclose(f);
    return fail("PolicyConfigClient", hr);
  }
  int code = 0;
  for (EDataFlow flow : {eRender, eCapture}) {
    for (ERole role : {eConsole, eMultimedia, eCommunications}) {
      const std::wstring now = defaultOf(devices, flow, role);
      // Each id has a fixed place, zeros after it.
      wchar_t id[256] = {};
      if (!restore) {
        if (now.size() < 256) now.copy(id, now.size());
        if (fwrite(id, sizeof id, 1, f) != 1) code = 1;
        continue;
      }
      if (fread(id, sizeof id, 1, f) != 1) {
        code = 1;
        break;
      }
      id[255] = 0;
      IMMDevice *device = nullptr;
      DWORD state = 0;
      if (!id[0] || now == id || FAILED(devices->GetDevice(id, &device))) continue;
      device->GetState(&state);
      device->Release();
      if (state != DEVICE_STATE_ACTIVE) continue;
      typedef HRESULT(STDMETHODCALLTYPE * Set)(IUnknown *, LPCWSTR, ERole);
      hr = reinterpret_cast<Set>((*reinterpret_cast<void ***>(policy))[kSetDefaultEndpoint])(policy, id, role);
      if (FAILED(hr)) code = fail("SetDefaultEndpoint", hr);
    }
  }
  if (fclose(f) != 0) code = 1;
  return code;
}
