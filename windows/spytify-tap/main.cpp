// spytify-tap.exe records one process tree with WASAPI process loopback
// (Windows 10 version 2004 and later) and writes, like the macOS helper,
// a header line "SPYTIFY-TAP f32le <rate> <channels>" then interleaved
// 32-bit float frames to stdout. It records at the mix rate of the output
// device the process plays to, so Windows resamples nothing twice (rate.h).
//
// The stream follows the clock: when the player renders nothing, Windows
// delivers no packets, so silence is written in their place, and each packet
// lands at the frame its timestamp gives. spytifyd then sees one continuous
// stream, as from PipeWire or Core Audio. So that a silent recording says
// why, stderr tells what the packets bring when it changes (none, marked
// silent, zeros, sound), whether the player's audio session is active, and
// the kind and state of the output, never its name. It also says the
// player's volume in the Volume Mixer, "volume 0.850", when first read and
// each time it changes, so spytifyd starts nothing else to read it.
//
// Usage: spytify-tap.exe --pid <pid> [--rate <Hz>] [--cable <id> [--back <id|->] | --wait-session]
// --rate asks for another rate than the device's. --cable names the virtual
// cable the player was sent to: nobody hears it there, so what is recorded is
// also played to the output it had, --back, - for the default one
// (speaker.h). Without --back, the user had put it on the cable, and it stays
// unheard. The helper gives --back back when spytifyd is gone, crashed or
// killed, which closes the pipe. --wait-session ends the run, with status 3,
// once a player that had no audio session has one: spytifyd sends it to the
// cable for the next run.
// Exit status: 0 when spytifyd closes the pipe, 2 for bad arguments, 3 when
// the process ended, plays to another device, or its device's mix rate
// changed (spytifyd looks for the player again and starts this again at
// once), 1 otherwise.
//
// spytify-tap.exe --pid <pid> --get-volume | --set-volume <0..1> reads or
// sets the volume of the process tree's audio sessions, the player's slider
// in the Volume Mixer, and exits 4 when the tree has no session yet.
//
// spytify-tap.exe --pid <pid> --get-route prints the virtual cable and the
// output chosen for the player in the Volume Mixer, and exits 4 when the
// player has no audio session yet; --set-route <id|-> chooses it, - for the
// default (route.h).
//
// spytify-tap.exe --save-defaults <file> | --restore-defaults <file> keeps
// the default devices while a virtual cable is installed (defaults.h).

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <audioclient.h>
#include <audiopolicy.h>
#include <fcntl.h>
#include <io.h>
#include <mmdeviceapi.h>
#include <tlhelp32.h>

#include <atomic>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <cwchar>
#include <map>
#include <set>
#include <string>
#include <vector>
#include "rate.h"

// engine.h, output.h, source.h and wake.h, and stderr.inc, follow.inc,
// packets.inc, hear.inc and tick.inc inside wmain and the loops, hold lines
// of this file as they were, where they were, so the tests of
// internal/capture (taploops_windows_test.go, tapoutput_windows_test.go)
// run them: the helper builds from the same code.
#include "engine.h"
#include "placement.h"

// From audioclientactivationparams.h of the Windows SDK, which MinGW lacks.
enum AUDIOCLIENT_ACTIVATION_TYPE {
  AUDIOCLIENT_ACTIVATION_TYPE_DEFAULT = 0,
  AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK = 1,
};
enum PROCESS_LOOPBACK_MODE {
  PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE = 0,
  PROCESS_LOOPBACK_MODE_EXCLUDE_TARGET_PROCESS_TREE = 1,
};
struct AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS {
  DWORD TargetProcessId;
  PROCESS_LOOPBACK_MODE ProcessLoopbackMode;
};
struct AUDIOCLIENT_ACTIVATION_PARAMS {
  AUDIOCLIENT_ACTIVATION_TYPE ActivationType;
  union {
    AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS ProcessLoopbackParams;
  };
};
static const wchar_t kLoopbackDevice[] = L"VAD\\Process_Loopback";

static const GUID kIAudioClient = {0x1CB9AD4C, 0xDBFA, 0x4c32, {0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}};
static const GUID kIAudioCaptureClient = {0xC8ADBD64, 0xE71E, 0x48a0, {0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}};
static const GUID kICompletionHandler = {0x41D949AB, 0x9862, 0x444A, {0x80, 0xF6, 0xC2, 0x61, 0x33, 0x4D, 0xA5, 0xEB}};
static const GUID kIAgileObject = {0x94ea2b94, 0xe9cc, 0x49e0, {0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}};
static const GUID kMMDeviceEnumerator = {0xBCDE0395, 0xE52F, 0x467C, {0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}};
static const GUID kIMMDeviceEnumerator = {0xA95664D2, 0x9614, 0x4F35, {0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}};
static const GUID kIAudioSessionManager2 = {0x77AA99A0, 0x1BD6, 0x484F, {0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F}};
static const GUID kIAudioSessionControl2 = {0xbfb7ff88, 0x7239, 0x4fc9, {0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d}};
static const GUID kISimpleAudioVolume = {0x87CE5498, 0x68D6, 0x44E5, {0x92, 0x15, 0x6D, 0xA4, 0x7E, 0xF8, 0x83, 0xD8}};
static const GUID kIMMNotificationClient = {0x7991EEC9, 0x7E89, 0x4D85, {0x83, 0x90, 0x6C, 0x70, 0x3C, 0xEC, 0x60, 0xC0}};
static const GUID kIAudioSessionNotification = {0x641DD20B, 0x4D41, 0x49CC, {0xAB, 0xA3, 0x17, 0x4B, 0x94, 0x77, 0xBB, 0x08}};
static const GUID kIAudioSessionEvents = {0x24918ACC, 0x64B3, 0x37C1, {0x8C, 0xA9, 0x74, 0xA6, 0x6E, 0x99, 0x57, 0xA8}};
static const PROPERTYKEY kFriendlyName = {{0xa45c254e, 0xdf1c, 0x4efd, {0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14};
static const PROPERTYKEY kFormFactor = {{0x1da5d803, 0xd492, 0x4edd, {0x8c, 0x23, 0xe0, 0xc0, 0xff, 0xee, 0x7f, 0x0e}}, 0};

typedef HRESULT(WINAPI *ActivateFn)(LPCWSTR, REFIID, PROPVARIANT *, IActivateAudioInterfaceCompletionHandler *,
                                    IActivateAudioInterfaceAsyncOperation **);

static int fail(const char *what, HRESULT hr) {
  fprintf(stderr, "spytify-tap: %s failed (0x%08lx)\n", what, (unsigned long)hr);
  return 1;
}

// Completion receives the audio client; it must be agile, as Windows calls
// it on a thread of its own.
class Completion : public IActivateAudioInterfaceCompletionHandler {
 public:
  HANDLE done = CreateEventW(nullptr, TRUE, FALSE, nullptr);
  HRESULT result = E_FAIL;
  IAudioClient *client = nullptr;

  virtual ~Completion() { CloseHandle(done); }
  STDMETHODIMP QueryInterface(REFIID riid, void **out) override {
    if (IsEqualGUID(riid, IID_IUnknown) || IsEqualGUID(riid, kICompletionHandler) || IsEqualGUID(riid, kIAgileObject)) {
      *out = static_cast<IActivateAudioInterfaceCompletionHandler *>(this);
      AddRef();
      return S_OK;
    }
    *out = nullptr;
    return E_NOINTERFACE;
  }
  STDMETHODIMP_(ULONG) AddRef() override { return InterlockedIncrement(&refs_); }
  STDMETHODIMP_(ULONG) Release() override {
    ULONG n = InterlockedDecrement(&refs_);
    if (n == 0) delete this;
    return n;
  }
  STDMETHODIMP ActivateCompleted(IActivateAudioInterfaceAsyncOperation *op) override {
    HRESULT activated = E_FAIL;
    IUnknown *unk = nullptr;
    result = op->GetActivateResult(&activated, &unk);
    if (SUCCEEDED(result)) result = activated;
    if (SUCCEEDED(result)) result = unk->QueryInterface(kIAudioClient, reinterpret_cast<void **>(&client));
    if (unk) unk->Release();
    SetEvent(done);
    return S_OK;
  }

 private:
  LONG refs_ = 1;
};

// Out buffers the frames of one wake-up and writes them in one call.
struct Out {
  HANDLE h = GetStdHandle(STD_OUTPUT_HANDLE);
  std::vector<char> buf;
  bool flush() {
    const char *p = buf.data();
    size_t left = buf.size();
    while (left > 0) {
      DWORD n = 0;
      if (!WriteFile(h, p, left > (1u << 30) ? (1u << 30) : (DWORD)left, &n, nullptr) || n == 0) return false;
      p += n;
      left -= n;
    }
    buf.clear();
    return true;
  }
  void zeros(uint64_t frames, UINT32 frameBytes) { buf.resize(buf.size() + frames * frameBytes, 0); }
  void bytes(const BYTE *data, uint64_t n) { buf.insert(buf.end(), data, data + n); }
};

// processTree is pid and every process below it: players play from a child.
static std::set<DWORD> processTree(DWORD root) {
  std::map<DWORD, DWORD> parent;
  HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
  if (snap != INVALID_HANDLE_VALUE) {
    PROCESSENTRY32W e = {};
    e.dwSize = sizeof e;
    for (BOOL ok = Process32FirstW(snap, &e); ok; ok = Process32NextW(snap, &e)) parent[e.th32ProcessID] = e.th32ParentProcessID;
    CloseHandle(snap);
  }
  std::set<DWORD> tree = {root};
  for (bool grew = true; grew;) {
    grew = false;
    for (auto &[child, up] : parent) {
      if (child != up && tree.count(up) && !tree.count(child)) {
        tree.insert(child);
        grew = true;
      }
    }
  }
  return tree;
}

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

// sessionVolume reads (set false) or sets the master volume of every audio
// session of the tree, on every active output device.
static int sessionVolume(DWORD pid, bool set, float value) {
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  IMMDeviceEnumerator *devices = nullptr;
  hr = CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices));
  if (FAILED(hr)) return fail("MMDeviceEnumerator", hr);
  int found = 0;
  float first = 0;
  hr = eachSession(devices, processTree(pid), [&](IMMDevice *, IAudioSessionControl *control) {
    ISimpleAudioVolume *volume = nullptr;
    if (FAILED(control->QueryInterface(kISimpleAudioVolume, reinterpret_cast<void **>(&volume)))) return;
    if (set) {
      volume->SetMasterVolume(value, nullptr);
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
  return 0;
}

// An output device, its kind and state: Output, kindText, stateText,
// describe and utf8.
#include "output.h"

static HRESULT deviceOutput(IMMDeviceEnumerator *devices, const std::wstring &id, Output &o) {
  o.id = id;
  IMMDevice *device = nullptr;
  HRESULT hr = devices->GetDevice(id.c_str(), &device);
  if (FAILED(hr)) return hr;
  hr = describe(device, o);
  device->Release();
  return hr;
}

static HRESULT defaultOutput(IMMDeviceEnumerator *devices, Output &o) {
  IMMDevice *device = nullptr;
  HRESULT hr = devices->GetDefaultAudioEndpoint(eRender, eConsole, &device);
  if (FAILED(hr)) return hr;
  hr = describe(device, o);
  device->Release();
  return hr;
}

// treeDevices lists the devices the tree has audio sessions on, and the one
// it plays to now, with an active session. volume, when given, gets the
// master volume of the first session, as --get-volume reads it, or -1 when
// the tree has none.
static void treeDevices(IMMDeviceEnumerator *devices, const std::set<DWORD> &tree, std::wstring &playing,
                        std::vector<std::wstring> &sessions, float *volume = nullptr) {
  if (volume) *volume = -1;
  eachSession(devices, tree, [&](IMMDevice *device, IAudioSessionControl *control) {
    ISimpleAudioVolume *simple = nullptr;
    if (volume && *volume < 0 && SUCCEEDED(control->QueryInterface(kISimpleAudioVolume, reinterpret_cast<void **>(&simple)))) {
      float v = 0;
      if (SUCCEEDED(simple->GetMasterVolume(&v))) *volume = v;
      simple->Release();
    }
    LPWSTR id = nullptr;
    if (FAILED(device->GetId(&id))) return;
    AudioSessionState state = AudioSessionStateInactive;
    if (playing.empty() && SUCCEEDED(control->GetState(&state)) && state == AudioSessionStateActive) playing = id;
    sessions.push_back(id);
    CoTaskMemFree(id);
  });
}

// hasSession says whether the process itself, not another of its tree, has
// an audio session: Windows gives the output of a process that has one
// (getRoute).
static bool hasSession(IMMDeviceEnumerator *devices, DWORD pid) {
  bool found = false;
  eachSession(devices, std::set<DWORD>{pid}, [&](IMMDevice *, IAudioSessionControl *) { found = true; });
  return found;
}

// The output the rate comes from: Source, pickRate and sourceChanged.
#include "source.h"

// The output Windows' Volume Mixer has for the player: getRoute, setRoute.
#include "route.h"

// Plays what is recorded to the output the player had: Speaker.
#include "speaker.h"

// The default devices, kept while a cable is installed: defaults.
#include "defaults.h"

// What wakes the follower: Wake, Watched and recheck.
#include "wake.h"

// followSource reads the source each time Windows says something it reads
// changed, and every 10 s, on a thread of its own: reading the devices can
// take longer than the capture's 20 ms buffer. It says when the player's
// audio session turns active or inactive, and its volume when it changes
// (#834). With SPYTIFY_TAP_FOLLOW_TRACE
// set, it says each time it reads and why, for the CI to count.
static DWORD WINAPI followSource(void *arg) {
  Source *s = static_cast<Source *>(arg);
  IMMDeviceEnumerator *devices = nullptr;
  if (FAILED(CoInitializeEx(nullptr, COINIT_MULTITHREADED)) ||
      FAILED(CoCreateInstance(kMMDeviceEnumerator, nullptr, CLSCTX_ALL, kIMMDeviceEnumerator, reinterpret_cast<void **>(&devices)))) {
    return 0;
  }
  const bool trace = _wgetenv(L"SPYTIFY_TAP_FOLLOW_TRACE") != nullptr;
  Wake *wake = new Wake();
  wake->followed = s->device.id;
  devices->RegisterEndpointNotificationCallback(wake);
  Watched watched;
  std::set<DWORD> tree;
  bool retree = true, rearm = true;
  const char *why = "the start";
  int wasActive = -1;
  char wasVolume[16] = "";
  for (;;) {
    if (retree) tree = processTree(s->pid);
    // Registered before reading: a change after the read wakes the next.
    if (rearm) watched.arm(devices, tree, wake);
    bool active = false;
    float volume = -1;
    s->changed = sourceChanged(devices, *s, tree, active, volume);
    // What the read says, the wait, and what to read again.
    #include "follow.inc"
  }
  watched.clear(wake);
  devices->UnregisterEndpointNotificationCallback(wake);
  return 0;
}

int wmain(int argc, wchar_t **argv) {
  // Windows looks for a DLL loaded by name in the program's folder first:
  // one dropped beside the helper would load in place of Windows' own.
  // System32 alone, for every DLL loaded from here on, the system's too.
  SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32);
  // stderr unbuffered, so spytifyd reads each line as it comes.
  #include "stderr.inc"
  if (argc == 3 && wcscmp(argv[1], L"--save-defaults") == 0) return defaults(argv[2], false);
  if (argc == 3 && wcscmp(argv[1], L"--restore-defaults") == 0) return defaults(argv[2], true);
  DWORD pid = 0;
  DWORD given = 0;
  bool badRate = false, getVolume = false, setVolume = false, askRoute = false, waitSession = false;
  const wchar_t *newRoute = nullptr, *cable = nullptr, *back = nullptr;
  float volume = 0;
  for (int i = 1; i < argc; i++) {
    if (wcscmp(argv[i], L"--get-volume") == 0) {
      getVolume = true;
    } else if (wcscmp(argv[i], L"--get-route") == 0) {
      askRoute = true;
    } else if (wcscmp(argv[i], L"--wait-session") == 0) {
      waitSession = true;
    } else if (i + 1 < argc && wcscmp(argv[i], L"--set-route") == 0) {
      newRoute = argv[++i];
    } else if (i + 1 < argc && wcscmp(argv[i], L"--cable") == 0) {
      cable = argv[++i];
    } else if (i + 1 < argc && wcscmp(argv[i], L"--back") == 0) {
      back = argv[++i];
    } else if (i + 1 < argc && wcscmp(argv[i], L"--pid") == 0) {
      pid = wcstoul(argv[++i], nullptr, 10);
    } else if (i + 1 < argc && wcscmp(argv[i], L"--rate") == 0) {
      given = wcstoul(argv[++i], nullptr, 10);
      badRate = given < 8000 || given > 384000;
    } else if (i + 1 < argc && wcscmp(argv[i], L"--set-volume") == 0) {
      setVolume = true;
      volume = wcstof(argv[++i], nullptr);
    }
  }
  if (pid == 0 || badRate || (setVolume && (volume < 0 || volume > 1))) {
    fprintf(stderr, "usage: spytify-tap.exe --pid <pid> [--rate <Hz>] [--cable <id> [--back <id|->] | --wait-session] | --get-volume | --set-volume <0..1> | --get-route | --set-route <id|->\n");
    return 2;
  }
  if (getVolume || setVolume) return sessionVolume(pid, setVolume, volume);
  if (askRoute) return getRoute(pid);
  if (newRoute) return setRoute(pid, newRoute);
  _setmode(_fileno(stdout), _O_BINARY);

  HANDLE target = OpenProcess(SYNCHRONIZE, FALSE, pid);
  if (!target) {
    fprintf(stderr, "spytify-tap: process %lu is not running\n", (unsigned long)pid);
    return 3;
  }
  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  if (FAILED(hr)) return fail("CoInitializeEx", hr);
  Source *source = new Source();
  source->pid = pid;
  if (cable) source->routed = cable;
  source->waitSession = waitSession && !cable;
  const DWORD rate = pickRate(*source, given);
  if (given == 0) CloseHandle(CreateThread(nullptr, 0, followSource, source, 0, nullptr));

  HMODULE mmdevapi = LoadLibraryExW(L"Mmdevapi.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32);
  auto activate = mmdevapi ? reinterpret_cast<ActivateFn>(reinterpret_cast<void *>(GetProcAddress(mmdevapi, "ActivateAudioInterfaceAsync"))) : nullptr;
  if (!activate) {
    fprintf(stderr, "spytify-tap: ActivateAudioInterfaceAsync is missing; Windows 10 version 2004 or later is needed\n");
    return 1;
  }
  AUDIOCLIENT_ACTIVATION_PARAMS params = {};
  params.ActivationType = AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK;
  params.ProcessLoopbackParams.TargetProcessId = pid;
  params.ProcessLoopbackParams.ProcessLoopbackMode = PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE;
  PROPVARIANT pv = {};
  pv.vt = VT_BLOB;
  pv.blob.cbSize = sizeof(params);
  pv.blob.pBlobData = reinterpret_cast<BYTE *>(&params);

  Completion *completion = new Completion();
  IActivateAudioInterfaceAsyncOperation *op = nullptr;
  hr = activate(kLoopbackDevice, kIAudioClient, &pv, completion, &op);
  if (FAILED(hr)) return fail("ActivateAudioInterfaceAsync", hr);
  if (WaitForSingleObject(completion->done, 10000) != WAIT_OBJECT_0) return fail("process loopback activation", HRESULT_FROM_WIN32(WAIT_TIMEOUT));
  if (FAILED(completion->result)) return fail("process loopback activation", completion->result);
  IAudioClient *client = completion->client;

  // Process loopback has no mix format of its own: ask for float stereo at
  // rate and let Windows convert, which resamples nothing at the device's
  // mix rate.
  WAVEFORMATEX format = {};
  format.wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
  format.nChannels = 2;
  format.nSamplesPerSec = rate;
  format.wBitsPerSample = 32;
  format.nBlockAlign = format.nChannels * format.wBitsPerSample / 8;
  format.nAvgBytesPerSec = format.nSamplesPerSec * format.nBlockAlign;
  hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED,
                          AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK | AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM,
                          engineBuffer, 0, &format, nullptr);
  if (FAILED(hr)) return fail("IAudioClient::Initialize", hr);
  HANDLE ready = CreateEventW(nullptr, FALSE, FALSE, nullptr);
  hr = client->SetEventHandle(ready);
  if (FAILED(hr)) return fail("IAudioClient::SetEventHandle", hr);
  IAudioCaptureClient *capture = nullptr;
  hr = client->GetService(kIAudioCaptureClient, reinterpret_cast<void **>(&capture));
  if (FAILED(hr)) return fail("IAudioClient::GetService", hr);

  Out out;
  char header[64];
  int n = snprintf(header, sizeof header, "SPYTIFY-TAP f32le %lu %u\n", (unsigned long)rate, (unsigned)format.nChannels);
  out.bytes(reinterpret_cast<BYTE *>(header), n);
  if (!out.flush()) return 0;

  LARGE_INTEGER freq, now;
  QueryPerformanceFrequency(&freq);
  // A player that has not moved to the cable is heard already: played here
  // too, it would be heard twice. It moves once it opens its sound again, and
  // the next run of the helper plays it.
  const bool onCable = cable && _wcsicmp(source->device.id.c_str(), cable) == 0;
  if (cable && !onCable) fprintf(stderr, "spytify-tap: the player still plays to its own output; restart it to move it to the virtual cable\n");
  Speaker *speaker = onCable ? new Speaker(cable, back, rate) : nullptr;
  hr = client->Start();
  if (FAILED(hr)) return fail("IAudioClient::Start", hr);
  QueryPerformanceCounter(&now);
  // Packet timestamps are QPC values in 100 ns units.
  auto hundredNs = [&](LONGLONG qpc) { return (uint64_t)((long double)qpc * 10000000.0L / (long double)freq.QuadPart); };
  const uint64_t start = hundredNs(now.QuadPart);
  auto frameAt = [&](uint64_t t) -> uint64_t { return t <= start ? 0 : (uint64_t)((long double)(t - start) * rate / 10000000.0L); };
  // Silence is written this far behind the clock, so packets that arrive
  // late still land after it.
  const uint64_t lag = rate / 10;
  const UINT32 frameBytes = format.nBlockAlign;
  uint64_t written = 0;
  // What each 2 s of packets brings, said when it changes: spytifyd hears
  // silence alike when none come, when they are marked silent and when they
  // hold only zeros, as from a player muted in the Volume Mixer.
  enum Heard { NoPackets, MarkedSilent, Zeros, Sound };
  static const char *const heardText[] = {"no packets", "packets marked silent", "only zeros", "sound"};
  const uint64_t window = 2 * (uint64_t)rate;
  // gaps counts the packets the engine marked as following audio it
  // dropped, the reader having fallen behind; said each 2 s there is one.
  uint64_t windowEnd = window, packets = 0, marked = 0, gaps = 0;
  bool sound = false;
  int heard = -1;

  HANDLE waits[2] = {ready, target};
  for (;;) {
    DWORD w = WaitForMultipleObjects(2, waits, FALSE, idleWake);
    if (w == WAIT_OBJECT_0 + 1) {
      out.flush();
      fprintf(stderr, "spytify-tap: process %lu ended\n", (unsigned long)pid);
      return 3;
    }
    // Every packet waiting, read and placed; a failed read ends the helper.
    #include "packets.inc"
    // Only what the player played, before the silence tick.inc adds.
    if (speaker) speaker->push(out.buf);
    // Silence lag behind the clock, then what each 2 s of packets brought.
    #include "tick.inc"
    if (!out.flush()) {
      if (cable && back) giveBack(pid, cable, back);
      return 0;
    }
    if (source->changed) return 3;
  }
}
