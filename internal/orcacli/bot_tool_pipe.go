package orcacli

// `orca __bot-tool-pipe <address>`: how a bot's agent reaches one of its command tools. orcad runs
// the tool (with the env it keeps private); this joins the agent's stdin and stdout to it. The
// address is orcad's loopback front, never anywhere else.

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const botToolPipeProtocol = "orca-stdio"

func runBotToolPipe(target string, stdin io.Reader, stdout, stderr io.Writer) int {
	u, err := url.Parse(target)
	host := ""
	if err == nil {
		host = u.Hostname()
	}
	if err != nil || u.Scheme != "http" || (host != "127.0.0.1" && host != "::1") || !strings.HasPrefix(u.Path, "/stdio/") || u.RawQuery != "" {
		fmt.Fprintln(stderr, "orca: a bot tool's address is orcad's own, on this computer")
		return 2
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		fmt.Fprintln(stderr, "orca: orcad is not reachable for this tool:", err)
		return 1
	}
	defer conn.Close()
	req, _ := http.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", botToolPipeProtocol)
	if err := req.Write(conn); err != nil {
		fmt.Fprintln(stderr, "orca:", err)
		return 1
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		fmt.Fprintln(stderr, "orca:", err)
		return 1
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		fmt.Fprintf(stderr, "orca: the tool is not available (%s)\n", resp.Status)
		return 1
	}
	go func() {
		_, _ = io.Copy(conn, stdin)
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	_, _ = io.Copy(stdout, br)
	return 0
}
