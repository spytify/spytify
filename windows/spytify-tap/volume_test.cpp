// volume_test runs what spytify-tap.exe takes from volume.h, included as
// main.cpp includes it, with outputs and audio sessions of its own that do
// what Windows does (measured for #1147): a volume set on one of the
// player's sessions, playing or not, is kept for the player on that output,
// and the player's next session there starts from it, even once the session
// set is gone. A player keeps a session, not playing, on an output it left,
// until Windows drops it. With a file for stderr as its argument, it prints
// "ok <case>" or "FAIL <case>: <why>" for each case.
// internal/capture/tapvolume_windows_test.go builds and runs it.

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <audioclient.h>
#include <audiopolicy.h>
#include <mmdeviceapi.h>

#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <list>
#include <map>
#include <set>
#include <string>
#include <vector>

// The interface ids main.cpp defines before it includes volume.h.
static const GUID kMMDeviceEnumerator = {0xBCDE0395, 0xE52F, 0x467C, {0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}};
static const GUID kIMMDeviceEnumerator = {0xA95664D2, 0x9614, 0x4F35, {0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}};
static const GUID kIAudioSessionManager2 = {0x77AA99A0, 0x1BD6, 0x484F, {0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F}};
static const GUID kIAudioSessionControl2 = {0xbfb7ff88, 0x7239, 0x4fc9, {0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d}};
static const GUID kISimpleAudioVolume = {0x87CE5498, 0x68D6, 0x44E5, {0x92, 0x15, 0x6D, 0xA4, 0x7E, 0xF8, 0x83, 0xD8}};

template <typename... Args>
static std::string format(const char *f, Args... args) {
  char s[512];
  snprintf(s, sizeof s, f, args...);
  return s;
}

static int failures = 0;

// report prints a case's result on one line: why is what went wrong, each
// part ending in "; ".
static void report(const char *name, const std::string &why) {
  if (why.empty()) {
    printf("ok %s\n", name);
    return;
  }
  failures++;
  printf("FAIL %s: %s\n", name, why.substr(0, why.size() - 2).c_str());
}

// --- outputs and sessions of the test's own ---

static const DWORD player = 4242;

// Session is one of the player's audio sessions: the output it is on,
// whether the player plays to it, and its volume.
struct Session {
  std::wstring output;
  bool plays;
  float volume;
};

// World is what Windows holds: the active outputs, in the order it lists
// them, the player's sessions, and the volume it keeps for the player on
// each output.
struct World {
  std::vector<std::wstring> outputs;
  std::list<Session> sessions;
  std::map<std::wstring, float> kept;

  // play has the player play to output: its session there, or a new one,
  // which starts at the volume kept there. Its sessions elsewhere stay, not
  // playing.
  void play(const std::wstring &output) {
    Session *found = nullptr;
    for (Session &s : sessions) {
      s.plays = s.output == output;
      if (s.plays) found = &s;
    }
    if (!found) sessions.push_back({output, true, kept.count(output) ? kept[output] : 1.0f});
  }
  Session *on(const std::wstring &output) {
    for (Session &s : sessions) {
      if (s.output == output) return &s;
    }
    return nullptr;
  }
  std::string volume(const std::wstring &output) {
    Session *s = on(output);
    return s ? format("%.3f", s->volume) : "no session";
  }
};
static World world;

// Unknown counts references for the objects below, each of one interface
// but SessionControl.
template <class I>
struct Unknown : public I {
  ULONG refs = 1;
  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID, void **out) override {
    *out = nullptr;
    return E_NOINTERFACE;
  }
  ULONG STDMETHODCALLTYPE AddRef() override { return ++refs; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG n = --refs;
    if (n == 0) delete this;
    return n;
  }
  virtual ~Unknown() {}
};

// SessionControl is a session as the session enumerator gives it: its
// state and owner, and its volume, which Windows keeps for the player on
// the session's output as it is set.
class SessionControl final : public IAudioSessionControl2, public ISimpleAudioVolume {
 public:
  explicit SessionControl(Session *s) : s(s) {}
  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID iid, void **out) override {
    *out = nullptr;
    if (IsEqualGUID(iid, kIAudioSessionControl2)) {
      *out = static_cast<IAudioSessionControl2 *>(this);
    } else if (IsEqualGUID(iid, kISimpleAudioVolume)) {
      *out = static_cast<ISimpleAudioVolume *>(this);
    } else {
      return E_NOINTERFACE;
    }
    AddRef();
    return S_OK;
  }
  ULONG STDMETHODCALLTYPE AddRef() override { return ++refs; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG n = --refs;
    if (n == 0) delete this;
    return n;
  }
  HRESULT STDMETHODCALLTYPE GetState(AudioSessionState *out) override {
    *out = s->plays ? AudioSessionStateActive : AudioSessionStateInactive;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetDisplayName(LPWSTR *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetDisplayName(LPCWSTR, LPCGUID) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetIconPath(LPWSTR *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetIconPath(LPCWSTR, LPCGUID) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetGroupingParam(GUID *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetGroupingParam(LPCGUID, LPCGUID) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE RegisterAudioSessionNotification(IAudioSessionEvents *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE UnregisterAudioSessionNotification(IAudioSessionEvents *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetSessionIdentifier(LPWSTR *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetSessionInstanceIdentifier(LPWSTR *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetProcessId(DWORD *out) override {
    *out = player;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE IsSystemSoundsSession() override { return S_FALSE; }
  HRESULT STDMETHODCALLTYPE SetDuckingPreference(WINBOOL) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetMasterVolume(float v, LPCGUID) override {
    s->volume = v;
    world.kept[s->output] = v;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetMasterVolume(float *out) override {
    *out = s->volume;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE SetMute(const WINBOOL, LPCGUID) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetMute(WINBOOL *) override { return E_NOTIMPL; }

 private:
  ULONG refs = 1;
  Session *s;
};

struct SessionList final : public Unknown<IAudioSessionEnumerator> {
  std::vector<Session *> sessions;
  HRESULT STDMETHODCALLTYPE GetCount(int *n) override {
    *n = (int)sessions.size();
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetSession(int i, IAudioSessionControl **out) override {
    *out = static_cast<IAudioSessionControl2 *>(new SessionControl(sessions[i]));
    return S_OK;
  }
};

struct Manager final : public Unknown<IAudioSessionManager2> {
  std::wstring output;
  HRESULT STDMETHODCALLTYPE GetAudioSessionControl(LPCGUID, DWORD, IAudioSessionControl **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetSimpleAudioVolume(LPCGUID, DWORD, ISimpleAudioVolume **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetSessionEnumerator(IAudioSessionEnumerator **out) override {
    SessionList *list = new SessionList();
    for (Session &s : world.sessions) {
      if (s.output == output) list->sessions.push_back(&s);
    }
    *out = list;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE RegisterSessionNotification(IAudioSessionNotification *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE UnregisterSessionNotification(IAudioSessionNotification *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE RegisterDuckNotification(LPCWSTR, IAudioVolumeDuckNotification *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE UnregisterDuckNotification(IAudioVolumeDuckNotification *) override { return E_NOTIMPL; }
};

struct Device final : public Unknown<IMMDevice> {
  std::wstring output;
  HRESULT STDMETHODCALLTYPE Activate(REFIID iid, DWORD, PROPVARIANT *, void **out) override {
    *out = nullptr;
    if (!IsEqualGUID(iid, kIAudioSessionManager2)) return E_NOINTERFACE;
    Manager *m = new Manager();
    m->output = output;
    *out = static_cast<IAudioSessionManager2 *>(m);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OpenPropertyStore(DWORD, IPropertyStore **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetId(LPWSTR *out) override {
    const size_t n = (output.size() + 1) * sizeof(wchar_t);
    *out = static_cast<LPWSTR>(CoTaskMemAlloc(n));
    memcpy(*out, output.c_str(), n);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetState(DWORD *out) override {
    *out = DEVICE_STATE_ACTIVE;
    return S_OK;
  }
};

struct Devices final : public Unknown<IMMDeviceCollection> {
  HRESULT STDMETHODCALLTYPE GetCount(UINT *n) override {
    *n = (UINT)world.outputs.size();
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE Item(UINT i, IMMDevice **out) override {
    Device *d = new Device();
    d->output = world.outputs[i];
    *out = d;
    return S_OK;
  }
};

struct Enumerator final : public Unknown<IMMDeviceEnumerator> {
  HRESULT STDMETHODCALLTYPE EnumAudioEndpoints(EDataFlow, DWORD, IMMDeviceCollection **out) override {
    *out = new Devices();
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetDefaultAudioEndpoint(EDataFlow, ERole, IMMDevice **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetDevice(LPCWSTR, IMMDevice **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE RegisterEndpointNotificationCallback(IMMNotificationClient *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE UnregisterEndpointNotificationCallback(IMMNotificationClient *) override { return E_NOTIMPL; }
};

// What volume.h calls, as main.cpp defines it before it.
static int fail(const char *what, HRESULT hr) {
  fprintf(stderr, "spytify-tap: %s failed (0x%08lx)\n", what, (unsigned long)hr);
  return 1;
}

static std::set<DWORD> processTree(DWORD root) { return {root}; }

static HRESULT createEnumerator(REFCLSID clsid, LPUNKNOWN, DWORD, REFIID iid, LPVOID *out) {
  *out = nullptr;
  if (!IsEqualGUID(clsid, kMMDeviceEnumerator) || !IsEqualGUID(iid, kIMMDeviceEnumerator)) return E_NOINTERFACE;
  *out = static_cast<IMMDeviceEnumerator *>(new Enumerator());
  return S_OK;
}

// said keeps what volume.h prints, apart from the cases' lines.
static std::string said;
static int say(const char *f, ...) {
  char s[512];
  va_list args;
  va_start(args, f);
  const int n = vsnprintf(s, sizeof s, f, args);
  va_end(args);
  said += s;
  return n;
}

#define CoCreateInstance createEnumerator
#define printf say
#include "volume.h"
#undef CoCreateInstance
#undef printf

// --- the cases ---

static const std::wstring cable = L"{cable}", headset = L"{headset}";

// setVolume runs --set-volume v on outputs, all when none, and says how it
// went wrong, if it did, and what it printed.
static std::string setVolume(const char *as, float v, int code, std::set<std::wstring> outputs = {}) {
  said.clear();
  const int got = sessionVolume(player, true, v, outputs);
  return got == code ? "" : format("%s exits %d, want %d; ", as, got, code);
}

static std::string want(const char *what, const std::string &got, const char *wanted) {
  return got == wanted ? "" : format("%s \"%s\", want \"%s\"; ", what, got.c_str(), wanted);
}

// The player left the cable for the headset, keeping its session on the
// cable. An ad's mute sets both sessions, so the ad stays silent should the
// player go back to the cable, and says both outputs: Windows keeps the 0
// for the player on each (#1147).
static void muteCase() {
  world = World();
  world.outputs = {cable, headset};
  world.play(cable);
  world.play(headset);
  std::string why = setVolume("the mute", 0, 0);
  why += want("the mute prints", said, "{cable}\n{headset}\n");
  why += want("the cable's volume after the mute is", world.volume(cable), "0.000");
  why += want("the headset's volume after the mute is", world.volume(headset), "0.000");
  report("the mute sets every session and says each output it set", why);
}

// The headset was gone when the ad ended, with the 0 Windows keeps for the
// player there. Back, it gets the volume alone: the cable's is the user's
// again, whatever they set since.
static void giveBackCase() {
  world = World();
  world.outputs = {cable, headset};
  world.play(cable);
  world.play(headset);
  world.on(cable)->volume = 0.4f;
  world.on(headset)->volume = 0;
  std::string why = setVolume("the volume given back", 1, 0, {headset});
  why += want("the volume given back prints", said, "{headset}\n");
  why += want("the headset's volume is", world.volume(headset), "1.000");
  why += want("the cable's volume is", world.volume(cable), "0.400");
  report("the volume given back to an output named sets that output alone", why);
}

// The player has no session on the output named yet: nothing is set, and
// the exit says so, as for a player with no session at all.
static void notThereCase() {
  world = World();
  world.outputs = {cable, headset};
  world.play(cable);
  world.on(cable)->volume = 0.4f;
  std::string why = setVolume("the volume given back", 1, 4, {headset});
  why += want("the volume given back prints", said, "");
  why += want("the cable's volume is", world.volume(cable), "0.400");
  report("an output named where the player has no session is left alone", why);
}

int main(int argc, char **argv) {
  if (argc != 2) {
    fprintf(stderr, "usage: volume_test <file for stderr>\n");
    return 2;
  }
  if (!freopen(argv[1], "wb", stderr)) return 2;
  setvbuf(stdout, nullptr, _IONBF, 0);
  muteCase();
  giveBackCase();
  notThereCase();
  return failures > 0 ? 1 : 0;
}
