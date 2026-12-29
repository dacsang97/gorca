//go:build !windows

package sshhost

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets this test binary stand in for ssh, for its askpass helper and for the server
// that is copied to a host.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "ssh" {
		os.Exit(fakeSSH(os.Args[1:]))
	}
	if code, handled := RunAskpass(os.Args, os.Stdout); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// fakeSSH does what GOrca needs of ssh: it asks for the password FAKE_SSH_PASSWORD, forwards the
// -L port and runs the command in a shell whose home is FAKE_SSH_HOME.
func fakeSSH(args []string) int {
	fs := flag.NewFlagSet("ssh", flag.ContinueOnError)
	var forward string
	config := fs.Bool("G", false, "")
	fs.Bool("T", false, "")
	fs.StringVar(&forward, "L", "", "")
	for _, name := range []string{"p", "l", "i"} {
		fs.String(name, "", "")
	}
	fs.Func("o", "", func(string) error { return nil })
	if fs.Parse(args) != nil {
		return 255
	}
	if *config {
		fmt.Println("hostname resolved.example\nport 2200\nstricthostkeychecking ask")
		return 0
	}
	if says := os.Getenv("FAKE_SSH_FAILURE"); says != "" {
		fmt.Fprintln(os.Stderr, says)
		return 255
	}
	if want := os.Getenv("FAKE_SSH_PASSWORD"); want != "" {
		for try := 0; ; try++ {
			if try == 3 {
				fmt.Fprintln(os.Stderr, "dev@box: Permission denied (publickey,password).")
				return 255
			}
			cmd := exec.Command(os.Getenv("SSH_ASKPASS"), "dev@box's password: ")
			out, err := cmd.Output()
			if err == nil && strings.TrimRight(string(out), "\n") == want {
				break
			}
		}
	}
	if forward != "" {
		parts := strings.Split(forward, ":")
		l, err := net.Listen("tcp4", parts[0]+":"+parts[1])
		if err != nil {
			return 255
		}
		go func() {
			for {
				in, err := l.Accept()
				if err != nil {
					return
				}
				go func() {
					defer in.Close()
					out, err := net.Dial("tcp4", parts[2]+":"+parts[3])
					if err != nil {
						return
					}
					defer out.Close()
					go func() { _, _ = io.Copy(out, in) }()
					_, _ = io.Copy(in, out)
				}()
			}
		}()
	}
	fmt.Println("Welcome to the box!")
	cmd := exec.Command("/bin/sh", "-c", fs.Arg(fs.NArg()-1))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "HOME="+os.Getenv("FAKE_SSH_HOME"))
	if cmd.Run() != nil {
		return 1
	}
	return 0
}

// useFakeSSH puts the stand-in first on PATH and returns the host's home.
func useFakeSSH(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, home := t.TempDir(), t.TempDir()
	if err := os.Symlink(self, filepath.Join(bin, "ssh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_SSH_HOME", home)
	return home
}
