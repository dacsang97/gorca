package orcad

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// FileID names a file by device and file number: what a running program's image really is,
// whatever path now leads there.
type FileID struct {
	Dev uint64
	Ino uint64
}

// LocalPeerExecutable is the program on the other end of an accepted local socket or named pipe,
// read once, at accept, from the kernel: never from anything the peer sends, and never through a
// path that could now lead elsewhere.
//   - macOS: the peer's audit token (pid and its id version), then the file the kernel has mapped
//     as its main image (PROC_PIDREGIONPATHINFO); the id version must hold before and after.
//   - Linux: SO_PEERCRED, then /proc/<pid>/exe stat'ed (the running image's inode), with the
//     peer's pidfd (SO_PEERPIDFD) still alive after; without one, its start time before accept.
//   - Windows: the pipe client's process, held open (its pid can't be reused meanwhile), started
//     before accept; its image path then (an in-use image can be renamed on Windows: see
//     desktop_identity.go).
func LocalPeerExecutable(conn net.Conn) (path string, id FileID, err error) {
	return localPeerExecutable(conn)
}

// FileIDOf is the device and file number of the file at path.
func FileIDOf(path string) (FileID, error) {
	return fileIDOf(path)
}

// OpenRegular opens the regular file at path once (a link is refused) and returns it with its
// stat and its identity taken from that open file, so a path flipped to another file afterwards
// changes nothing about what is read or identified.
func OpenRegular(path string) (*os.File, os.FileInfo, FileID, error) {
	f, fi, err := openRegularNoFollow(path)
	if err != nil {
		return nil, nil, FileID{}, err
	}
	id, err := fileIDOfOpen(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, FileID{}, err
	}
	return f, fi, id, nil
}

// SignatureInvariantDigestOfFile is SignatureInvariantDigestHex of an already opened file.
func SignatureInvariantDigestOfFile(f *os.File, size int64) (string, error) {
	if size > maxHashedBinarySize {
		return "", fmt.Errorf("orcad: %s exceeds maximum supported size", filepath.Base(f.Name()))
	}
	return signatureInvariantReaderAtDigestHex(f, size)
}
