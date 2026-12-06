package main

import (
	"path/filepath"
	"runtime"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/egoist/mygo"
)

func findGoCompanionBundle() (orcad.NativeOrcadBundle, error) {
	resources, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return orcad.NativeOrcadBundle{}, err
	}
	dir := "orcad"
	if runtime.GOOS == "windows" {
		dir = "orcad-payload"
	}
	return orcad.VerifyPackagedOrcad(filepath.Join(resources, dir))
}
