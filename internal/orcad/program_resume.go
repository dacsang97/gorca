package orcad

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

const (
	ProgramResumeSettingFile = "osc7577.setting"
	ProgramResumeEnv         = "GORCA_ENABLE_OSC7577"
)

func ProgramResumeSupported() bool {
	return (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && os.Geteuid() > 0 && os.Geteuid() == os.Getuid()
}

// ProgramResumeGeneration changes on each opt-in, invalidating earlier registrations.
func ProgramResumeGeneration(raw []byte, err error) string {
	if errors.Is(err, os.ErrNotExist) && os.Getenv(ProgramResumeEnv) == "1" {
		return "environment"
	}
	if err == nil && len(raw) == 32 {
		if _, err := hex.DecodeString(string(raw)); err == nil {
			return string(raw)
		}
	}
	return ""
}

func ProgramResumeEnabled(profile string) bool {
	if profile == "" || !ProgramResumeSupported() {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(profile, "native-pty", ProgramResumeSettingFile))
	return ProgramResumeGeneration(raw, err) != ""
}

func SetProgramResumeEnabled(profile string, enabled bool) error {
	if profile == "" || !ProgramResumeSupported() {
		return os.ErrInvalid
	}
	value := "off"
	if enabled {
		id, err := NewUUIDv4()
		if err != nil {
			return err
		}
		value = id[0:8] + id[9:13] + id[14:18] + id[19:23] + id[24:]
	}
	return WritePrivateFileAtomic(filepath.Join(profile, "native-pty", ProgramResumeSettingFile), []byte(value))
}
