//go:build (!darwin || ios) && (!linux || android) && !windows

package orcadserver

import (
	"errors"
	"os"
)

func exchangeSkillDirsAt(_ *os.File, _ string, _ *os.File, _ string) error {
	return errSkillExchangeUnsupported
}

func renameNoClobberAt(_ *os.File, _ string, _ *os.File, _ string) error {
	return errors.ErrUnsupported
}
