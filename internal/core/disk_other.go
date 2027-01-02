//go:build !unix && !windows

package core

func noRoom(error) bool { return false }
