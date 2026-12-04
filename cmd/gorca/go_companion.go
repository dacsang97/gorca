package main

import (
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/egoist/mygo"
)

func findGoCompanionBundle() (string, error) {
	resources, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "", err
	}
	bundle, err := orcad.ResolveBundledNativeOrcad(true, resources)
	if err != nil {
		return "", err
	}
	return bundle.OrcadBinary, nil
}
