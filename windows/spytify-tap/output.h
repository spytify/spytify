// What spytify-tap.exe knows of an output device (Output), and the words
// for its kind, bus and state, which the helper says without the name the
// user gave it (#809). main.cpp includes this file where these lines were,
// after the interface ids and property keys describe reads;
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

// Output is an output device: its endpoint id, its name, its mix rate and
// the channels it mixes, 0 when it gives none, its kind (EndpointFormFactor), the bus its device is
// on, "" when it gives none, and its state. The bus is the name of its
// device's enumerator (PKEY_Device_EnumeratorName), which Windows gives in
// the endpoint's properties: USB, BTHENUM or BTHHFENUM for Bluetooth,
// HDAUDIO for a sound card or a graphics card's HDMI, ROOT for a virtual
// device such as VB-Cable.
struct Output {
  std::wstring id;
  std::string name;
  DWORD rate = 0;
  unsigned channels = 0;
  UINT kind = 10;  // UnknownFormFactor
  std::string bus;
  DWORD state = 0;
};

// kindText, busText and stateText say what an output is, how it is
// connected and whether it works, without its name, which the user chose.
static const char *kindText(UINT kind) {
  static const char *const kinds[] = {"a network device", "speakers",  "a line output",     "headphones",
                                      "a microphone",     "a headset", "a handset",         "a digital output",
                                      "an S/PDIF output", "a display (HDMI or DisplayPort)"};
  return kind < sizeof kinds / sizeof *kinds ? kinds[kind] : "a device of unknown kind";
}

// busText says the bus bus names: "over Bluetooth" for each of Bluetooth's
// enumerators, which all begin with BTH, "over USB", else "on" and the
// enumerator's name, kept to 32 letters, digits and underscores; nothing
// when there is none.
static std::string busText(const std::string &bus) {
  std::string word, upper;
  for (char c : bus) {
    if (word.size() == 32) break;
    if (!((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_')) continue;
    word += c;
    upper += c >= 'a' && c <= 'z' ? static_cast<char>(c - 'a' + 'A') : c;
  }
  if (word.empty()) return "";
  if (upper.compare(0, 3, "BTH") == 0) return "over Bluetooth";
  if (upper == "USB") return "over USB";
  return "on " + word;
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
// format.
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
    PROPVARIANT bus;
    PropVariantInit(&bus);
    if (SUCCEEDED(props->GetValue(kEnumeratorName, &bus)) && bus.vt == VT_LPWSTR) o.bus = utf8(bus.pwszVal);
    PropVariantClear(&bus);
    props->Release();
  }
  device->GetState(&o.state);
  IAudioClient *client = nullptr;
  WAVEFORMATEX *mix = nullptr;
  HRESULT hr = device->Activate(kIAudioClient, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&client));
  if (SUCCEEDED(hr)) hr = client->GetMixFormat(&mix);
  if (SUCCEEDED(hr)) {
    o.rate = mix->nSamplesPerSec;
    o.channels = mix->nChannels;
    CoTaskMemFree(mix);
  }
  if (client) client->Release();
  return hr;
}
