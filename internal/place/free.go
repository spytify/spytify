package place

// MinFreeBytes is the free space below which a new track is not started:
// the recording needs it, and takes held for Keep anyway give it back.
const MinFreeBytes = 256 << 20
