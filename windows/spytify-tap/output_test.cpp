// output_test runs what spytify-tap.exe takes from output.h, source.h and
// stderr.inc, included as main.cpp includes them, with output devices of
// its own: what a device says of itself (describe), the rate a recording
// takes and the output said with it (pickRate), and when the recording must
// start again (sourceChanged). With a file for stderr as its argument, it
// prints "ok <case>" or "FAIL <case>: <why>" for each case. With --pipe, it
// runs stderr.inc, writes one line on stderr and waits for stdin to end, as
// the helper waits while spytifyd reads it.
// internal/capture/tapoutput_windows_test.go builds and runs it.

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <audioclient.h>
#include <audiopolicy.h>
#include <mmdeviceapi.h>

#include <atomic>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <map>
#include <set>
#include <string>
#include <vector>

// The interface ids and property keys main.cpp defines before it includes
// output.h and source.h.
static const GUID kIAudioClient = {0x1CB9AD4C, 0xDBFA, 0x4c32, {0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}};
static const GUID kMMDeviceEnumerator = {0xBCDE0395, 0xE52F, 0x467C, {0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}};
static const GUID kIMMDeviceEnumerator = {0xA95664D2, 0x9614, 0x4F35, {0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}};
static const PROPERTYKEY kFriendlyName = {{0xa45c254e, 0xdf1c, 0x4efd, {0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14};
static const PROPERTYKEY kFormFactor = {{0x1da5d803, 0xd492, 0x4edd, {0x8c, 0x23, 0xe0, 0xc0, 0xff, 0xee, 0x7f, 0x0e}}, 0};
static const PROPERTYKEY kEnumeratorName = {{0xa45c254e, 0xdf1c, 0x4efd, {0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 24};

#include "rate.h"
#include "output.h"

template <typename... Args>
static std::string format(const char *f, Args... args) {
  char s[512];
  snprintf(s, sizeof s, f, args...);
  return s;
}

static int failures = 0;

// report prints a case's result on one line: a new line in why is "\n".
static void report(const char *name, const std::string &why) {
  if (why.empty()) {
    printf("ok %s\n", name);
    return;
  }
  failures++;
  std::string line;
  for (char c : why) line += c == '\n' ? std::string("\\n") : std::string(1, c);
  printf("FAIL %s: %s\n", name, line.c_str());
}

static const char *errPath;

// said runs f and gives what it wrote to stderr.
template <class F>
static std::string said(F f) {
  fflush(stderr);
  if (!freopen(errPath, "wb", stderr)) return "<stderr could not be reopened>";
  f();
  fflush(stderr);
  std::string s;
  FILE *in = fopen(errPath, "rb");
  if (!in) return "<stderr could not be read>";
  char b[4096];
  for (size_t n; (n = fread(b, 1, sizeof b, in)) > 0;) s.append(b, n);
  fclose(in);
  return s;
}

static std::string quoted(const std::string &s) { return s.empty() ? "nothing" : "\"" + s + "\""; }

static std::string want(const char *what, const std::string &got, const std::string &wanted) {
  if (got == wanted) return "";
  return format("%s %s, want %s", what, quoted(got).c_str(), quoted(wanted).c_str());
}

static wchar_t *taskString(const std::wstring &s) {
  wchar_t *p = static_cast<wchar_t *>(CoTaskMemAlloc((s.size() + 1) * sizeof(wchar_t)));
  memcpy(p, s.c_str(), (s.size() + 1) * sizeof(wchar_t));
  return p;
}

static bool sameKey(const PROPERTYKEY &a, const PROPERTYKEY &b) { return IsEqualGUID(a.fmtid, b.fmtid) && a.pid == b.pid; }

// --- output devices of the test's own ---

// Client is the audio client a Device activates: it gives its mix rate.
class Client final : public IAudioClient {
 public:
  explicit Client(DWORD rate) : rate(rate) {}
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
  HRESULT STDMETHODCALLTYPE Initialize(AUDCLNT_SHAREMODE, DWORD, REFERENCE_TIME, REFERENCE_TIME, const WAVEFORMATEX *, LPCGUID) override {
    return E_NOTIMPL;
  }
  HRESULT STDMETHODCALLTYPE GetBufferSize(UINT32 *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetStreamLatency(REFERENCE_TIME *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetCurrentPadding(UINT32 *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE IsFormatSupported(AUDCLNT_SHAREMODE, const WAVEFORMATEX *, WAVEFORMATEX **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetMixFormat(WAVEFORMATEX **mix) override {
    *mix = static_cast<WAVEFORMATEX *>(CoTaskMemAlloc(sizeof(WAVEFORMATEX)));
    **mix = {};
    (*mix)->wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
    (*mix)->nChannels = 2;
    (*mix)->nSamplesPerSec = rate;
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetDevicePeriod(REFERENCE_TIME *, REFERENCE_TIME *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE Start() override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE Stop() override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE Reset() override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE SetEventHandle(HANDLE) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetService(REFIID, void **) override { return E_NOTIMPL; }

 private:
  ULONG refs = 1;
  DWORD rate;
};

// Device is an output device: its id, the name the user gave it, its kind
// (EndpointFormFactor), or none, the bus it is on (its enumerator's name),
// or none when empty, its state, and its mix rate, or 0 for one whose audio
// client cannot be activated, as an unplugged device's.
struct Device : public IMMDevice {
  std::wstring id, name, bus;
  bool hasKind = true;
  UINT kind = 1;  // Speakers
  DWORD state = DEVICE_STATE_ACTIVE;
  DWORD rate = 48000;

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID, void **out) override {
    *out = nullptr;
    return E_NOINTERFACE;
  }
  ULONG STDMETHODCALLTYPE AddRef() override { return 1; }
  ULONG STDMETHODCALLTYPE Release() override { return 1; }
  HRESULT STDMETHODCALLTYPE Activate(REFIID iid, DWORD, PROPVARIANT *, void **out) override {
    *out = nullptr;
    if (!IsEqualGUID(iid, kIAudioClient)) return E_NOINTERFACE;
    if (rate == 0) return AUDCLNT_E_DEVICE_INVALIDATED;
    *out = static_cast<IAudioClient *>(new Client(rate));
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OpenPropertyStore(DWORD, IPropertyStore **props) override;
  HRESULT STDMETHODCALLTYPE GetId(LPWSTR *out) override {
    *out = taskString(id);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE GetState(DWORD *out) override {
    *out = state;
    return S_OK;
  }
};

// Props are a Device's properties: its name, its kind and its bus.
class Props final : public IPropertyStore {
 public:
  explicit Props(const Device &d) : d(d) {}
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
  HRESULT STDMETHODCALLTYPE GetCount(DWORD *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetAt(DWORD, PROPERTYKEY *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetValue(REFPROPERTYKEY key, PROPVARIANT *v) override {
    PropVariantInit(v);
    if (sameKey(key, kFriendlyName)) {
      v->vt = VT_LPWSTR;
      v->pwszVal = taskString(d.name);
    } else if (sameKey(key, kFormFactor) && d.hasKind) {
      v->vt = VT_UI4;
      v->ulVal = d.kind;
    } else if (sameKey(key, kEnumeratorName) && !d.bus.empty()) {
      v->vt = VT_LPWSTR;
      v->pwszVal = taskString(d.bus);
    }
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE SetValue(REFPROPERTYKEY, REFPROPVARIANT) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE Commit() override { return E_NOTIMPL; }

 private:
  ULONG refs = 1;
  const Device &d;
};

HRESULT STDMETHODCALLTYPE Device::OpenPropertyStore(DWORD, IPropertyStore **props) {
  *props = new Props(*this);
  return S_OK;
}

// Enumerator is what pickRate creates and releases; the functions below
// read the world instead.
struct Enumerator : public IMMDeviceEnumerator {
  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID, void **out) override {
    *out = nullptr;
    return E_NOINTERFACE;
  }
  ULONG STDMETHODCALLTYPE AddRef() override { return 1; }
  ULONG STDMETHODCALLTYPE Release() override { return 1; }
  HRESULT STDMETHODCALLTYPE EnumAudioEndpoints(EDataFlow, DWORD, IMMDeviceCollection **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetDefaultAudioEndpoint(EDataFlow, ERole, IMMDevice **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE GetDevice(LPCWSTR, IMMDevice **) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE RegisterEndpointNotificationCallback(IMMNotificationClient *) override { return E_NOTIMPL; }
  HRESULT STDMETHODCALLTYPE UnregisterEndpointNotificationCallback(IMMNotificationClient *) override { return E_NOTIMPL; }
};

// World is what Windows would answer: the outputs, the default one, the one
// the player plays to with an active session, the outputs it has sessions
// on, and its volume. created is what creating the enumerator gives.
struct World {
  std::map<std::wstring, Device> devices;
  std::wstring byDefault, playing;
  std::vector<std::wstring> sessions;
  // childOnly: the sessions are another process's of the player's tree,
  // not the player's own (hasSession).
  bool childOnly = false;
  float volume = 1;
  HRESULT created = S_OK;
  Enumerator enumerator;
};
static World world;

static Device &device(const wchar_t *id, const wchar_t *name, UINT kind, DWORD rate) {
  Device &d = world.devices[id];
  d.id = id;
  d.name = name;
  d.kind = kind;
  d.rate = rate;
  return d;
}

// What source.h calls, as main.cpp defines them before it, on the world.
static std::set<DWORD> processTree(DWORD root) { return {root}; }

static HRESULT deviceOutput(IMMDeviceEnumerator *, const std::wstring &id, Output &o) {
  o.id = id;
  auto d = world.devices.find(id);
  if (d == world.devices.end()) return HRESULT_FROM_WIN32(ERROR_NOT_FOUND);
  return describe(&d->second, o);
}

static HRESULT defaultOutput(IMMDeviceEnumerator *devices, Output &o) {
  if (world.byDefault.empty()) return HRESULT_FROM_WIN32(ERROR_NOT_FOUND);
  return deviceOutput(devices, world.byDefault, o);
}

static void treeDevices(IMMDeviceEnumerator *, const std::set<DWORD> &, std::wstring &playing, std::vector<std::wstring> &sessions,
                        float *volume = nullptr) {
  if (volume) *volume = world.sessions.empty() ? -1 : world.volume;
  playing = world.playing;
  sessions = world.sessions;
}

static bool hasSession(IMMDeviceEnumerator *, DWORD) { return !world.sessions.empty() && !world.childOnly; }

static HRESULT createEnumerator(REFCLSID clsid, LPUNKNOWN, DWORD, REFIID iid, LPVOID *out) {
  *out = nullptr;
  if (!IsEqualGUID(clsid, kMMDeviceEnumerator) || !IsEqualGUID(iid, kIMMDeviceEnumerator)) return E_NOINTERFACE;
  if (FAILED(world.created)) return world.created;
  *out = static_cast<IMMDeviceEnumerator *>(&world.enumerator);
  return S_OK;
}

#define CoCreateInstance createEnumerator
#include "source.h"
#undef CoCreateInstance

// --- output.h: what a device says of itself ---

static void outputCases() {
  {
    Device d;
    d.id = L"{headphones}";
    d.name = L"My Headphones";
    d.kind = 3;
    d.bus = L"BTHENUM";
    d.state = DEVICE_STATE_ACTIVE;
    d.rate = 44100;
    Output o;
    HRESULT hr = describe(&d, o);
    std::string why;
    if (FAILED(hr) || o.id != d.id || o.name != "My Headphones" || o.rate != 44100 || o.kind != 3 || o.bus != "BTHENUM" ||
        o.state != DEVICE_STATE_ACTIVE)
      why = format("0x%08lx, id %ls, name %s, rate %lu, kind %u, bus %s, state %lu; want 0, {headphones}, My Headphones, 44100, 3, BTHENUM, 1",
                   (unsigned long)hr, o.id.c_str(), o.name.c_str(), (unsigned long)o.rate, o.kind, o.bus.c_str(), (unsigned long)o.state);
    report("a device says its id, name, mix rate, kind, bus and state", why);
  }
  {
    Device d;
    d.id = L"{gone}";
    d.name = L"Dock";
    d.hasKind = false;
    d.state = DEVICE_STATE_UNPLUGGED;
    d.rate = 0;
    Output o;
    HRESULT hr = describe(&d, o);
    std::string why;
    if (hr != AUDCLNT_E_DEVICE_INVALIDATED || o.rate != 0 || o.kind != 10 || !o.bus.empty() || o.state != DEVICE_STATE_UNPLUGGED)
      why = format("0x%08lx, rate %lu, kind %u, bus %s, state %lu; want 0x%08lx, 0, 10, none, %lu", (unsigned long)hr, (unsigned long)o.rate,
                   o.kind, quoted(o.bus).c_str(), (unsigned long)o.state, (unsigned long)AUDCLNT_E_DEVICE_INVALIDATED,
                   (unsigned long)DEVICE_STATE_UNPLUGGED);
    report("an unplugged device with no kind and no bus says its state, no rate and why", why);
  }
  {
    // The enumerators Windows gave this repository's test PC (USB,
    // BTHENUM, BTHHFENUM, HDAUDIO, ROOT), others it may give, and names
    // that would not fit in the helper's line.
    std::string got;
    for (const char *bus : {"USB", "BTHENUM", "BTHHFENUM", "BTHLEDEVICE", "usb", "HDAUDIO", "ROOT", "SWD", "INTELAUDIO", "", "A B,C\n",
                            ", ", "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"})
      got += busText(bus) + "|";
    report("each bus is said in words, Bluetooth and USB by their names and any other by its enumerator's",
           want("buses", got,
                "over USB|over Bluetooth|over Bluetooth|over Bluetooth|over USB|on HDAUDIO|on ROOT|on SWD|on INTELAUDIO||on ABC||"
                "on ABCDEFGHIJKLMNOPQRSTUVWXYZ012345|"));
  }
  {
    std::string got;
    for (UINT k : {0u, 1u, 2u, 3u, 4u, 5u, 6u, 7u, 8u, 9u, 10u, 11u}) got += std::string(kindText(k)) + "|";
    report("each kind is said in words",
           want("kinds", got,
                "a network device|speakers|a line output|headphones|a microphone|a headset|a handset|a digital output|"
                "an S/PDIF output|a display (HDMI or DisplayPort)|a device of unknown kind|a device of unknown kind|"));
  }
  {
    std::string got;
    for (DWORD s : {(DWORD)DEVICE_STATE_ACTIVE, (DWORD)DEVICE_STATE_DISABLED, (DWORD)DEVICE_STATE_NOTPRESENT,
                    (DWORD)DEVICE_STATE_UNPLUGGED, (DWORD)0})
      got += std::string(stateText(s)) + "|";
    report("each state is said in words", want("states", got, "active|disabled|not present|unplugged|in no known state|"));
  }
}

// --- source.h: the rate, the output said with it, and when to start again ---

// setWorld gives a player that plays to its headphones at 44.1 kHz while
// the default output, speakers, mixes at 48 kHz.
static void setWorld() {
  world = World();
  device(L"{speakers}", L"Desk Speakers", 1, 48000);
  device(L"{headphones}", L"My Headphones", 3, 44100);
  world.byDefault = L"{speakers}";
  world.playing = L"{headphones}";
  world.sessions = {L"{headphones}"};
  world.volume = 0.85f;
}

static std::string picked(DWORD given, DWORD &rate, Source &s) {
  s.pid = 4242;
  return said([&] { rate = pickRate(s, given); });
}

static void sourceCases() {
  {
    setWorld();
    Source s;
    DWORD rate = 0;
    std::string err = picked(0, rate, s);
    std::string why = want("stderr", err,
                           "spytify-tap: recording 4242 at 44100 Hz, the mix rate of My Headphones\n"
                           "spytify-tap: the output is headphones, active\n");
    if (why.empty() && (rate != 44100 || s.device.id != L"{headphones}" || s.defaultAtStart != L"{speakers}"))
      why = format("rate %lu from %ls, default at start %ls; want 44100 from {headphones}, {speakers}", (unsigned long)rate,
                   s.device.id.c_str(), s.defaultAtStart.c_str());
    report("a recording takes the mix rate of the output the player plays to, and says its kind and state", why);
  }
  {
    setWorld();
    world.devices[L"{headphones}"].bus = L"USB";
    world.devices[L"{headphones}"].kind = 5;
    Source s;
    DWORD rate = 0;
    report("the output's bus is said after its kind and state, never with its name",
           want("stderr", picked(0, rate, s),
                "spytify-tap: recording 4242 at 44100 Hz, the mix rate of My Headphones\n"
                "spytify-tap: the output is a headset, active, over USB\n"));
  }
  {
    setWorld();
    world.devices[L"{headphones}"].bus = L"BTHENUM";
    Source s;
    DWORD rate = 0;
    report("a Bluetooth output is said to be over Bluetooth",
           want("stderr", picked(0, rate, s),
                "spytify-tap: recording 4242 at 44100 Hz, the mix rate of My Headphones\n"
                "spytify-tap: the output is headphones, active, over Bluetooth\n"));
  }
  {
    setWorld();
    world.devices[L"{speakers}"].bus = L"ROOT";
    world.playing.clear();
    world.sessions.clear();
    Source s;
    DWORD rate = 0;
    report("the default output's bus is said by its enumerator's name",
           want("stderr", picked(0, rate, s),
                "spytify-tap: recording 4242 at 48000 Hz, the mix rate of Desk Speakers, the default output\n"
                "spytify-tap: the output is speakers, active, on ROOT\n"));
  }
  {
    setWorld();
    world.playing.clear();
    Source s;
    DWORD rate = 0;
    std::string err = picked(0, rate, s);
    report("a paused player's recording takes the rate of the output its session is on",
           want("stderr", err,
                "spytify-tap: recording 4242 at 44100 Hz, the mix rate of My Headphones\n"
                "spytify-tap: the output is headphones, active\n"));
  }
  {
    setWorld();
    world.playing.clear();
    world.sessions.clear();
    Source s;
    DWORD rate = 0;
    std::string err = picked(0, rate, s);
    std::string why = want("stderr", err,
                           "spytify-tap: recording 4242 at 48000 Hz, the mix rate of Desk Speakers, the default output\n"
                           "spytify-tap: the output is speakers, active\n");
    if (why.empty() && (rate != 48000 || s.device.id != L"{speakers}"))
      why = format("rate %lu from %ls; want 48000 from {speakers}", (unsigned long)rate, s.device.id.c_str());
    report("a player with no session yet is recorded at the default output's rate", why);
  }
  {
    setWorld();
    Source s;
    DWORD rate = 0;
    std::string err = picked(32000, rate, s);
    report("--rate is taken as it is",
           want("stderr", err,
                "spytify-tap: recording 4242 at 32000 Hz, as --rate asks\n"
                "spytify-tap: the output is headphones, active\n"));
  }
  {
    setWorld();
    world.created = E_FAIL;
    Source s;
    DWORD rate = 0;
    std::string err = picked(0, rate, s);
    report("with no output device to ask, 48 kHz and why",
           want("stderr", err, "spytify-tap: recording 4242 at 48000 Hz: no output device gives its mix rate (0x80004005)\n"));
  }

  // changed runs sourceChanged on a source picked from setWorld's world,
  // after change alters it.
  struct Changed {
    bool restart = false, active = false;
    float volume = 0;
    std::string err;
  };
  auto changed = [](void (*change)()) {
    setWorld();
    Source s;
    DWORD rate = 0;
    picked(0, rate, s);
    change();
    Changed c;
    c.err = said([&] { c.restart = sourceChanged(&world.enumerator, s, processTree(s.pid), c.active, c.volume); });
    return c;
  };
  auto restart = [](const Changed &c, bool restart, const char *line) {
    std::string why = want("stderr", c.err, line);
    if (why.empty() && c.restart != restart) why = format("restart %d, want %d", (int)c.restart, (int)restart);
    return why;
  };
  {
    Changed c = changed([] {});
    std::string why = restart(c, false, "");
    if (why.empty() && (!c.active || c.volume != 0.85f)) why = format("active %d, volume %.3f; want 1, 0.850", (int)c.active, c.volume);
    report("the same output, state and rate keep the recording going, the player playing at its volume", why);
  }
  {
    Changed c = changed([] { world.playing.clear(); });
    std::string why = restart(c, false, "");
    if (why.empty() && c.active) why = "active 1, want 0";
    report("a player that stops playing to its output goes on being recorded, no longer active", why);
  }
  report("an output unplugged starts the recording again, saying so",
         restart(changed([] { world.devices[L"{headphones}"].state = DEVICE_STATE_UNPLUGGED; }), true,
                 "spytify-tap: the output is unplugged now\n"));
  report("an output disabled starts the recording again, saying so",
         restart(changed([] { world.devices[L"{headphones}"].state = DEVICE_STATE_DISABLED; }), true,
                 "spytify-tap: the output is disabled now\n"));
  report("the player on another output starts the recording again",
         restart(changed([] {
                   world.playing = L"{speakers}";
                   world.sessions = {L"{speakers}"};
                 }),
                 true, "spytify-tap: the output device of process 4242 changed\n"));
  report("the output mixing at another rate starts the recording again",
         restart(changed([] { world.devices[L"{headphones}"].rate = 48000; }), true, "spytify-tap: My Headphones now mixes at 48000 Hz\n"));

  // player.protect_output: the player was sent to a virtual cable (--cable),
  // or could not be yet (--wait-session).
  auto cabled = [](Source &s, DWORD &rate) {
    device(L"{cable}", L"CABLE Input", 1, 44100);
    s.routed = L"{cable}";
    return picked(0, rate, s);
  };
  {
    setWorld();
    world.playing.clear();
    world.sessions.clear();
    Source s;
    DWORD rate = 0;
    std::string err = cabled(s, rate);
    std::string why = want("stderr", err,
                           "spytify-tap: recording 4242 at 44100 Hz, the mix rate of CABLE Input\n"
                           "spytify-tap: the output is speakers, active\n");
    if (why.empty() && s.device.id != L"{cable}") why = format("recorded from %ls, want {cable}", s.device.id.c_str());
    report("a player with no session yet, sent to the cable, is recorded from it", why);
  }
  {
    setWorld();
    world.playing.clear();
    Source s;
    DWORD rate = 0;
    std::string err = cabled(s, rate);
    std::string why = want("stderr", err,
                           "spytify-tap: recording 4242 at 44100 Hz, the mix rate of My Headphones\n"
                           "spytify-tap: the output is headphones, active\n");
    if (why.empty() && s.device.id != L"{headphones}") why = format("recorded from %ls, want {headphones}", s.device.id.c_str());
    report("a paused player sent to the cable, with its session still on its own output, is recorded there", why);
  }
  {
    setWorld();
    Source s;
    DWORD rate = 0;
    cabled(s, rate);
    world.playing.clear();
    bool active = true;
    float volume = 0;
    bool again = false;
    std::string err = said([&] { again = sourceChanged(&world.enumerator, s, processTree(s.pid), active, volume); });
    std::string why = want("stderr", err, "");
    if (why.empty() && again) why = "restart 1, want 0";
    report("a player that pauses on its own output after it was sent to the cable goes on being recorded", why);
  }
  {
    setWorld();
    world.playing.clear();
    world.sessions.clear();
    Source s;
    s.waitSession = true;
    DWORD rate = 0;
    picked(0, rate, s);
    world.playing = L"{speakers}";
    world.sessions = {L"{speakers}"};
    bool active = false;
    float volume = 0;
    bool again = false;
    std::string err = said([&] { again = sourceChanged(&world.enumerator, s, processTree(s.pid), active, volume); });
    std::string why = want("stderr", err, "spytify-tap: process 4242 has an audio session now\n");
    if (why.empty() && !again) why = "restart 0, want 1";
    report("--wait-session starts the recording again once the player has an audio session", why);
  }
  {
    // Found just before it opened its sound, the player has a session by
    // the time this run starts: the follower's first read ends the run.
    setWorld();
    Source s;
    s.waitSession = true;
    DWORD rate = 0;
    picked(0, rate, s);
    bool active = false;
    float volume = 0;
    bool again = false;
    std::string err = said([&] { again = sourceChanged(&world.enumerator, s, processTree(s.pid), active, volume); });
    std::string why = want("stderr", err, "spytify-tap: process 4242 has an audio session now\n");
    if (why.empty() && !again) why = "restart 0, want 1";
    report("--wait-session ends the run at once when the player already has an audio session", why);
  }
  {
    setWorld();
    world.childOnly = true;
    Source s;
    s.waitSession = true;
    DWORD rate = 0;
    picked(0, rate, s);
    bool active = false;
    float volume = 0;
    bool again = false;
    std::string err = said([&] { again = sourceChanged(&world.enumerator, s, processTree(s.pid), active, volume); });
    std::string why = want("stderr", err, "");
    if (why.empty() && again) why = "restart 1, want 0";
    report("--wait-session goes on while only another process of the player's tree has an audio session", why);
  }
}

// --- stderr.inc: what spytifyd reads while the helper runs ---

static int pipeMode() {
  // The C runtime that scripts/build-windows.sh's MinGW-w64 links buffers
  // stderr when it is a pipe; newer ones, such as MSYS2's, do not. stderr
  // is buffered first, as there, so stderr.inc is what lets the line out.
  static char buffered[4096];
  setvbuf(stderr, buffered, _IOFBF, sizeof buffered);
#include "stderr.inc"
  fprintf(stderr, "spytify-tap: recording 4242 at 48000 Hz, the mix rate of a device\n");
  char c;
  while (fread(&c, 1, 1, stdin) == 1) {
  }
  return 0;
}

int main(int argc, char **argv) {
  if (argc == 2 && strcmp(argv[1], "--pipe") == 0) return pipeMode();
  if (argc != 2) {
    fprintf(stderr, "usage: output_test <file for stderr> | --pipe\n");
    return 2;
  }
  errPath = argv[1];
  setvbuf(stdout, nullptr, _IONBF, 0);
  outputCases();
  sourceCases();
  return failures > 0 ? 1 : 0;
}
