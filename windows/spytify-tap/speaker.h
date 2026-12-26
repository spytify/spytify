// Plays what is recorded to the default output while the player plays to a
// virtual cable, which nobody hears. main.cpp includes this file.

#pragma once

#include <algorithm>
#include <string>
#include <vector>

#include "forward.h"

static const GUID kIAudioRenderClient = {0xF294ACFC, 0x3146, 0x4483, {0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}};

// Speaker has a thread of its own: opening an output can take longer than
// the capture's buffer lasts. It is never freed, as that thread may outlive
// wmain's return.
class Speaker {
 public:
  Speaker(const wchar_t *cable, DWORD rate) : cable_(cable), rate_(rate), queue_(rate) {
    InitializeCriticalSection(&lock_);
    HANDLE t = CreateThread(nullptr, 0, run, this, 0, nullptr);
    if (t) CloseHandle(t);
  }

  // push queues interleaved stereo float frames.
  void push(const std::vector<char> &data) {
    if (data.empty()) return;
    EnterCriticalSection(&lock_);
    queue_.push(reinterpret_cast<const float *>(data.data()), data.size() / (2 * sizeof(float)));
    LeaveCriticalSection(&lock_);
  }

 private:
  static DWORD WINAPI run(void *arg) {
    Speaker *s = static_cast<Speaker *>(arg);
    IMMDeviceEnumerator *devices = nullptr;
    if (FAILED(CoInitializeEx(nullptr, COINIT_MULTITHREADED)) ||
        FAILED(CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices)))) {
      fprintf(stderr, "spytify-tap: the player cannot be heard: no output devices\n");
      return 0;
    }
    HRESULT said = S_OK;
    for (;;) {
      const HRESULT hr = s->play(devices);
      // S_OK: the default output changed, so the next one is opened at once.
      if (FAILED(hr) && hr != said) {
        if (hr == kSilentDefault) {
          fprintf(stderr, "spytify-tap: the player cannot be heard: the default output is the virtual cable\n");
        } else {
          fprintf(stderr, "spytify-tap: the player cannot be heard on the default output (0x%08lx); trying again\n", (unsigned long)hr);
        }
      }
      said = hr;
      if (FAILED(hr)) Sleep(1000);
    }
  }

  static constexpr HRESULT kSilentDefault = HRESULT(0xA0000001);

  static std::wstring defaultId(IMMDeviceEnumerator *devices, IMMDevice **device) {
    IMMDevice *d = nullptr;
    LPWSTR id = nullptr;
    std::wstring out;
    if (FAILED(devices->GetDefaultAudioEndpoint(eRender, eMultimedia, &d))) return out;
    if (SUCCEEDED(d->GetId(&id))) {
      out = id;
      CoTaskMemFree(id);
    }
    if (device) {
      *device = d;
    } else {
      d->Release();
    }
    return out;
  }

  // play plays to the default output until it changes (S_OK) or fails.
  HRESULT play(IMMDeviceEnumerator *devices) {
    IMMDevice *device = nullptr;
    const std::wstring id = defaultId(devices, &device);
    if (!device) return HRESULT_FROM_WIN32(ERROR_NOT_FOUND);
    if (id == cable_) {
      device->Release();
      return kSilentDefault;
    }
    IAudioClient *client = nullptr;
    IAudioRenderClient *render = nullptr;
    HRESULT hr = device->Activate(kIAudioClient, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&client));
    device->Release();
    if (SUCCEEDED(hr)) hr = fill(devices, id, client, render);
    if (render) render->Release();
    if (client) {
      client->Stop();
      client->Release();
    }
    return hr;
  }

  HRESULT fill(IMMDeviceEnumerator *devices, const std::wstring &id, IAudioClient *client, IAudioRenderClient *&render) {
    WAVEFORMATEX format = {};
    format.wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
    format.nChannels = 2;
    format.nSamplesPerSec = rate_;
    format.wBitsPerSample = 32;
    format.nBlockAlign = 8;
    format.nAvgBytesPerSec = rate_ * 8;
    // 200 ms of room; Windows converts to the speakers' own rate.
    HRESULT hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, kConvert, 2000000, 0, &format, nullptr);
    if (FAILED(hr)) return hr;
    UINT32 size = 0;
    if (FAILED(hr = client->GetBufferSize(&size))) return hr;
    if (FAILED(hr = client->GetService(kIAudioRenderClient, reinterpret_cast<void **>(&render)))) return hr;
    EnterCriticalSection(&lock_);
    queue_.clear();
    LeaveCriticalSection(&lock_);
    if (FAILED(hr = client->Start())) return hr;
    fprintf(stderr, "spytify-tap: the player is heard on the default output\n");
    // Two of Sleep's coarse ticks fit in what is kept in the output.
    const UINT32 keep = std::min(size, UINT32(rate_ / 20));
    for (DWORD asked = GetTickCount();; Sleep(10)) {
      UINT32 left = 0;
      if (FAILED(hr = client->GetCurrentPadding(&left))) return hr;
      if (left < keep) {
        BYTE *data = nullptr;
        if (FAILED(hr = render->GetBuffer(keep - left, &data))) return hr;
        EnterCriticalSection(&lock_);
        queue_.pull(reinterpret_cast<float *>(data), keep - left);
        LeaveCriticalSection(&lock_);
        if (FAILED(hr = render->ReleaseBuffer(keep - left, 0))) return hr;
      }
      if (GetTickCount() - asked > 1000) {
        asked = GetTickCount();
        if (defaultId(devices, nullptr) != id) return S_OK;
      }
    }
  }

  // AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM and _SRC_DEFAULT_QUALITY.
  static constexpr DWORD kConvert = 0x80000000 | 0x08000000;

  std::wstring cable_;
  DWORD rate_;
  CRITICAL_SECTION lock_;
  Forward queue_;
};
