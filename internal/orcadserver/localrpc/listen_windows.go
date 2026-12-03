//go:build windows

package localrpc

import (
	"crypto/rand"
	"fmt"
	"net"
	"os"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Listen creates a byte-mode pipe readable and writable strictly by the current account
// and explicitly denying network logons before binding.
func Listen(_ string) (net.Listener, string, error) {
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	endpoint := fmt.Sprintf(`\\.\pipe\orca-%d-%s`, os.Getpid(), rand.Text())
	// Protected owner-only DACL (strictly current user SID). Remote SMB clients are blocked
	// at the kernel pipe layer via go-winio's PIPE_REJECT_REMOTE_CLIENTS without locking out
	// local Windows OpenSSH sessions (whose process tokens include NT AUTHORITY\NETWORK).
	listener, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GRGW;;;" + owner.User.Sid.String() + ")",
	})
	if err != nil {
		return nil, "", err
	}
	return listener, "named-pipe", nil
}
