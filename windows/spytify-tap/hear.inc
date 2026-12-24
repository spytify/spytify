// Part of wmain's capture loop in main.cpp, which includes it where these
// lines were, for each packet: what the packet brings to the 2 s window.
// internal/capture/taploops_windows_test.go includes it the same way. It
// uses the loop's flags, data, frames, format, packets, gaps, marked and
// sound.
      packets++;
      if (flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY) gaps++;
      if (flags & AUDCLNT_BUFFERFLAGS_SILENT) {
        marked++;
      } else {
        const float *sample = reinterpret_cast<const float *>(data);
        for (uint64_t i = 0; !sound && i < (uint64_t)frames * format.nChannels; i++) sound = sample[i] != 0;
      }
