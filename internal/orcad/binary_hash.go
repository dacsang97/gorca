package orcad

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	machOMagic64        uint32 = 0xfeedfacf
	machOFatMagicBE     uint32 = 0xcafebabe
	machOCmdSegment64   uint32 = 0x19
	machOCmdCodeSig     uint32 = 0x1d
	machOFileTypeExec   uint32 = 0x2
	peImageFileExec     uint16 = 0x0002
	peImageFileDLL      uint16 = 0x2000
	peOptMagic32        uint16 = 0x010b
	peOptMagic64        uint16 = 0x020b
	maxHashedBinarySize int64  = 256 << 20
)

// LstatRegularNoSymlink verifies that relSlash is a strictly local relative path under rootDir
// whose intermediate directories and final regular file contain zero symlinks.
func LstatRegularNoSymlink(rootDir, relSlash string) (string, os.FileInfo, error) {
	if strings.TrimSpace(relSlash) == "" || strings.HasPrefix(relSlash, "/") || strings.HasPrefix(relSlash, `\`) {
		return "", nil, fmt.Errorf("orcad: invalid relative path %q", relSlash)
	}
	nativeRel := filepath.FromSlash(relSlash)
	if !filepath.IsLocal(nativeRel) {
		return "", nil, fmt.Errorf("orcad: non-local path %q refused", relSlash)
	}
	cleanRel := filepath.Clean(nativeRel)
	parts := strings.Split(cleanRel, string(filepath.Separator))
	cur := rootDir
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, fmt.Errorf("orcad: invalid path segment in %q", relSlash)
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", nil, fmt.Errorf("orcad: symlink refused at %s", relSlash)
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return "", nil, fmt.Errorf("orcad: non-directory parent in %s", relSlash)
			}
		} else {
			if !fi.Mode().IsRegular() {
				return "", nil, fmt.Errorf("orcad: %s is not a regular file", relSlash)
			}
			return cur, fi, nil
		}
	}
	return "", nil, fmt.Errorf("orcad: empty path %q", relSlash)
}

// VerifyHelperExecutable verifies architecture and the platform signature of a downloaded helper.
func VerifyHelperExecutable(path string) error {
	if err := verifyNativeBinaryHeader(path, runtime.GOOS, runtime.GOARCH, true); err != nil {
		return err
	}
	return VerifyDarwinCodesign(path)
}

// VerifyDarwinCodesign verifies OS code-signature & entitlement integrity on macOS.
func VerifyDarwinCodesign(path string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("orcad: codesign verification failed for %s (%v): %s", filepath.Base(path), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SignatureInvariantDigestHex computes a deterministic SHA-256 digest over a file:
//   - For 64-bit or Universal Mach-O binaries: hashes all headers, load commands (excluding LC_CODE_SIGNATURE
//     and normalizing __LINKEDIT.{vmsize,filesize}), and code/data/linkedit sections prior to the signature superblob,
//     remaining 100% invariant when `mygo build` or `codesign --force --entitlements` re-signs the binary while
//     detecting any single-bit modification to code, data, imports, or load commands.
//   - For Windows PE images: computes the Authenticode-normalized SHA-256 (zeroing OptionalHeader.CheckSum and
//     DataDirectory[IMAGE_DIRECTORY_ENTRY_SECURITY] and excluding the trailing certificate table).
//   - For all other regular files (e.g. mobile-web static assets): computes standard whole-file SHA-256.
func SignatureInvariantDigestHex(path string) (string, error) {
	f, st, err := openRegularNoFollow(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	size := st.Size()
	if size > maxHashedBinarySize {
		return "", fmt.Errorf("orcad: %s exceeds maximum supported size", filepath.Base(path))
	}
	return signatureInvariantReaderAtDigestHex(f, size)
}

func signatureInvariantReaderAtDigestHex(ra io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	if size >= 32 {
		var hdr [64]byte
		probeLen := int(min(size, int64(len(hdr))))
		if _, err := ra.ReadAt(hdr[:probeLen], 0); err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		magicLE := binary.LittleEndian.Uint32(hdr[0:4])
		magicBE := binary.BigEndian.Uint32(hdr[0:4])
		switch {
		case magicLE == machOMagic64:
			if err := hashMachO64Streaming(h, ra, 0, size); err != nil {
				return "", err
			}
			return hex.EncodeToString(h.Sum(nil)), nil

		case magicBE == machOFatMagicBE:
			// Fat Mach-O binaries are rare on single-arch bundles; fall back to exact byte normalizer.
			data := make([]byte, size)
			if _, err := io.ReadFull(io.NewSectionReader(ra, 0, size), data); err != nil {
				return "", err
			}
			return SignatureInvariantBytesDigestHex(data)

		case hdr[0] == 'M' && hdr[1] == 'Z' && size >= 64:
			handled, err := hashPEStreaming(h, ra, size, hdr[:])
			if err != nil {
				return "", err
			}
			if handled {
				return hex.EncodeToString(h.Sum(nil)), nil
			}
		}
	}
	var copyBuf [64 * 1024]byte
	if _, err := io.CopyBuffer(h, io.NewSectionReader(ra, 0, size), copyBuf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeZeroBytes(w io.Writer, n int64) error {
	var zeros [4096]byte
	for n > 0 {
		chunk := min(n, int64(len(zeros)))
		if _, err := w.Write(zeros[:chunk]); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

func hashMachO64Streaming(h hash.Hash, ra io.ReaderAt, baseOff, sliceLen int64) error {
	if sliceLen < 32 {
		return errors.New("orcad: invalid 64-bit Mach-O header")
	}
	var rawHdr [32]byte
	if _, err := ra.ReadAt(rawHdr[:], baseOff); err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(rawHdr[0:4]) != machOMagic64 {
		return errors.New("orcad: invalid 64-bit Mach-O header")
	}
	ncmds := int(binary.LittleEndian.Uint32(rawHdr[16:20]))
	sizeofcmds := int64(binary.LittleEndian.Uint32(rawHdr[20:24]))
	if ncmds < 0 || ncmds > 4096 || sizeofcmds < 0 || 32+sizeofcmds > sliceLen {
		return errors.New("orcad: corrupt Mach-O load commands table")
	}

	cmdBuf := make([]byte, sizeofcmds)
	if _, err := ra.ReadAt(cmdBuf, baseOff+32); err != nil {
		return err
	}

	keptCmds := make([][]byte, 0, ncmds)
	keptBytes := int64(0)
	hasCodeSig := false
	codeSigOff := sliceLen
	firstContentOff := sliceLen

	off := int64(0)
	cmdsEnd := 32 + sizeofcmds
	for i := 0; i < ncmds; i++ {
		if off+8 > sizeofcmds {
			return errors.New("orcad: truncated Mach-O load command")
		}
		cmd := binary.LittleEndian.Uint32(cmdBuf[off : off+4])
		cmdsize := int64(binary.LittleEndian.Uint32(cmdBuf[off+4 : off+8]))
		if cmdsize < 8 || off+cmdsize > sizeofcmds {
			return errors.New("orcad: invalid Mach-O load command size")
		}
		rawCmd := cmdBuf[off : off+cmdsize]
		off += cmdsize

		if cmd == machOCmdCodeSig {
			if cmdsize < 16 {
				return errors.New("orcad: invalid LC_CODE_SIGNATURE command")
			}
			dOff := int64(binary.LittleEndian.Uint32(rawCmd[8:12]))
			dSize := int64(binary.LittleEndian.Uint32(rawCmd[12:16]))
			if dOff < cmdsEnd || dSize < 0 || dOff+dSize > sliceLen {
				return errors.New("orcad: out-of-bounds LC_CODE_SIGNATURE blob")
			}
			hasCodeSig = true
			codeSigOff = dOff
			continue
		}

		cmdCopy := append([]byte(nil), rawCmd...)
		if cmd == machOCmdSegment64 && cmdsize >= 72 {
			segName := strings.TrimRight(string(cmdCopy[8:24]), "\x00")
			fileOff := int64(binary.LittleEndian.Uint64(cmdCopy[40:48]))
			fileSize := int64(binary.LittleEndian.Uint64(cmdCopy[48:56]))
			nsects := int(binary.LittleEndian.Uint32(cmdCopy[64:68]))
			if segName == "__LINKEDIT" {
				clear(cmdCopy[32:40])
				clear(cmdCopy[48:56])
				if fileOff > 0 && fileOff < firstContentOff {
					firstContentOff = fileOff
				}
			} else if fileOff > 0 && fileSize > 0 && fileOff < firstContentOff {
				firstContentOff = fileOff
			}
			for s := 0; s < nsects; s++ {
				sectPos := 72 + s*80
				if int64(sectPos+80) > int64(len(cmdCopy)) {
					break
				}
				sectSize := binary.LittleEndian.Uint64(cmdCopy[sectPos+40 : sectPos+48])
				sectOff := int64(binary.LittleEndian.Uint32(cmdCopy[sectPos+48 : sectPos+52]))
				if sectSize > 0 && sectOff > 0 && sectOff < firstContentOff {
					firstContentOff = sectOff
				}
			}
		}
		keptCmds = append(keptCmds, cmdCopy)
		keptBytes += int64(len(cmdCopy))
	}

	if firstContentOff < cmdsEnd {
		firstContentOff = cmdsEnd
	}
	payloadEnd := sliceLen
	if hasCodeSig && codeSigOff < payloadEnd {
		payloadEnd = codeSigOff
	}
	if firstContentOff > payloadEnd {
		firstContentOff = payloadEnd
	}

	alignedEnd := (payloadEnd + 15) & ^int64(15)
	var normHdr [32]byte
	copy(normHdr[:], rawHdr[:])
	binary.LittleEndian.PutUint32(normHdr[16:20], uint32(len(keptCmds)))
	binary.LittleEndian.PutUint32(normHdr[20:24], uint32(keptBytes))
	_, _ = h.Write(normHdr[:])
	written := int64(32)
	for _, c := range keptCmds {
		_, _ = h.Write(c)
		written += int64(len(c))
	}
	if pad := firstContentOff - written; pad > 0 {
		if err := writeZeroBytes(h, pad); err != nil {
			return err
		}
	}
	var copyBuf [64 * 1024]byte
	if _, err := io.CopyBuffer(h, io.NewSectionReader(ra, baseOff+firstContentOff, payloadEnd-firstContentOff), copyBuf[:]); err != nil {
		return err
	}
	if tailPad := alignedEnd - payloadEnd; tailPad > 0 {
		if err := writeZeroBytes(h, tailPad); err != nil {
			return err
		}
	}
	return nil
}

func hashPEStreaming(h hash.Hash, ra io.ReaderAt, size int64, dosHdr []byte) (bool, error) {
	peOff := int64(binary.LittleEndian.Uint32(dosHdr[0x3c:0x40]))
	if peOff < 0 || peOff+24 > size {
		return false, nil
	}
	var coffHdr [24]byte
	if _, err := ra.ReadAt(coffHdr[:], peOff); err != nil {
		return false, err
	}
	if coffHdr[0] != 'P' || coffHdr[1] != 'E' || coffHdr[2] != 0 || coffHdr[3] != 0 {
		return false, nil
	}
	sizeOfOpt := int64(binary.LittleEndian.Uint16(coffHdr[20:22]))
	optOff := peOff + 24
	if sizeOfOpt < 96 || optOff+sizeOfOpt > size {
		return false, errors.New("orcad: truncated PE optional header")
	}
	optHdr := make([]byte, sizeOfOpt)
	if _, err := ra.ReadAt(optHdr, optOff); err != nil {
		return false, err
	}
	optMagic := binary.LittleEndian.Uint16(optHdr[0:2])
	checkSumOff := optOff + 64
	secDirRel := int64(-1)
	switch optMagic {
	case peOptMagic32:
		if sizeOfOpt >= 136 {
			secDirRel = 128
		}
	case peOptMagic64:
		if sizeOfOpt >= 152 {
			secDirRel = 144
		}
	default:
		return false, errors.New("orcad: unsupported PE optional header magic")
	}
	if secDirRel < 0 || secDirRel+8 > sizeOfOpt {
		return false, nil
	}
	secDirOff := optOff + secDirRel
	certOff := int64(binary.LittleEndian.Uint32(optHdr[secDirRel : secDirRel+4]))
	certSize := int64(binary.LittleEndian.Uint32(optHdr[secDirRel+4 : secDirRel+8]))
	payloadEnd := size
	if certOff > 0 && certSize > 0 {
		if certOff < optOff+sizeOfOpt || certOff+certSize > size {
			return false, errors.New("orcad: invalid PE certificate table bounds")
		}
		payloadEnd = certOff
	}
	alignedEnd := (payloadEnd + 7) & ^int64(7)
	var copyBuf [64 * 1024]byte
	// Stream [0..checkSumOff), 4 zero bytes, [checkSumOff+4..secDirOff), 8 zero bytes, [secDirOff+8..payloadEnd), tail pad.
	if _, err := io.CopyBuffer(h, io.NewSectionReader(ra, 0, checkSumOff), copyBuf[:]); err != nil {
		return false, err
	}
	if err := writeZeroBytes(h, 4); err != nil {
		return false, err
	}
	if _, err := io.CopyBuffer(h, io.NewSectionReader(ra, checkSumOff+4, secDirOff-(checkSumOff+4)), copyBuf[:]); err != nil {
		return false, err
	}
	if err := writeZeroBytes(h, 8); err != nil {
		return false, err
	}
	if _, err := io.CopyBuffer(h, io.NewSectionReader(ra, secDirOff+8, payloadEnd-(secDirOff+8)), copyBuf[:]); err != nil {
		return false, err
	}
	if tailPad := alignedEnd - payloadEnd; tailPad > 0 {
		if err := writeZeroBytes(h, tailPad); err != nil {
			return false, err
		}
	}
	return true, nil
}

func readHashableNativeBinary(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("orcad: %s is not a regular file", path)
	}
	if st.Size() > maxHashedBinarySize {
		return nil, fmt.Errorf("orcad: %s exceeds maximum supported size", filepath.Base(path))
	}
	return os.ReadFile(path)
}

// SignatureInvariantBytesDigestHex computes the signature-invariant SHA-256 of in-memory file bytes.
func SignatureInvariantBytesDigestHex(data []byte) (string, error) {
	if len(data) >= 32 {
		magicLE := binary.LittleEndian.Uint32(data[0:4])
		magicBE := binary.BigEndian.Uint32(data[0:4])
		switch {
		case magicLE == machOMagic64:
			norm, err := normalizeMachO64Slice(data)
			if err != nil {
				return "", err
			}
			sum := sha256.Sum256(norm)
			return hex.EncodeToString(sum[:]), nil

		case magicBE == machOFatMagicBE:
			norm, err := normalizeFatMachO(data)
			if err != nil {
				return "", err
			}
			sum := sha256.Sum256(norm)
			return hex.EncodeToString(sum[:]), nil

		case data[0] == 'M' && data[1] == 'Z' && len(data) >= 64:
			if norm, ok, err := normalizePEImage(data); err != nil {
				return "", err
			} else if ok {
				sum := sha256.Sum256(norm)
				return hex.EncodeToString(sum[:]), nil
			}
		}
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func normalizeFatMachO(data []byte) ([]byte, error) {
	if len(data) < 8 {
		return nil, errors.New("orcad: truncated fat Mach-O header")
	}
	nArch := int(binary.BigEndian.Uint32(data[4:8]))
	if nArch <= 0 || nArch > 16 || len(data) < 8+nArch*20 {
		return nil, errors.New("orcad: invalid fat Mach-O arch count")
	}
	var out bytes.Buffer
	out.Write(data[0:8])
	type sliceRange struct {
		cpuType    uint32
		cpuSubtype uint32
		align      uint32
		normBytes  []byte
	}
	slices := make([]sliceRange, 0, nArch)
	for i := 0; i < nArch; i++ {
		entOff := 8 + i*20
		cpuType := binary.BigEndian.Uint32(data[entOff : entOff+4])
		cpuSub := binary.BigEndian.Uint32(data[entOff+4 : entOff+8])
		sOff := int(binary.BigEndian.Uint32(data[entOff+8 : entOff+12]))
		sSize := int(binary.BigEndian.Uint32(data[entOff+12 : entOff+16]))
		align := binary.BigEndian.Uint32(data[entOff+16 : entOff+20])
		if sOff < 8+nArch*20 || sSize < 32 || sOff+sSize > len(data) {
			return nil, errors.New("orcad: out-of-bounds fat Mach-O slice")
		}
		sub := data[sOff : sOff+sSize]
		if binary.LittleEndian.Uint32(sub[0:4]) != machOMagic64 {
			sum := sha256.Sum256(sub)
			slices = append(slices, sliceRange{cpuType: cpuType, cpuSubtype: cpuSub, align: align, normBytes: sum[:]})
			continue
		}
		norm, err := normalizeMachO64Slice(sub)
		if err != nil {
			return nil, err
		}
		slices = append(slices, sliceRange{cpuType: cpuType, cpuSubtype: cpuSub, align: align, normBytes: norm})
	}
	for _, s := range slices {
		var hdr [16]byte
		binary.BigEndian.PutUint32(hdr[0:4], s.cpuType)
		binary.BigEndian.PutUint32(hdr[4:8], s.cpuSubtype)
		binary.BigEndian.PutUint32(hdr[8:12], uint32(len(s.normBytes)))
		binary.BigEndian.PutUint32(hdr[12:16], s.align)
		out.Write(hdr[:])
		out.Write(s.normBytes)
	}
	return out.Bytes(), nil
}

func normalizeMachO64Slice(slice []byte) ([]byte, error) {
	if len(slice) < 32 || binary.LittleEndian.Uint32(slice[0:4]) != machOMagic64 {
		return nil, errors.New("orcad: invalid 64-bit Mach-O header")
	}
	ncmds := int(binary.LittleEndian.Uint32(slice[16:20]))
	sizeofcmds := int(binary.LittleEndian.Uint32(slice[20:24]))
	if ncmds < 0 || ncmds > 4096 || sizeofcmds < 0 || 32+sizeofcmds > len(slice) {
		return nil, errors.New("orcad: corrupt Mach-O load commands table")
	}

	keptCmds := make([][]byte, 0, ncmds)
	keptBytes := 0
	hasCodeSig := false
	codeSigOff := len(slice)
	firstContentOff := len(slice)

	off := 32
	cmdsEnd := 32 + sizeofcmds
	for i := 0; i < ncmds; i++ {
		if off+8 > cmdsEnd {
			return nil, errors.New("orcad: truncated Mach-O load command")
		}
		cmd := binary.LittleEndian.Uint32(slice[off : off+4])
		cmdsize := int(binary.LittleEndian.Uint32(slice[off+4 : off+8]))
		if cmdsize < 8 || off+cmdsize > cmdsEnd {
			return nil, errors.New("orcad: invalid Mach-O load command size")
		}
		rawCmd := slice[off : off+cmdsize]
		off += cmdsize

		if cmd == machOCmdCodeSig {
			if cmdsize < 16 {
				return nil, errors.New("orcad: invalid LC_CODE_SIGNATURE command")
			}
			dOff := int(binary.LittleEndian.Uint32(rawCmd[8:12]))
			dSize := int(binary.LittleEndian.Uint32(rawCmd[12:16]))
			if dOff < cmdsEnd || dSize < 0 || dOff+dSize > len(slice) {
				return nil, errors.New("orcad: out-of-bounds LC_CODE_SIGNATURE blob")
			}
			hasCodeSig = true
			codeSigOff = dOff
			continue
		}

		cmdCopy := append([]byte(nil), rawCmd...)
		if cmd == machOCmdSegment64 && cmdsize >= 72 {
			segName := strings.TrimRight(string(cmdCopy[8:24]), "\x00")
			fileOff := int(binary.LittleEndian.Uint64(cmdCopy[40:48]))
			fileSize := int(binary.LittleEndian.Uint64(cmdCopy[48:56]))
			nsects := int(binary.LittleEndian.Uint32(cmdCopy[64:68]))
			if segName == "__LINKEDIT" {
				// `codesign` mutates __LINKEDIT vmsize & filesize to enclose the signature superblob.
				clear(cmdCopy[32:40]) // vmsize
				clear(cmdCopy[48:56]) // filesize
				if fileOff > 0 && fileOff < firstContentOff {
					firstContentOff = fileOff
				}
			} else if fileOff > 0 && fileSize > 0 && fileOff < firstContentOff {
				firstContentOff = fileOff
			}
			for s := 0; s < nsects; s++ {
				sectPos := 72 + s*80
				if sectPos+80 > len(cmdCopy) {
					break
				}
				sectSize := binary.LittleEndian.Uint64(cmdCopy[sectPos+40 : sectPos+48])
				sectOff := int(binary.LittleEndian.Uint32(cmdCopy[sectPos+48 : sectPos+52]))
				if sectSize > 0 && sectOff > 0 && sectOff < firstContentOff {
					firstContentOff = sectOff
				}
			}
		}
		keptCmds = append(keptCmds, cmdCopy)
		keptBytes += len(cmdCopy)
	}

	if firstContentOff < cmdsEnd {
		firstContentOff = cmdsEnd
	}
	payloadEnd := len(slice)
	if hasCodeSig && codeSigOff < payloadEnd {
		payloadEnd = codeSigOff
	}
	if firstContentOff > payloadEnd {
		firstContentOff = payloadEnd
	}

	// Canonical Mach-O image:
	//   [normalized 32B header] + [kept load commands] + [zero pad to firstContentOff]
	//   + [slice[firstContentOff:payloadEnd]] + [zero pad to 16-byte alignment]
	alignedEnd := (payloadEnd + 15) & ^15
	out := make([]byte, 0, alignedEnd)
	var normHdr [32]byte
	copy(normHdr[:], slice[0:32])
	binary.LittleEndian.PutUint32(normHdr[16:20], uint32(len(keptCmds)))
	binary.LittleEndian.PutUint32(normHdr[20:24], uint32(keptBytes))
	out = append(out, normHdr[:]...)
	for _, c := range keptCmds {
		out = append(out, c...)
	}
	if pad := firstContentOff - len(out); pad > 0 {
		out = append(out, make([]byte, pad)...)
	}
	out = append(out, slice[firstContentOff:payloadEnd]...)
	if tailPad := alignedEnd - payloadEnd; tailPad > 0 {
		out = append(out, make([]byte, tailPad)...)
	}
	return out, nil
}

func normalizePEImage(data []byte) ([]byte, bool, error) {
	peOff := int(binary.LittleEndian.Uint32(data[0x3c:0x40]))
	if peOff < 0 || peOff+24 > len(data) {
		return nil, false, nil
	}
	if data[peOff] != 'P' || data[peOff+1] != 'E' || data[peOff+2] != 0 || data[peOff+3] != 0 {
		return nil, false, nil
	}
	sizeOfOpt := int(binary.LittleEndian.Uint16(data[peOff+20 : peOff+22]))
	optOff := peOff + 24
	if sizeOfOpt < 96 || optOff+sizeOfOpt > len(data) {
		return nil, false, errors.New("orcad: truncated PE optional header")
	}
	optMagic := binary.LittleEndian.Uint16(data[optOff : optOff+2])
	checkSumOff := optOff + 64
	secDirOff := -1
	switch optMagic {
	case peOptMagic32:
		if sizeOfOpt >= 136 {
			secDirOff = optOff + 128
		}
	case peOptMagic64:
		if sizeOfOpt >= 152 {
			secDirOff = optOff + 144
		}
	default:
		return nil, false, errors.New("orcad: unsupported PE optional header magic")
	}
	if secDirOff < 0 || secDirOff+8 > optOff+sizeOfOpt {
		return nil, false, nil
	}
	certOff := int(binary.LittleEndian.Uint32(data[secDirOff : secDirOff+4]))
	certSize := int(binary.LittleEndian.Uint32(data[secDirOff+4 : secDirOff+8]))
	payloadEnd := len(data)
	if certOff > 0 && certSize > 0 {
		if certOff < optOff+sizeOfOpt || certOff+certSize > len(data) {
			return nil, false, errors.New("orcad: invalid PE certificate table bounds")
		}
		payloadEnd = certOff
	}
	alignedEnd := (payloadEnd + 7) & ^7
	norm := make([]byte, alignedEnd)
	copy(norm, data[:payloadEnd])
	clear(norm[checkSumOff : checkSumOff+4])
	clear(norm[secDirOff : secDirOff+8])
	return norm, true, nil
}
