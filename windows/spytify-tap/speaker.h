// Plays what is recorded while the player plays to a virtual cable, which
// nobody hears, to the output the player had (hearOn, rate.h): its own, or
// the default one when it had none or that one is gone. main.cpp includes
// this file.

#pragma once

#include <algorithm>
#include <atomic>
#include <string>
#include <vector>

#include "forward.h"
#include "rate.h"

static const GUID kIAudioRenderClient = {0xF294ACFC, 0x3146, 0x4483, {0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}};

// Speaker has a thread of its own: opening an output can take longer than
// the capture's buffer lasts. It is never freed, as that thread may outlive
// wmain's return.
class Speaker {
 public:
  // own is --back: the output the player had, "-" for the default one,
  // null when the user had put it on the cable.
  Speaker(const wchar_t *cable, const wchar_t *own, DWORD rate) : cable_(cable), own_(own ? own : L""), rate_(rate), queue_(rate) {
    InitializeCriticalSection(&lock_);
    HANDLE t = CreateThread(nullptr, 0, run, this, 0, nullptr);
    if (t) CloseHandle(t);
  }

  // push queues interleaved stereo float frames.
  void push(const std::vector<char> &data) {
    if (data.empty() || unheard_) return;
    EnterCriticalSection(&lock_);
    queue_.push(reinterpret_cast<const float *>(data.data()), data.size() / (2 * sizeof(float)));
    LeaveCriticalSection(&lock_);
  }

 private:
  static DWORD WINAPI run(void *arg) {
    Speaker *s = static_cast<Speaker *>(arg);
    if (s->own_.empty() || sameId(s->own_, s->cable_)) {
      s->unheard_ = true;
      fprintf(stderr, "spytify-tap: the player is not played again: it was on the virtual cable before the session, where nobody hears it\n");
      return 0;
    }
    IMMDeviceEnumerator *devices = nullptr;
    if (FAILED(CoInitializeEx(nullptr, COINIT_MULTITHREADED)) ||
        FAILED(CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices)))) {
      fprintf(stderr, "spytify-tap: the player cannot be heard: no output devices\n");
      return 0;
    }
    HRESULT said = S_OK;
    for (;;) {
      const HRESULT hr = s->play(devices);
      // S_OK: the output to play to changed, so the next one is opened at
      // once.
      if (FAILED(hr) && hr != said) {
        if (hr == kSilentDefault) {
          fprintf(stderr, "spytify-tap: the player cannot be heard: the default output is the virtual cable\n");
        } else {
          fprintf(stderr, "spytify-tap: the player cannot be heard on its output (0x%08lx); trying again\n", (unsigned long)hr);
        }
      }
      said = hr;
      if (FAILED(hr)) Sleep(1000);
    }
  }

  static constexpr HRESULT kSilentDefault = HRESULT(0xA0000001);

  static std::wstring defaultId(IMMDeviceEnumerator *devices) {
    IMMDevice *d = nullptr;
    LPWSTR id = nullptr;
    std::wstring out;
    if (FAILED(devices->GetDefaultAudioEndpoint(eRender, eMultimedia, &d))) return out;
    if (SUCCEEDED(d->GetId(&id))) {
      out = id;
      CoTaskMemFree(id);
    }
    d->Release();
    return out;
  }

  // choose is the output to play to now: the player's own while it is
  // there, else the default one; empty for none.
  std::wstring choose(IMMDeviceEnumerator *devices) {
    bool there = false;
    if (own_ != L"-") {
      IMMDevice *d = nullptr;
      DWORD state = 0;
      if (SUCCEEDED(devices->GetDevice(own_.c_str(), &d))) {
        there = SUCCEEDED(d->GetState(&state)) && state == DEVICE_STATE_ACTIVE;
        d->Release();
      }
    }
    return hearOn(own_, there, cable_, defaultId(devices));
  }

  // play plays to the output choose gives until it changes (S_OK) or fails.
  HRESULT play(IMMDeviceEnumerator *devices) {
    const std::wstring id = choose(devices);
    if (id.empty()) return kSilentDefault;
    IMMDevice *device = nullptr;
    HRESULT hr = devices->GetDevice(id.c_str(), &device);
    if (FAILED(hr)) return hr;
    IAudioClient *client = nullptr;
    IAudioRenderClient *render = nullptr;
    hr = device->Activate(kIAudioClient, CLSCTX_ALL, nullptr, reinterpret_cast<void **>(&client));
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
    // 200 ms of room; Windows converts to the output's own rate.
    HRESULT hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, kConvert, 2000000, 0, &format, nullptr);
    if (FAILED(hr)) return hr;
    UINT32 size = 0;
    if (FAILED(hr = client->GetBufferSize(&size))) return hr;
    if (FAILED(hr = client->GetService(kIAudioRenderClient, reinterpret_cast<void **>(&render)))) return hr;
    EnterCriticalSection(&lock_);
    queue_.clear();
    LeaveCriticalSection(&lock_);
    if (FAILED(hr = client->Start())) return hr;
    fprintf(stderr, "spytify-tap: the player is heard on %s\n", sameId(id, own_) ? "the output it had" : "the default output");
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
        if (choose(devices) != id) return S_OK;
      }
    }
  }

  // AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM and _SRC_DEFAULT_QUALITY.
  static constexpr DWORD kConvert = 0x80000000 | 0x08000000;

  std::wstring cable_, own_;
  DWORD rate_;
  std::atomic<bool> unheard_{false};
  CRITICAL_SECTION lock_;
  Forward queue_;
};
