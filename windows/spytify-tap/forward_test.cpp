// Runs forward.h on this computer: prints "ok <case>" or "FAIL <case>: why".
#include "forward.h"

#include <cmath>
#include <cstdio>
#include <vector>

static int failed = 0;
static void check(const char *name, bool ok, const char *why, double got) {
  if (ok) {
    printf("ok %s\n", name);
  } else {
    printf("FAIL %s: %s (%g)\n", name, why, got);
    failed = 1;
  }
}

struct Result {
  double minMs = 1e9, maxMs = 0, step = 0;
  size_t silent = 0;
};

// run plays a tone for seconds through speakers whose clock is off by ppm,
// and measures the delay and the largest step between two samples once it
// has settled.
static Result run(double ppm, int seconds) {
  const int rate = 44100, block = rate / 100;
  Forward f(rate);
  Result r;
  std::vector<float> in(block * 2), out(block * 2 + 64);
  uint64_t n = 0;
  double owed = 0, before = 0;
  for (int i = 0; i < seconds * 100; i++) {
    for (int k = 0; k < block; k++, n++) in[2 * k] = in[2 * k + 1] = float(0.5 * std::sin(2 * M_PI * 441 * double(n) / rate));
    f.push(in.data(), block);
    owed += block * (1 + ppm / 1e6);
    const size_t want = size_t(owed);
    owed -= double(want);
    f.pull(out.data(), want);
    const bool settled = i > 100;
    for (size_t k = 0; k < want; k++) {
      if (settled) r.step = std::max(r.step, std::fabs(out[2 * k] - before));
      before = out[2 * k];
    }
    if (settled) {
      const double ms = f.queued() * 1000.0 / rate;
      r.minMs = std::min(r.minMs, ms);
      r.maxMs = std::max(r.maxMs, ms);
    }
  }
  return r;
}

int main() {
  // A 441 Hz tone at half scale moves by at most this from one sample to
  // the next: more is a click.
  const double smooth = 0.5 * 2 * M_PI * 441 / 44100 * 1.05;
  for (double ppm : {0.0, 300.0, -300.0}) {
    const Result r = run(ppm, 1800);
    char name[64];
    snprintf(name, sizeof name, "half an hour at %+.0f ppm keeps its delay", ppm);
    check(name, r.minMs > 20 && r.maxMs < 90, "the delay left 20 to 90 ms, at", r.minMs <= 20 ? r.minMs : r.maxMs);
    snprintf(name, sizeof name, "half an hour at %+.0f ppm has no click", ppm);
    check(name, r.step < smooth, "largest step", r.step);
  }
  {
    // The clocks agree and the queue is at its usual delay: the player's own
    // samples come out.
    Forward f(44100);
    const size_t n = 2646;
    std::vector<float> in(n * 2), out(400 * 2);
    for (size_t i = 0; i < n * 2; i++) in[i] = float((i * 7919) % 2000) / 1000 - 1;
    f.push(in.data(), n);
    f.pull(out.data(), 400);
    double worst = 0;
    for (size_t i = 230; i < 400; i++) worst = std::max(worst, double(std::fabs(out[2 * i] - in[2 * (i + 1)])));
    check("equal clocks change no sample", worst < 1e-6, "largest change", worst);
  }
  {
    // A pause: silence, with no click, then sound again.
    Forward f(44100);
    std::vector<float> in(4410 * 2, 0.5f), out(4410 * 2);
    f.push(in.data(), 4410);
    f.pull(out.data(), 4410);
    f.pull(out.data(), 4410);
    check("nothing queued is silence", out[8819] == 0, "last sample", out[8819]);
    f.push(in.data(), 4410);
    f.pull(out.data(), 2000);
    double step = std::fabs(out[0]);
    for (size_t i = 1; i < 2000; i++) step = std::max(step, double(std::fabs(out[2 * i] - out[2 * i - 2])));
    check("sound comes back after a pause", out[3998] == 0.5f, "sample", out[3998]);
    check("it comes back with no click", step < 0.01, "largest step", step);
  }
  {
    Forward f(44100);
    std::vector<float> in(441 * 2, 0.1f);
    for (int i = 0; i < 1000; i++) f.push(in.data(), 441);
    const double ms = f.queued() * 1000.0 / 44100;
    check("an output gone for 10 s leaves no long delay", ms < 301, "ms", ms);
  }
  return failed;
}
