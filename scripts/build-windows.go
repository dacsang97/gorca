//go:build ignore

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := build(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "build-windows:", err)
		os.Exit(1)
	}
}

func build(args []string) error {
	// MyGo's generated installers terminate all processes below $INSTDIR, including legacy Orcad workers.
	const modulePath = "github.com/egoist/mygo"
	download, err := exec.Command("go", "mod", "download", "-json", modulePath).Output()
	if err != nil {
		return fmt.Errorf("download pinned MyGo: %w: %s", err, download)
	}
	var module struct{ Dir string }
	if err := json.Unmarshal(download, &module); err != nil {
		return err
	}
	if module.Dir == "" {
		return fmt.Errorf("go mod download did not return the pinned MyGo directory")
	}
	temp, err := os.MkdirTemp("", "gorca-nsis-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	copyDir := filepath.Join(temp, "mygo")
	if err := os.CopyFS(copyDir, os.DirFS(module.Dir)); err != nil {
		return err
	}
	const old = `$_.ExecutablePath.StartsWith($dir, [StringComparison]::OrdinalIgnoreCase)`
	const scope = `[string]::Equals($_.ExecutablePath, ($dir + 'gorca.exe'), [StringComparison]::OrdinalIgnoreCase)`
	for _, name := range []string{"nsis.go", "installps1.go"} {
		target := filepath.Join(copyDir, "cmd", "mygo", name)
		data, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		text := string(data)
		if strings.Count(text, old) != 1 {
			return fmt.Errorf("MyGo's %s changed; verify its process scope before packaging", name)
		}
		if err := os.WriteFile(target, []byte(strings.Replace(text, old, scope, 1)), 0o600); err != nil {
			return err
		}
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(temp, name), data, 0o600); err != nil {
			return err
		}
	}
	modfile := "-modfile=" + filepath.Join(temp, "go.mod")
	edit := exec.Command("go", "mod", "edit", modfile, "-replace="+modulePath+"="+filepath.ToSlash(copyDir))
	if out, err := edit.CombinedOutput(); err != nil {
		return fmt.Errorf("prepare MyGo build module: %w: %s", err, out)
	}
	cmd := exec.Command("go", append([]string{"tool", modfile, "mygo"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
