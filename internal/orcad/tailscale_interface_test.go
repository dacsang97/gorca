package orcad

import (
	"net"
	"testing"
)

func TestTailscaleInterfaceIPv4(t *testing.T) {
	for _, tt := range []struct {
		name, adapter string
		ips           []string
		want          string
	}{
		{"named Linux", "tailscale0", []string{"100.80.2.3"}, "100.80.2.3"},
		{"named Windows", "Tailscale", []string{"100.80.2.3"}, "100.80.2.3"},
		{"macOS tunnel", "utun4", []string{"100.80.2.3", "fd7a:115c:a1e0:4::1"}, "100.80.2.3"},
		{"other VPN", "utun4", []string{"100.80.2.3", "fd7a:115c:a1e1::1"}, ""},
		{"carrier NAT", "en0", []string{"100.80.2.3"}, ""},
		{"no CGNAT IPv4", "tailscale0", []string{"192.168.1.2", "fd7a:115c:a1e0::1"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var addrs []net.Addr
			for _, ip := range tt.ips {
				addrs = append(addrs, &net.IPNet{IP: net.ParseIP(ip)})
			}
			if got := tailscaleInterfaceIPv4(tt.adapter, addrs); got != tt.want {
				t.Fatalf("detected %q, want %q", got, tt.want)
			}
		})
	}
}
