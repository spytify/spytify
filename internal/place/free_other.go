//go:build !unix && !windows

package place

func FreeBytes(string) (int64, bool) { return 0, false }
