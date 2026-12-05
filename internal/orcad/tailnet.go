package orcad

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/net/idna"
)

var tailnetPrefixes = [...]netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// TailnetHost canonicalizes an explicit Tailscale IP or MagicDNS name without
// looking it up. Use the same IDNA conversion as net/http's dialer.
func TailnetHost(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() == "" && (tailnetPrefixes[0].Contains(ip.Unmap()) || tailnetPrefixes[1].Contains(ip)) {
			return ip.Unmap().String()
		}
		return ""
	}
	ascii, err := idna.Lookup.ToASCII(host)
	ascii = strings.ToLower(strings.TrimSuffix(ascii, "."))
	if err == nil && strings.HasSuffix(ascii, ".ts.net") {
		return ascii
	}
	return ""
}

func TailnetEnabledPath(profile string) string {
	return filepath.Join(profile, "embedded-tailnet-enabled")
}

func TailnetEnabled(profile string) bool {
	if profile == "" {
		return false
	}
	info, err := os.Stat(TailnetEnabledPath(profile))
	return err == nil && info.Mode().IsRegular()
}
