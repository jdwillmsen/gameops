package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// inUse reports whether anything shows the world is open: a held LOCK, or
// another process with a file in it open. Neither is proof that it is closed. A
// running server need not have a LOCK file, and only processes this one is
// allowed to inspect are seen, which inside a container is that container's.
func inUse(dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, "LOCK"), os.O_RDWR, 0)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		lk := syscall.Flock_t{Type: syscall.F_WRLCK}
		probe := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk)
		// Opened read-write although nothing is written, so that a LOCK this
		// process may not write still refuses.
		if err := errors.Join(probe, f.Close()); err != nil {
			return err
		}
		if lk.Type != syscall.F_UNLCK {
			return fmt.Errorf("another process holds the lock of %s: stop the server first", dir)
		}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if real, err = filepath.Abs(real); err != nil {
		return err
	}
	links, err := filepath.Glob("/proc/[0-9]*/fd/*")
	if err != nil {
		return err
	}
	self := strconv.Itoa(os.Getpid())
	for _, l := range links {
		pid := strings.Split(l, "/")[2]
		if pid == self {
			continue
		}
		if to, err := os.Readlink(l); err == nil && strings.HasPrefix(to, real+"/") {
			return fmt.Errorf("process %s has %s open: stop the server first", pid, to)
		}
	}
	return nil
}

// requireStopped is the check before anything is written. It runs before this
// tool opens the world, because opening it creates a LOCK file.
func requireStopped(dir string, stopped bool) error {
	if !stopped {
		return errors.New("pass -server-stopped once the server is stopped; a missing or free LOCK file does not show that")
	}
	return inUse(dir)
}
