package main

// Ctrl+R restarts in place: the state is saved on the way out and the new process opens on the same suite,
// request, tab and environment. Handy after rebuilding.

import (
	"fmt"
	"os"
	"syscall"
)

func restartInPlace() {
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, os.Environ())
	}
	logError("reiniciar", err)
	fmt.Fprintln(os.Stderr, "postui: no se pudo reiniciar:", err)
	os.Exit(1)
}
