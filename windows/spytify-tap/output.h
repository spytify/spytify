// What spytify-tap.exe knows of an output device (Output), and the words
// for its kind and state, which the helper says without the name the user
// gave it (#809). main.cpp includes this file where these lines were, after
// the interface ids and property keys describe reads;
// internal/capture/tapoutput_windows_test.go gives describe devices of its
// own.

#pragma once

#include <windows.h>
#include <audioclient.h>
#include <mmdeviceapi.h>

#include <string>

static std::string utf8(const wchar_t *s) {
  int n = WideCharToMultiByte(CP_UTF8, 0, s, -1, nullptr, 0, nullptr, nullptr);
  if (n <= 1) return "";
  std::string out(n - 1, '\0');
  WideCharToMultiByte(CP_UTF8, 0, s, -1, &out[0], n, nullptr, nullptr);
  return out;
}

// Output is an output device: its endpoint id, its name, its mix rate, 0
// when it gives none, its kind (EndpointFormFactor) and its state.
struct Output {
  std::wstring id;
  std::string name;
  DWORD rate = 0;
  UINT kind = 10;  // UnknownFormFactor
  DWORD state = 0;
};

// kindText and stateText say what an output is and whether it works,
// without its name, which the user chose.
static const char *kindText(UINT kind) {
  static const char *const kinds[] = {"a network device", "speakers",  "a line output",     "headphones",
                                      "a microphone",     "a headset", "a handset",         "a digital output",
                                      "an S/PDIF output", "a display (HDMI or DisplayPort)"};
  return kind < sizeof kinds / sizeof *kinds ? kinds[kind] : "a device of unknown kind";
}

static const char *stateText(DWORD state) {
  switch (state) {
    case DEVICE_STATE_ACTIVE:
      return "active";
    case DEVICE_STATE_DISABLED:
      return "disabled";
    case DEVICE_STATE_NOTPRESENT:
      return "not present";
    case DEVICE_STATE_UNPLUGGED:
      return "unplugged";
  }
  return "in no known state";
}

// describe fills o from device and returns the result of reading its mix
// rate.
static HRESULT describe(IMMDevice *device, Output &o) {
  LPWSTR id = nullptr;
  if (SUCCEEDED(device->GetId(&id))) {
    o.id = id;
    CoTaskMemFree(id);
  }
  IPropertyStore *props = nullptr;
  if (SUCCEEDED(device->OpenPropertyStore(STGM_READ, &props))) {
    PROPVARIANT name;
    PropVariantInit(&name);
    if (SUCCEEDED(props->GetValue(kFriendlyName, &name)) && name.vt == VT_LPWSTR) o.name = utf8(name.pwszVal);
    PropVariantClear(&name);
    PROPVARIANT kind;
    PropVariantInit(&kind);
    if (SUCCEEDED(props->GetValue(kFormFactor, &kind)) && kind.vt == VT_UI4) o.kind = kind.ulVal;
    PropVariantClear(&kind);
    props->Release();
  }
  device->GetState(&o.state);
  IAudioClient *client = nullptr;
  WAVEFORMATEX *mix = nullptr;
  HRESULT hr = device->Activate(kIAudioClient, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&client));
  if (SUCCEEDED(hr)) hr = client->GetMixFormat(&mix);
  if (SUCCEEDED(hr)) {
    o.rate = mix->nSamplesPerSec;
    CoTaskMemFree(mix);
  }
  if (client) client->Release();
  return hr;
}
