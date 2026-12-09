//go:build darwin

package macosperm

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// macOS TCC attributes a child process's permission checks to its "responsible"
// process, which a plain fork/exec inherits from the parent. A probe spawned by
// GOrca.app would therefore report GOrca.app's grants instead of the target
// binary's. Spawning with responsibility disclaimed makes the probe answer for
// the target binary itself, the same way launchd-started orcad is evaluated.

var (
	spawnOnce             sync.Once
	posixSpawnattrInit    func(attr *uintptr) int32
	posixSpawnattrDestroy func(attr *uintptr) int32
	respSetDisclaim       func(attr *uintptr, disclaim int32) int32
	posixSpawn            func(pid *int32, path *byte, fileActions uintptr, attr *uintptr, argv **byte, envp **byte) int32
	errDisclaimMissing    = errors.New("macosperm: responsibility disclaim unavailable")
)

func initSpawn() {
	spawnOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		for _, sym := range []string{"posix_spawnattr_init", "posix_spawnattr_destroy", "responsibility_spawnattrs_setdisclaim", "posix_spawn"} {
			if _, err := purego.Dlsym(lib, sym); err != nil {
				return
			}
		}
		purego.RegisterLibFunc(&posixSpawnattrInit, lib, "posix_spawnattr_init")
		purego.RegisterLibFunc(&posixSpawnattrDestroy, lib, "posix_spawnattr_destroy")
		purego.RegisterLibFunc(&respSetDisclaim, lib, "responsibility_spawnattrs_setdisclaim")
		purego.RegisterLibFunc(&posixSpawn, lib, "posix_spawn")
	})
}

func cStringArray(items []string) ([]*byte, [][]byte) {
	bufs := make([][]byte, len(items))
	ptrs := make([]*byte, len(items)+1)
	for i, s := range items {
		bufs[i] = append([]byte(s), 0)
		ptrs[i] = &bufs[i][0]
	}
	return ptrs, bufs
}

// runDisclaimed runs binary with args as its own TCC-responsible process and
// reports whether it exited 0 within timeout. It returns errDisclaimMissing when
// the platform lacks the spawn attribute, so callers can fall back.
func runDisclaimed(binary string, args []string, timeout time.Duration) (bool, error) {
	initSpawn()
	if posixSpawn == nil {
		return false, errDisclaimMissing
	}
	var attr uintptr
	if rc := posixSpawnattrInit(&attr); rc != 0 {
		return false, syscall.Errno(rc)
	}
	defer posixSpawnattrDestroy(&attr)
	if rc := respSetDisclaim(&attr, 1); rc != 0 {
		return false, syscall.Errno(rc)
	}

	path := append([]byte(binary), 0)
	argv, argBufs := cStringArray(append([]string{binary}, args...))
	envp, envBufs := cStringArray(os.Environ())
	var pid int32
	rc := posixSpawn(&pid, &path[0], 0, &attr, (**byte)(unsafe.Pointer(&argv[0])), (**byte)(unsafe.Pointer(&envp[0])))
	// Keep the C string backing arrays alive until posix_spawn has copied them.
	runtime.KeepAlive(path)
	runtime.KeepAlive(argBufs)
	runtime.KeepAlive(envBufs)
	runtime.KeepAlive(argv)
	runtime.KeepAlive(envp)
	if rc != 0 {
		return false, syscall.Errno(rc)
	}

	type result struct {
		status syscall.WaitStatus
		err    error
	}
	done := make(chan result, 1)
	go func() {
		var ws syscall.WaitStatus
		for {
			_, err := syscall.Wait4(int(pid), &ws, 0, nil)
			if err == syscall.EINTR {
				continue
			}
			done <- result{ws, err}
			return
		}
	}()
	select {
	case r := <-done:
		return r.err == nil && r.status.Exited() && r.status.ExitStatus() == 0, nil
	case <-time.After(timeout):
		_ = syscall.Kill(int(pid), syscall.SIGKILL)
		<-done
		return false, nil
	}
}
