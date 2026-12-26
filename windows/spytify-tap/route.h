// The output Windows has for the player: the one its user picks for an app
// in the Volume Mixer, which Windows remembers. Windows documents no call for
// it; this is the one its Settings app makes, as v1's AudioRouter did, under
// one of two interface ids by Windows version. When it is missing, routing
// fails and the player is recorded where it plays. main.cpp includes this
// file.

#pragma once

#include <windows.h>
#include <mmdeviceapi.h>
#include <tlhelp32.h>

#include <cwchar>
#include <map>
#include <set>
#include <string>

#include "output.h"

typedef struct RouteText *RouteString;  // HSTRING

static const GUID kPolicyConfigs[] = {
    {0xab3d4648, 0xe242, 0x459f, {0xb0, 0x2f, 0x54, 0x1c, 0x70, 0x30, 0x63, 0x24}},  // from 21H2
    {0x2a59116d, 0x6c4f, 0x45e0, {0xa7, 0x4f, 0x70, 0x7e, 0x3f, 0xef, 0x92, 0x58}},  // before
};
// Places in the interface's table: IUnknown's 3 methods, IInspectable's 3,
// 19 others, then these.
constexpr int kSetPersistedEndpoint = 25, kGetPersistedEndpoint = 26;

static const wchar_t kRoutePrefix[] = L"\\\\?\\SWD#MMDEVAPI#";
static const wchar_t kRouteSuffix[] = L"#{e6327cad-dcec-4949-ae8a-991e976a79d2}";

// Routes reads and chooses an app's output.
class Routes {
 public:
  // open finds the interface.
  HRESULT open() {
    HMODULE dll = LoadLibraryExW(L"combase.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!dll) return HRESULT_FROM_WIN32(GetLastError());
    find(dll, "WindowsCreateString", create_);
    find(dll, "WindowsDeleteString", delete_);
    find(dll, "WindowsGetStringRawBuffer", text_);
    find(dll, "RoGetActivationFactory", factory_);
    if (!create_ || !delete_ || !text_ || !factory_) return E_NOTIMPL;
    static const wchar_t name[] = L"Windows.Media.Internal.AudioPolicyConfig";
    RouteString s = nullptr;
    HRESULT hr = create_(name, UINT32(wcslen(name)), &s);
    if (FAILED(hr)) return hr;
    for (const GUID &id : kPolicyConfigs) {
      hr = factory_(s, id, reinterpret_cast<void **>(&config_));
      if (SUCCEEDED(hr)) break;
    }
    delete_(s);
    return hr;
  }

  // get is the endpoint id chosen for pid's app, empty for the default.
  HRESULT get(DWORD pid, ERole role, std::wstring &id) {
    typedef HRESULT(STDMETHODCALLTYPE * Get)(IUnknown *, UINT32, EDataFlow, ERole, RouteString *);
    RouteString s = nullptr;
    const HRESULT hr = method<Get>(kGetPersistedEndpoint)(config_, pid, eRender, role, &s);
    if (FAILED(hr)) return hr;
    id = s ? text_(s, nullptr) : L"";
    if (s) delete_(s);
    const size_t before = wcslen(kRoutePrefix), after = wcslen(kRouteSuffix);
    if (id.size() > before + after && id.compare(0, before, kRoutePrefix) == 0) id = id.substr(before, id.size() - before - after);
    return S_OK;
  }

  HRESULT set(DWORD pid, ERole role, const std::wstring &id) {
    typedef HRESULT(STDMETHODCALLTYPE * Set)(IUnknown *, UINT32, EDataFlow, ERole, RouteString);
    RouteString s = nullptr;
    if (!id.empty()) {
      const std::wstring path = kRoutePrefix + id + kRouteSuffix;
      const HRESULT hr = create_(path.c_str(), UINT32(path.size()), &s);
      if (FAILED(hr)) return hr;
    }
    const HRESULT hr = method<Set>(kSetPersistedEndpoint)(config_, pid, eRender, role, s);
    if (s) delete_(s);
    return hr;
  }

 private:
  template <class F>
  static void find(HMODULE dll, const char *name, F &f) {
    f = reinterpret_cast<F>(reinterpret_cast<void *>(GetProcAddress(dll, name)));
  }
  template <class F>
  F method(int place) {
    return reinterpret_cast<F>((*reinterpret_cast<void ***>(config_))[place]);
  }

  HRESULT(WINAPI *create_)(const wchar_t *, UINT32, RouteString *) = nullptr;
  HRESULT(WINAPI *delete_)(RouteString) = nullptr;
  const wchar_t *(WINAPI *text_)(RouteString, UINT32 *) = nullptr;
  HRESULT(WINAPI *factory_)(RouteString, REFIID, void **) = nullptr;
  IUnknown *config_ = nullptr;
};

// samePrograms is pid and the processes of its tree that run the same
// program: Windows remembers the choice by program, and a browser part the
// player starts may be another app's too.
static std::set<DWORD> samePrograms(DWORD pid) {
  const std::set<DWORD> tree = processTree(pid);
  std::map<DWORD, std::wstring> names;
  HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
  if (snap != INVALID_HANDLE_VALUE) {
    PROCESSENTRY32W e = {};
    e.dwSize = sizeof e;
    for (BOOL ok = Process32FirstW(snap, &e); ok; ok = Process32NextW(snap, &e)) names[e.th32ProcessID] = e.szExeFile;
    CloseHandle(snap);
  }
  std::set<DWORD> out = {pid};
  for (DWORD p : tree) {
    if (names.count(p) && names[p] == names[pid]) out.insert(p);
  }
  return out;
}

// findCable is VB-CABLE's stereo output, empty when it is not installed. A
// second output of the same driver, for 16 channels, is passed over.
static std::wstring findCable(IMMDeviceEnumerator *devices) {
  std::wstring found;
  IMMDeviceCollection *list = nullptr;
  if (FAILED(devices->EnumAudioEndpoints(eRender, DEVICE_STATE_ACTIVE, &list))) return found;
  UINT count = 0;
  list->GetCount(&count);
  for (UINT i = 0; i < count && found.empty(); i++) {
    IMMDevice *device = nullptr;
    if (FAILED(list->Item(i, &device))) continue;
    Output o;
    describe(device, o);
    if (o.name.find("VB-Audio Virtual Cable") != std::string::npos && o.name.find("16") == std::string::npos) found = o.id;
    device->Release();
  }
  list->Release();
  return found;
}

// getRoute prints "cable <id>" and "plays <id>", - for none and for the
// default output.
static int getRoute(DWORD pid) {
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  IMMDeviceEnumerator *devices = nullptr;
  hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (FAILED(hr)) return fail("MMDeviceEnumerator", hr);
  const std::wstring cable = findCable(devices);
  devices->Release();
  Routes routes;
  if (FAILED(hr = routes.open())) return fail("AudioPolicyConfig", hr);
  std::wstring plays;
  hr = routes.get(pid, eMultimedia, plays);
  // Windows knows no output for a process before it opens its sound.
  if (hr == E_INVALIDARG) {
    fprintf(stderr, "spytify-tap: process %lu has no audio session yet\n", (unsigned long)pid);
    return 4;
  }
  if (FAILED(hr)) return fail("GetPersistedDefaultAudioEndpoint", hr);
  printf("cable %s\nplays %s\n", cable.empty() ? "-" : utf8(cable.c_str()).c_str(), plays.empty() ? "-" : utf8(plays.c_str()).c_str());
  return 0;
}

// setRoute chooses the output id for the player, - for the default, and
// reads it back: Windows can take a call and do nothing.
static int setRoute(DWORD pid, const wchar_t *to) {
  const std::wstring id = wcscmp(to, L"-") == 0 ? L"" : to;
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  Routes routes;
  if (FAILED(hr = routes.open())) return fail("AudioPolicyConfig", hr);
  for (DWORD p : samePrograms(pid)) {
    for (ERole role : {eConsole, eMultimedia}) {
      hr = routes.set(p, role, id);
      // Another process of the player may have ended meanwhile.
      if (FAILED(hr) && p == pid) return fail("SetPersistedDefaultAudioEndpoint", hr);
    }
  }
  std::wstring now;
  if (FAILED(hr = routes.get(pid, eMultimedia, now))) return fail("GetPersistedDefaultAudioEndpoint", hr);
  if (_wcsicmp(now.c_str(), id.c_str()) != 0) {
    fprintf(stderr, "spytify-tap: Windows did not keep the output chosen for process %lu\n", (unsigned long)pid);
    return 1;
  }
  return 0;
}

// giveBack gives the player the output it had, unless its user chose another
// one meanwhile.
static void giveBack(DWORD pid, const wchar_t *cable, const wchar_t *own) {
  Routes routes;
  std::wstring now;
  if (FAILED(routes.open()) || FAILED(routes.get(pid, eMultimedia, now)) || _wcsicmp(now.c_str(), cable) != 0) return;
  if (setRoute(pid, own) != 0 && wcscmp(own, L"-") != 0) setRoute(pid, L"-");
}
