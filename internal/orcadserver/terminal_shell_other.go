//go:build !darwin && !linux

package orcadserver

import "errors"

func defaultLoginShellLookup() (string, error) {
	return "", errors.New("login shell lookup unsupported on this platform")
}
