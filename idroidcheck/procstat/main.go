//go:build darwin

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// The program's own file, once as stat tells of it and once as PROC_PIDREGIONPATHINFO does.
func main() {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		panic(err)
	}
	fmt.Printf("stat:      dev %#x ino %d mode %o uid %d gid %d\n", uint32(st.Dev), st.Ino, st.Mode, st.Uid, st.Gid)
	b := make([]byte, 96+152+1024)
	_, _, e := syscall.Syscall6(336 /* proc_info */, 2, uintptr(os.Getpid()), 8 /* PROC_PIDREGIONPATHINFO */, 0,
		uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if e != 0 {
		panic(e)
	}
	v, le := b[96:], binary.LittleEndian
	fmt.Printf("proc_info: dev %#x ino %d mode %o uid %d gid %d\n", le.Uint32(v), le.Uint64(v[8:]), le.Uint16(v[4:]),
		le.Uint32(v[16:]), le.Uint32(v[20:]))
	fmt.Printf("the same file: %v\n", uint32(st.Dev) == le.Uint32(v) && st.Ino == le.Uint64(v[8:]))
}
