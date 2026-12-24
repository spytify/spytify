// What spytify-tap.exe asks of the audio engine, and how often its capture
// loop waits on it with no packet coming. Nothing here calls Windows, so
// internal/capture/taploops_windows_test.go reads it.

#pragma once

#include <windows.h>
#include <audioclient.h>

// The engine holds this much while the loop waits on spytifyd, which
// stdout's writes block for: a reader that stalls longer (a garbage
// collection, the previous take's encode, a disk) made the engine drop
// audio at 20 ms (#839). Packets still come every period, so a larger
// buffer adds no latency.
static const REFERENCE_TIME engineBuffer = 10000000;  // 1 s, in 100 ns units

// With no packet coming (the player paused or silent) the loop wakes
// this often to write silence lag behind the clock: half the lag is
// soon enough, where 20 ms woke it 50 times a second (#850).
static const DWORD idleWake = 50;
