// What is recorded, on its way to the speakers while the player plays to a
// virtual cable. The cable and the speakers each have a clock, and the two
// never run at quite the same speed: reading a little faster or slower keeps
// the delay where it is, where a plain queue would grow or run dry. Only the
// speakers' side is adjusted; the recording is not touched.
//
// Nothing here calls Windows, so this computer's C++ compiler tests it
// (internal/capture/tapforward_test.go). The caller locks.

#pragma once

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <vector>

// Forward queues stereo float frames.
class Forward {
 public:
  explicit Forward(unsigned long rate)
      : target_(rate * 60 / 1000), fade_(rate / 200), ring_(size_t(rate) * 2), smooth_(double(target_)) {}

  // clear forgets what is queued, as for another output.
  void clear() {
    read_ = write_;
    at_ = 0;
    playing_ = false;
  }

  // queued is how many frames wait.
  size_t queued() const { return size_t(write_ - read_); }

  void push(const float *data, size_t frames) {
    for (size_t i = 0; i < frames; i++, write_++) {
      float *f = frame(write_);
      f[0] = data[2 * i];
      f[1] = data[2 * i + 1];
    }
    // Far behind, as after the output was gone: skip to the usual delay.
    if (queued() > 5 * target_) {
      read_ = write_ - target_;
      smooth_ = double(target_);
    }
  }

  // pull fills frames of out, with silence when nothing waits.
  void pull(float *out, size_t frames) {
    if (!playing_ && queued() >= target_) {
      playing_ = true;
      gain_ = 0;
      at_ = 0;
      smooth_ = double(queued());
    }
    // Packets come 10 ms at a time: the average says where the delay goes.
    smooth_ += (double(queued()) - smooth_) * 0.02;
    // At most 0.2 %, under a thirtieth of a semitone.
    const double off = (smooth_ - double(target_)) / double(target_);
    const double step = 1 + std::clamp(off * 0.01, -0.002, 0.002);
    for (size_t i = 0; i < frames; i++, out += 2) {
      // Four frames are read around each point.
      if (playing_ && queued() < 4) playing_ = false;
      if (playing_) {
        gain_ = std::min(1.0f, gain_ + 1.0f / float(fade_));
        for (int c = 0; c < 2; c++) last_[c] = between(c);
        at_ += step;
        while (at_ >= 1) {
          at_ -= 1;
          read_++;
        }
      } else {
        // Down from the last frame, which would click if cut.
        gain_ = std::max(0.0f, gain_ - 1.0f / float(fade_));
      }
      out[0] = last_[0] * gain_;
      out[1] = last_[1] * gain_;
    }
  }

 private:
  float *frame(uint64_t n) { return &ring_[size_t(n % (ring_.size() / 2)) * 2]; }

  // between is the sample at_ past the second of the four frames, on the
  // cubic through them (Catmull-Rom); at 0, it is that frame's own.
  float between(int c) {
    const float a = frame(read_)[c], b = frame(read_ + 1)[c], d = frame(read_ + 2)[c], e = frame(read_ + 3)[c];
    const float t = float(at_);
    return b + 0.5f * t * (d - a + t * (2 * a - 5 * b + 4 * d - e + t * (3 * (b - d) + e - a)));
  }

  size_t target_, fade_;
  std::vector<float> ring_;
  uint64_t read_ = 0, write_ = 0;
  double at_ = 0, smooth_;
  bool playing_ = false;
  float gain_ = 0;
  float last_[2] = {0, 0};
};
