// What wakes spytify-tap.exe's follower (followSource in main.cpp): what
// Windows tells it (Wake), what Wake is registered on (Watched), and a read
// every recheck with no word. main.cpp includes this file where these lines
// were, after the interface ids they use; Wake's callbacks call nothing of
// Windows' but SetEvent, so internal/capture/taploops_windows_test.go calls
// them as Windows would.

#pragma once

#include <windows.h>
#include <audiopolicy.h>
#include <mmdeviceapi.h>

#include <atomic>
#include <set>
#include <string>
#include <vector>

// Wake is what Windows tells the follower: an output device added, removed,
// enabled or disabled, the default output changed, a property of the
// followed device changed, such as its mix format (IMMNotificationClient);
// an audio session created (IAudioSessionNotification); one of the
// player's sessions turned active or inactive, changed volume, or gone
// (IAudioSessionEvents). Windows calls it on threads of its own, which must
// not wait: it only notes what to read again and wakes the follower. Like
// Source, it is never freed.
class Wake : public IMMNotificationClient, public IAudioSessionNotification, public IAudioSessionEvents {
 public:
  HANDLE event = CreateEventW(nullptr, TRUE, FALSE, nullptr);
  // devices: register on the devices again; sessions: take the process
  // tree again, as a new session may be a new child's.
  std::atomic<bool> devices{false}, sessions{false};
  // followed is the device the rate comes from; set before registering.
  std::wstring followed;

  STDMETHODIMP QueryInterface(REFIID riid, void **out) override {
    if (IsEqualGUID(riid, IID_IUnknown) || IsEqualGUID(riid, kIMMNotificationClient)) {
      *out = static_cast<IMMNotificationClient *>(this);
    } else if (IsEqualGUID(riid, kIAudioSessionNotification)) {
      *out = static_cast<IAudioSessionNotification *>(this);
    } else if (IsEqualGUID(riid, kIAudioSessionEvents)) {
      *out = static_cast<IAudioSessionEvents *>(this);
    } else {
      *out = nullptr;
      return E_NOINTERFACE;
    }
    return S_OK;
  }
  STDMETHODIMP_(ULONG) AddRef() override { return 2; }
  STDMETHODIMP_(ULONG) Release() override { return 1; }

  STDMETHODIMP OnDeviceStateChanged(LPCWSTR, DWORD) override { return device(); }
  STDMETHODIMP OnDeviceAdded(LPCWSTR) override { return device(); }
  STDMETHODIMP OnDeviceRemoved(LPCWSTR) override { return device(); }
  STDMETHODIMP OnDefaultDeviceChanged(EDataFlow flow, ERole, LPCWSTR) override { return flow == eRender ? device() : S_OK; }
  STDMETHODIMP OnPropertyValueChanged(LPCWSTR id, const PROPERTYKEY) override {
    if (id && followed == id) SetEvent(event);
    return S_OK;
  }

  STDMETHODIMP OnSessionCreated(IAudioSessionControl *) override {
    sessions = true;
    SetEvent(event);
    return S_OK;
  }

  STDMETHODIMP OnDisplayNameChanged(LPCWSTR, LPCGUID) override { return S_OK; }
  STDMETHODIMP OnIconPathChanged(LPCWSTR, LPCGUID) override { return S_OK; }
  // The player's volume in the Volume Mixer, which the follower says.
  STDMETHODIMP OnSimpleVolumeChanged(float, WINBOOL, LPCGUID) override {
    SetEvent(event);
    return S_OK;
  }
  STDMETHODIMP OnChannelVolumeChanged(DWORD, float[], DWORD, LPCGUID) override { return S_OK; }
  STDMETHODIMP OnGroupingParamChanged(LPCGUID, LPCGUID) override { return S_OK; }
  STDMETHODIMP OnStateChanged(AudioSessionState) override {
    SetEvent(event);
    return S_OK;
  }
  STDMETHODIMP OnSessionDisconnected(AudioSessionDisconnectReason) override {
    sessions = true;
    SetEvent(event);
    return S_OK;
  }

 private:
  HRESULT device() {
    devices = true;
    SetEvent(event);
    return S_OK;
  }
};

// Watched holds what Wake is registered on: each active output's session
// manager, for new sessions, and each audio session of the tree, for its
// state.
struct Watched {
  std::vector<IAudioSessionManager2 *> managers;
  std::vector<IAudioSessionControl *> sessions;

  void clear(Wake *wake) {
    for (auto *m : managers) {
      m->UnregisterSessionNotification(wake);
      m->Release();
    }
    for (auto *c : sessions) {
      c->UnregisterAudioSessionNotification(wake);
      c->Release();
    }
    managers.clear();
    sessions.clear();
  }

  // arm registers wake again on the active outputs and the tree's sessions.
  void arm(IMMDeviceEnumerator *devices, const std::set<DWORD> &tree, Wake *wake) {
    clear(wake);
    IMMDeviceCollection *list = nullptr;
    if (FAILED(devices->EnumAudioEndpoints(eRender, DEVICE_STATE_ACTIVE, &list))) return;
    UINT count = 0;
    list->GetCount(&count);
    for (UINT d = 0; d < count; d++) {
      IMMDevice *device = nullptr;
      IAudioSessionManager2 *manager = nullptr;
      if (FAILED(list->Item(d, &device))) continue;
      if (SUCCEEDED(device->Activate(kIAudioSessionManager2, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&manager)))) {
        if (SUCCEEDED(manager->RegisterSessionNotification(wake))) {
          managers.push_back(manager);
          manager->AddRef();
        }
        // Windows sends new sessions only once the sessions were listed.
        IAudioSessionEnumerator *listed = nullptr;
        if (SUCCEEDED(manager->GetSessionEnumerator(&listed))) {
          int n = 0;
          listed->GetCount(&n);
          for (int i = 0; i < n; i++) {
            IAudioSessionControl *control = nullptr;
            IAudioSessionControl2 *control2 = nullptr;
            DWORD owner = 0;
            if (SUCCEEDED(listed->GetSession(i, &control)) &&
                SUCCEEDED(control->QueryInterface(kIAudioSessionControl2, reinterpret_cast<void **>(&control2))) &&
                SUCCEEDED(control2->GetProcessId(&owner)) && tree.count(owner) &&
                SUCCEEDED(control->RegisterAudioSessionNotification(wake))) {
              sessions.push_back(control);
              control = nullptr;
            }
            if (control2) control2->Release();
            if (control) control->Release();
          }
          listed->Release();
        }
        manager->Release();
      }
      device->Release();
    }
    list->Release();
  }
};

// recheck is how often the follower reads the source with no word from
// Windows, should a notification be missed.
static const DWORD recheck = 10000;
