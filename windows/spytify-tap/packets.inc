// Part of wmain's capture loop in main.cpp, which includes it where these
// lines were, each time the loop wakes: every packet waiting is read and
// placed, and a failed read ends the helper (#810).
// internal/capture/taploops_windows_test.go includes it in a function of
// its own, with a capture client of its own. It uses the loop's capture,
// hr, written, out, frameBytes, rate and frameAt, and what hear.inc uses.
    UINT32 next = 0;
    // A failure, such as the device gone (AUDCLNT_E_DEVICE_INVALIDATED),
    // ends the helper: taken for no packet, it would write silence for
    // good, and spytifyd starts it again on the device there is now.
    for (;;) {
      hr = capture->GetNextPacketSize(&next);
      if (FAILED(hr)) return fail("IAudioCaptureClient::GetNextPacketSize", hr);
      if (next == 0) break;
      BYTE *data = nullptr;
      UINT32 frames = 0;
      DWORD flags = 0;
      UINT64 devicePos = 0, qpcPos = 0;
      hr = capture->GetBuffer(&data, &frames, &flags, &devicePos, &qpcPos);
      if (FAILED(hr)) return fail("IAudioCaptureClient::GetBuffer", hr);
      // What the packet brings to the 2 s window.
      #include "hear.inc"
      Placement p = place(written, frameAt(qpcPos), frames, (flags & AUDCLNT_BUFFERFLAGS_TIMESTAMP_ERROR) != 0, rate);
      out.zeros(p.zeros, frameBytes);
      if (flags & AUDCLNT_BUFFERFLAGS_SILENT) {
        out.zeros(frames - p.skip, frameBytes);
      } else {
        out.bytes(data + p.skip * frameBytes, (uint64_t)(frames - p.skip) * frameBytes);
      }
      written += p.zeros + frames - p.skip;
      capture->ReleaseBuffer(frames);
    }
