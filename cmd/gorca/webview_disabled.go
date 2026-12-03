//go:build mygo_nowebview

package main

import (
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
)

func buildBrowserAdapter(_ func() *mygo.Window) shell.BrowserAdapter {
	return shell.BrowserAdapter{}
}
