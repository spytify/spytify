// Part of wmain's capture loop in main.cpp, which includes it where these
// lines were, each time the loop wakes, once the packets are read: silence
// lag behind the clock, then, each 2 s, what the packets brought.
// internal/capture/taploops_windows_test.go includes it the same way. It
// uses the loop's now, hundredNs, frameAt, lag, written, out, frameBytes,
// windowEnd, window, packets, marked, gaps, sound, heard, heardText and
// pid.
    QueryPerformanceCounter(&now);
    uint64_t clock = frameAt(hundredNs(now.QuadPart));
    if (clock > lag && clock - lag > written) {
      out.zeros(clock - lag - written, frameBytes);
      written = clock - lag;
    }
    if (clock >= windowEnd) {
      int now = sound ? Sound : packets == 0 ? NoPackets : marked == packets ? MarkedSilent : Zeros;
      if (now != heard) fprintf(stderr, "spytify-tap: %s from process %lu\n", heardText[now], (unsigned long)pid);
      if (gaps > 0) fprintf(stderr, "spytify-tap: %llu packets followed audio the engine dropped: spytifyd read too late\n", (unsigned long long)gaps);
      heard = now;
      packets = marked = gaps = 0;
      sound = false;
      windowEnd = clock + window;
    }
