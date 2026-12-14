//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A real SIGINT during apply must close the stop channel (graceful stop), not kill the process.
func TestInterruptStopper_firstSignalStopsGracefully(t *testing.T) {
	stop, release := interruptStopper()
	defer release()
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stop:
	case <-time.After(2 * time.Second):
		t.Fatal("first Ctrl-C did not request a stop")
	}
}

func TestInterruptStopper_releaseWithoutSignal(t *testing.T) {
	stop, release := interruptStopper()
	release()
	select {
	case <-stop:
		t.Fatal("stop closed without a signal")
	case <-time.After(50 * time.Millisecond):
	}
}
