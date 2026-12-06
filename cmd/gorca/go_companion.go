package main

import (
	"path/filepath"
	"runtime"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/egoist/mygo"
)

func findGoCompanionBundle() (string, error) {
	resources, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "", err
	}
	dir := "orcad"
	if runtime.GOOS == "windows" {
		dir = "orcad-payload"
	}
	bundle, err := orcad.VerifyPackagedOrcad(filepath.Join(resources, dir))
	if err != nil {
		return "", err
	}
	return bundle.OrcadBinary, nil
}
