// Part of followSource's loop in main.cpp, which includes it where these
// lines were, after each read of the source: what the follower says of the
// read, then the wait for Windows' word, or recheck, and what it reads
// again. internal/capture/taploops_windows_test.go includes it in a loop
// of its own. It uses the loop's trace, why, active, wasActive, volume,
// wasVolume, s, wake, retree and rearm.
    if (trace) fprintf(stderr, "spytify-tap: follow: read after %s\n", why);
    if (int(active) != wasActive) {
      fprintf(stderr, "spytify-tap: process %lu %s\n", (unsigned long)s->pid,
              active ? "plays to its output" : "has no active audio session");
      wasActive = active;
    }
    // As --get-volume prints it: a change too small to show is none.
    char now[16];
    if (volume >= 0 && snprintf(now, sizeof now, "%.3f", volume) > 0 && strcmp(now, wasVolume) != 0) {
      fprintf(stderr, "spytify-tap: volume %s\n", now);
      memcpy(wasVolume, now, sizeof now);
    }
    if (s->changed) break;
    DWORD w = WaitForSingleObject(wake->event, recheck);
    // A change comes as a burst of notifications: one read for them all.
    if (w == WAIT_OBJECT_0) Sleep(100);
    ResetEvent(wake->event);
    const bool newSessions = wake->sessions.exchange(false), newDevices = wake->devices.exchange(false);
    const bool timeout = w != WAIT_OBJECT_0;
    retree = newSessions || timeout;
    rearm = newSessions || newDevices || timeout;
    why = timeout ? "10 s" : newDevices ? "a device change" : newSessions ? "a new or closed audio session" : "a session's state or volume";
