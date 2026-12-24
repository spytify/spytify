package proc

import (
	"os/exec"
	"runtime"
	"syscall"
)

// StartTied starts c, made by Command, and has Linux end it if this program
// dies, killed included. ended is closed once c ended.
func StartTied(c *exec.Cmd) (ended <-chan struct{}, err error) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Pdeathsig = syscall.SIGTERM
	started, done := make(chan error, 1), make(chan struct{})
	// Linux sends the signal when the thread that started c ends, not the
	// program: this goroutine keeps that thread until c ended.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		err := c.Start()
		started <- err
		if err == nil {
			_ = c.Wait()
		}
	}()
	return done, <-started
}
