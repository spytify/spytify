// loops_test runs what spytify-tap.exe's two loops take from wake.h,
// engine.h, follow.inc, packets.inc, hear.inc and tick.inc, each fragment
// included in a loop of its own as main.cpp includes it, and prints "ok
// <case>" or "FAIL <case>: <why>" for each case. What the loops say on
// stderr goes to the file named by its argument, and is read back from
// there. internal/capture/taploops_windows_test.go builds and runs it.

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <audioclient.h>
#include <audiopolicy.h>
#include <mmdeviceapi.h>

#include <algorithm>
#include <atomic>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <set>
#include <string>
#include <vector>

// The interface ids main.cpp defines before it includes wake.h.
static const GUID kIAudioSessionManager2 = {0x77AA99A0, 0x1BD6, 0x484F, {0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F}};
static const GUID kIAudioSessionControl2 = {0xbfb7ff88, 0x7239, 0x4fc9, {0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d}};
static const GUID kIMMNotificationClient = {0x7991EEC9, 0x7E89, 0x4D85, {0x83, 0x90, 0x6C, 0x70, 0x3C, 0xEC, 0x60, 0xC0}};
static const GUID kIAudioSessionNotification = {0x641DD20B, 0x4D41, 0x49CC, {0xAB, 0xA3, 0x17, 0x4B, 0x94, 0x77, 0xBB, 0x08}};
static const GUID kIAudioSessionEvents = {0x24918ACC, 0x64B3, 0x37C1, {0x8C, 0xA9, 0x74, 0xA6, 0x6E, 0x99, 0x57, 0xA8}};

#include "engine.h"
#include "wake.h"
#include "placement.h"

// fail as main.cpp defines it, which packets.inc returns.
static int fail(const char *what, HRESULT hr) {
  fprintf(stderr, "spytify-tap: %s failed (0x%08lx)\n", what, (unsigned long)hr);
  return 1;
}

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

// lines gives the lines of s that contain part.
static std::string lines(const std::string &s, const char *part) {
  std::string out;
  for (size_t at = 0; at < s.size();) {
    size_t end = s.find('\n', at);
    if (end == std::string::npos) end = s.size();
    std::string line = s.substr(at, end - at);
    if (line.find(part) != std::string::npos) out += line + "\n";
    at = end + 1;
  }
  return out;
}

static std::string want(const char *what, const std::string &got, const std::string &wanted) {
  if (got == wanted) return "";
  return format("%s %s, want %s", what, got.empty() ? "nothing" : ("\"" + got + "\"").c_str(),
                wanted.empty() ? "nothing" : ("\"" + wanted + "\"").c_str());
}

// --- wake.h: what wakes the follower ---

// woke says how w stands after a callback: what to read again, and whether
// its event is set, which it stays until the follower resets it.
static std::string woke(Wake &w, bool devices, bool sessions, bool event) {
  bool set = WaitForSingleObject(w.event, 0) == WAIT_OBJECT_0;
  if (w.devices == devices && w.sessions == sessions && set == event) return "";
  return format("devices %d, sessions %d, event set %d; want %d, %d, %d", (int)w.devices, (int)w.sessions, (int)set, devices,
                sessions, event);
}

static void wakeCases() {
  {
    Wake w;
    w.OnSessionCreated(nullptr);
    report("a new audio session wakes the follower to take the process tree again", woke(w, false, true, true));
  }
  {
    Wake w;
    w.OnSessionDisconnected(DisconnectReasonSessionDisconnected);
    report("an audio session gone wakes the follower to take the process tree again", woke(w, false, true, true));
  }
  {
    Wake w;
    w.OnStateChanged(AudioSessionStateActive);
    report("a session turning active or inactive wakes the follower for one read", woke(w, false, false, true));
  }
  {
    Wake w;
    w.OnSimpleVolumeChanged(0.5f, FALSE, nullptr);
    report("the player's volume changed wakes the follower for one read", woke(w, false, false, true));
  }
  {
    std::string why;
    for (int i = 0; i < 3 && why.empty(); i++) {
      Wake w;
      if (i == 0) w.OnDeviceAdded(L"{added}");
      if (i == 1) w.OnDeviceRemoved(L"{removed}");
      if (i == 2) w.OnDeviceStateChanged(L"{disabled}", DEVICE_STATE_DISABLED);
      why = woke(w, true, false, true);
      if (!why.empty()) why = format("%s: %s", i == 0 ? "added" : i == 1 ? "removed" : "disabled", why.c_str());
    }
    report("an output added, removed, enabled or disabled wakes the follower to register again", why);
  }
  {
    Wake out, in;
    out.OnDefaultDeviceChanged(eRender, eConsole, L"{speakers}");
    in.OnDefaultDeviceChanged(eCapture, eConsole, L"{microphone}");
    std::string why = woke(out, true, false, true);
    if (why.empty() && !(why = woke(in, false, false, false)).empty()) why = "another default input: " + why;
    report("another default output wakes the follower to register again, another default input does not", why);
  }
  {
    Wake w;
    w.followed = L"{followed}";
    PROPERTYKEY key = {};
    w.OnPropertyValueChanged(L"{another}", key);
    w.OnPropertyValueChanged(nullptr, key);
    std::string why = woke(w, false, false, false);
    if (why.empty()) {
      w.OnPropertyValueChanged(L"{followed}", key);
      why = woke(w, false, false, true);
    } else {
      why = "another output's property: " + why;
    }
    report("a property of the followed output wakes the follower, another output's does not", why);
  }
  {
    Wake w;
    float volumes[2] = {0.5f, 0.5f};
    w.OnDisplayNameChanged(L"name", nullptr);
    w.OnIconPathChanged(L"icon", nullptr);
    w.OnChannelVolumeChanged(2, volumes, 0, nullptr);
    w.OnGroupingParamChanged(nullptr, nullptr);
    report("a session's name, icon, channel volumes or grouping wake nothing", woke(w, false, false, false));
  }
  {
    Wake w;
    std::string why;
    struct {
      const GUID *id;
      void *want;
    } asks[] = {
        {&IID_IUnknown, static_cast<IMMNotificationClient *>(&w)},
        {&kIMMNotificationClient, static_cast<IMMNotificationClient *>(&w)},
        {&kIAudioSessionNotification, static_cast<IAudioSessionNotification *>(&w)},
        {&kIAudioSessionEvents, static_cast<IAudioSessionEvents *>(&w)},
        {&kIAudioSessionControl2, nullptr},
    };
    for (auto &a : asks) {
      void *got = &w;
      HRESULT hr = w.QueryInterface(*a.id, &got);
      if (got != a.want || (a.want ? hr != S_OK : hr != E_NOINTERFACE)) why = format("ask %d gave %p (0x%08lx), want %p", (int)(&a - asks), got, (unsigned long)hr, a.want);
    }
    report("Wake answers for the three interfaces Windows calls it through", why);
  }
  report("with no word from Windows, the follower reads every 10 s", recheck == 10000 ? "" : format("every %lu ms", (unsigned long)recheck));
}

// --- follow.inc: what the follower says of a read, and what it reads next ---

struct FollowedSource {
  DWORD pid = 4242;
  std::atomic<bool> changed{false};
};

// FollowLoop holds what followSource's loop holds, under the names
// follow.inc uses, and runs the fragment once per read.
struct FollowLoop {
  FollowedSource source;
  FollowedSource *s = &source;
  Wake *wake = new Wake();
  const bool trace = true;
  bool retree = true, rearm = true;
  const char *why = "the start";
  int wasActive = -1;
  char wasVolume[16] = "";

  // read runs follow.inc after a read that found the player active or not,
  // at volume. word is what Windows says before the wait; none ends the
  // wait without it, as recheck does, here at once: a wait on no event
  // fails. It returns false when the fragment ended the loop.
  bool read(bool active, float volume, void (*word)(Wake &)) {
    HANDLE event = wake->event;
    if (word) {
      word(*wake);
    } else {
      wake->event = nullptr;
    }
    bool waited = false;
    for (;;) {
#include "follow.inc"
      waited = true;
      break;
    }
    wake->event = event;
    return waited;
  }

  std::string next(bool tree, bool registrations, const char *reason) {
    if (retree == tree && rearm == registrations && strcmp(why, reason) == 0) return "";
    return format("process tree again %d, registered again %d, \"%s\"; want %d, %d, \"%s\"", (int)retree, (int)rearm, why,
                  tree, registrations, reason);
  }
};

static void followCases() {
  FollowLoop f;
  std::string next[5], ended;
  DWORD slowest = 0;
  std::string err = said([&] {
    auto read = [&](int i, bool active, float volume, void (*word)(Wake &)) {
      DWORD start = GetTickCount();
      if (!f.read(active, volume, word)) ended = format("read %d ended the follower", i);
      if (word) slowest = std::max(slowest, (DWORD)(GetTickCount() - start));
    };
    read(0, false, 0.85f, [](Wake &w) { w.OnStateChanged(AudioSessionStateActive); });
    next[0] = f.next(false, false, "a session's state or volume");
    read(1, true, 0.8504f, [](Wake &w) { w.OnSessionCreated(nullptr); });
    next[1] = f.next(true, true, "a new or closed audio session");
    read(2, true, 0.4f, [](Wake &w) { w.OnDeviceAdded(L"{added}"); });
    next[2] = f.next(false, true, "a device change");
    read(3, true, 0.4f, nullptr);
    next[3] = f.next(true, true, "10 s");
    read(4, false, -1, [](Wake &w) {
      w.OnSessionDisconnected(DisconnectReasonDeviceRemoval);
      w.OnDeviceRemoved(L"{removed}");
    });
    next[4] = f.next(true, true, "a device change");
    f.s->changed = true;
    if (f.read(false, 1, [](Wake &w) { w.OnStateChanged(AudioSessionStateInactive); })) ended = "a changed source did not end the follower";
  });
  report("after a session's state or volume, one read with the same process tree and registrations", next[0]);
  report("after a new or closed audio session, the process tree is taken and registered again", next[1]);
  report("after a device change, registered again with the same process tree", next[2]);
  report("after no word from Windows, the process tree is taken and registered again", next[3]);
  report("a device and a session changed together read as a device change", next[4]);
  report("a word from Windows ends the wait at once",
         slowest < 1000 ? "" : format("a woken read took %lu ms", (unsigned long)slowest));
  report("a changed source ends the follower before it waits", ended);
  report("the trace says each read and why",
         want("trace", lines(err, "follow: read after"),
              "spytify-tap: follow: read after the start\n"
              "spytify-tap: follow: read after a session's state or volume\n"
              "spytify-tap: follow: read after a new or closed audio session\n"
              "spytify-tap: follow: read after a device change\n"
              "spytify-tap: follow: read after 10 s\n"
              "spytify-tap: follow: read after a device change\n"));
  report("whether the player plays is said when it changes",
         want("lines", lines(err, "process 4242"),
              "spytify-tap: process 4242 has no active audio session\n"
              "spytify-tap: process 4242 plays to its output\n"
              "spytify-tap: process 4242 has no active audio session\n"));
  report("the volume is said when first read and when it changes, as --get-volume prints it",
         want("lines", lines(err, "spytify-tap: volume "),
              "spytify-tap: volume 0.850\n"
              "spytify-tap: volume 0.400\n"
              "spytify-tap: volume 1.000\n"));
}

// --- engine.h, packets.inc, hear.inc and tick.inc: the capture loop ---

// CaptureLoop holds what wmain's capture loop holds, under the names its
// fragments use: packets.inc runs when it wakes with packets waiting,
// hear.inc for a packet, tick.inc for each wake. The clock tick.inc reads
// is the test's, and a packet's timestamp gives the end of the stream.
struct CaptureLoop {
  struct Out {
    uint64_t zeroFrames = 0, byteCount = 0;
    void zeros(uint64_t frames, UINT32) { zeroFrames += frames; }
    void bytes(const BYTE *, uint64_t n) { byteCount += n; }
  };

  const DWORD rate, pid = 4242;
  WAVEFORMATEX format = {};
  Out out;
  // As wmain declares them.
  const uint64_t lag = rate / 10;
  const UINT32 frameBytes = 8;
  uint64_t written = 0;
  enum Heard { NoPackets, MarkedSilent, Zeros, Sound };
  static constexpr const char *heardText[] = {"no packets", "packets marked silent", "only zeros", "sound"};
  const uint64_t window = 2 * (uint64_t)rate;
  uint64_t windowEnd = window, packets = 0, marked = 0, gaps = 0;
  bool sound = false;
  int heard = -1;

  LARGE_INTEGER now = {};
  uint64_t testClock = 0;
  uint64_t hundredNs(LONGLONG) { return 0; }
  static constexpr uint64_t kStreamEnd = ~0ull;
  uint64_t frameAt(uint64_t t) { return t == kStreamEnd ? written : testClock; }

  // Client is the capture client packets.inc reads: a packet of each of
  // sizes frames, then none, or next's failure once they are read. A
  // read fails with buffer.
  struct Client {
    std::vector<UINT32> sizes;
    HRESULT next = S_OK, buffer = S_OK;
    size_t read = 0;
    UINT32 released = 0;
    std::vector<float> samples;
    HRESULT GetNextPacketSize(UINT32 *n) {
      if (read == sizes.size() && FAILED(next)) return next;
      *n = read < sizes.size() ? sizes[read] : 0;
      return S_OK;
    }
    HRESULT GetBuffer(BYTE **data, UINT32 *frames, DWORD *flags, UINT64 *devicePos, UINT64 *qpcPos) {
      if (FAILED(buffer)) return buffer;
      samples.assign(sizes[read] * 2, 0.5f);
      *data = reinterpret_cast<BYTE *>(samples.data());
      *frames = sizes[read];
      *flags = 0;
      *devicePos = 0;
      *qpcPos = kStreamEnd;
      return S_OK;
    }
    HRESULT ReleaseBuffer(UINT32 frames) {
      released += frames;
      read++;
      return S_OK;
    }
  };
  Client client;
  Client *const capture = &client;
  HRESULT hr = S_OK;

  explicit CaptureLoop(DWORD r) : rate(r) {
    format.nChannels = 2;
    format.nBlockAlign = frameBytes;
  }

  // packet hears 10 ms of frames, all of value.
  void packet(DWORD flags, float value = 0) {
    std::vector<float> samples(rate / 100 * 2, value);
    const BYTE *data = reinterpret_cast<const BYTE *>(samples.data());
    UINT32 frames = rate / 100;
#include "hear.inc"
  }

  // drain runs packets.inc as the loop does when it wakes, and gives what
  // wmain returns then, or -1 when the loop goes on.
  int drain() {
#include "packets.inc"
    return -1;
  }

  // tick wakes the loop with the clock at frame at.
  void tick(uint64_t at) {
    testClock = at;
#include "tick.inc"
  }
};

static const char kDropped[] = "packets followed audio the engine dropped";

static void captureCases() {
  report("the engine holds 1 s of audio for a reader that falls behind",
         engineBuffer == 10000000 ? "" : format("it holds %lld ms", (long long)(engineBuffer / 10000)));

  {
    CaptureLoop c(48000);
    std::string err = said([&] {
      c.packet(AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY);
      c.packet(0);
      c.tick(c.window - 1);
    });
    std::string before = lines(err, kDropped), at, next;
    err = said([&] { c.tick(c.window); });
    at = lines(err, kDropped);
    err = said([&] {
      c.packet(0);
      c.tick(c.windowEnd);
    });
    next = lines(err, kDropped);
    std::string why = want("before the 2 s end:", before, "");
    if (why.empty()) why = want("at their end:", at, "spytify-tap: 1 packets followed audio the engine dropped: spytifyd read too late\n");
    if (why.empty()) why = want("the next 2 s, with none:", next, "");
    report("a packet that followed audio the engine dropped is said at the end of its 2 s, and only then", why);
  }
  {
    CaptureLoop c(44100);
    std::string err = said([&] {
      for (int i = 0; i < 3; i++) c.packet(i < 2 ? AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY : 0);
      c.tick(c.windowEnd);
      c.packet(AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY | AUDCLNT_BUFFERFLAGS_SILENT);
      c.tick(c.windowEnd);
    });
    report("each 2 s count their own packets that followed dropped audio",
           want("lines", lines(err, kDropped),
                "spytify-tap: 2 packets followed audio the engine dropped: spytifyd read too late\n"
                "spytify-tap: 1 packets followed audio the engine dropped: spytifyd read too late\n"));
  }
  {
    CaptureLoop c(48000);
    std::string err = said([&] {
      c.tick(c.windowEnd);
      c.tick(c.windowEnd);
      c.packet(AUDCLNT_BUFFERFLAGS_SILENT);
      c.tick(c.windowEnd);
      c.packet(0);
      c.packet(AUDCLNT_BUFFERFLAGS_SILENT);
      c.tick(c.windowEnd);
      c.packet(0, 0.25f);
      c.tick(c.windowEnd);
      c.packet(0, 0.25f);
      c.tick(c.windowEnd);
    });
    report("what the packets of each 2 s brought is said when it changes",
           want("lines", lines(err, "from process"),
                "spytify-tap: no packets from process 4242\n"
                "spytify-tap: packets marked silent from process 4242\n"
                "spytify-tap: only zeros from process 4242\n"
                "spytify-tap: sound from process 4242\n"));
  }

  report("with no packet, the loop wakes 20 times a second, not 50",
         idleWake == 50 ? "" : format("it wakes every %lu ms: %lu times a second", (unsigned long)idleWake, 1000 / (unsigned long)idleWake));
  for (DWORD rate : {44100, 48000}) {
    // A second with no packet, waking every idleWake ms, then every 1 ms.
    std::string why;
    uint64_t total[2] = {0, 0};
    for (int k = 0; k < 2; k++) {
      CaptureLoop c(rate);
      DWORD every = k == 0 ? idleWake : 1;
      for (DWORD ms = every; ms <= 1000; ms += every) {
        uint64_t clock = (uint64_t)rate * ms / 1000;
        c.tick(clock);
        uint64_t wantWritten = clock > c.lag ? clock - c.lag : 0;
        if (why.empty() && (c.written != wantWritten || c.out.zeroFrames != c.written))
          why = format("waking every %lu ms, at %lu ms: %llu frames written, %llu of them silence; want %llu, lag behind the clock",
                       (unsigned long)every, (unsigned long)ms, (unsigned long long)c.written, (unsigned long long)c.out.zeroFrames,
                       (unsigned long long)wantWritten);
      }
      total[k] = c.written;
    }
    if (why.empty() && total[0] != total[1])
      why = format("%llu frames in 1 s waking every %lu ms, %llu waking every 1 ms", (unsigned long long)total[0],
                   (unsigned long)idleWake, (unsigned long long)total[1]);
    report(rate == 44100 ? "with no packet, silence is written lag behind the clock, the same stream whatever the wake (44100 Hz)"
                         : "with no packet, silence is written lag behind the clock, the same stream whatever the wake (48000 Hz)",
           why);
  }
  {
    CaptureLoop c(48000);
    c.written = 48000;
    c.tick(48000);
    report("a stream ahead of the silence gets none", c.out.zeroFrames == 0 && c.written == 48000
                                                           ? ""
                                                           : format("%llu frames of silence written", (unsigned long long)c.out.zeroFrames));
  }

  {
    CaptureLoop c(48000);
    c.client.sizes = {480, 480, 480};
    int code = 0;
    std::string err = said([&] { code = c.drain(); });
    std::string why = want("stderr", err, "");
    if (why.empty() && (code != -1 || c.client.released != 1440 || c.written != 1440 || c.out.byteCount != 1440 * 8 || c.packets != 3))
      why = format("returned %d, %u frames released, %llu written in %llu bytes, %llu packets heard; want -1, 1440, 1440 in 11520, 3", code,
                   c.client.released, (unsigned long long)c.written, (unsigned long long)c.out.byteCount, (unsigned long long)c.packets);
    report("a wake reads every packet waiting, then the loop goes on", why);
  }
  {
    CaptureLoop c(48000);
    c.client.sizes = {480};
    c.client.next = AUDCLNT_E_DEVICE_INVALIDATED;
    int code = 0;
    std::string err = said([&] { code = c.drain(); });
    std::string why = want("stderr", err, "spytify-tap: IAudioCaptureClient::GetNextPacketSize failed (0x88890004)\n");
    if (why.empty() && (code != 1 || c.client.released != 480))
      why = format("returned %d after %u frames; want 1 after 480", code, c.client.released);
    report("a packet size that cannot be read, as from an output gone, ends the helper with exit 1 and why", why);
  }
  {
    CaptureLoop c(48000);
    c.client.sizes = {480};
    c.client.buffer = AUDCLNT_E_DEVICE_INVALIDATED;
    int code = 0;
    std::string err = said([&] { code = c.drain(); });
    std::string why = want("stderr", err, "spytify-tap: IAudioCaptureClient::GetBuffer failed (0x88890004)\n");
    if (why.empty() && code != 1) why = format("returned %d, want 1", code);
    report("a packet that cannot be read ends the helper with exit 1 and why", why);
  }
}

int main(int argc, char **argv) {
  if (argc != 2) {
    fprintf(stderr, "usage: loops_test <file for stderr>\n");
    return 2;
  }
  errPath = argv[1];
  setvbuf(stdout, nullptr, _IONBF, 0);
  wakeCases();
  followCases();
  captureCases();
  return failures > 0 ? 1 : 0;
}
