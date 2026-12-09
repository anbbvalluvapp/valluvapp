package common

import (
	"net"
	"os"
	"strings"
	"sync"
)

var defaultTrustedProxies = []string{
	"127.0.0.1",
	"::1",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
}

var (
	trustedProxiesOnce   sync.Once
	cachedTrustedProxies []string
	cachedTrustedIPs     []net.IP
	cachedTrustedCIDRs   []*net.IPNet
)

func loadTrustedProxies() {
	trustedProxiesOnce.Do(func() {
		if raw, exists := os.LookupEnv("VAPP_TRUSTED_PROXIES"); exists {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.EqualFold(trimmed, "none") || trimmed == "-" {
				cachedTrustedProxies = nil
				return
			}
			for _, tok := range strings.Split(trimmed, ",") {
				if p := strings.TrimSpace(tok); p != "" {
					cachedTrustedProxies = append(cachedTrustedProxies, p)
				}
			}
		} else {
			cachedTrustedProxies = append([]string(nil), defaultTrustedProxies...)
		}
		for _, entry := range cachedTrustedProxies {
			if strings.Contains(entry, "/") {
				if _, cidr, err := net.ParseCIDR(entry); err == nil {
					cachedTrustedCIDRs = append(cachedTrustedCIDRs, cidr)
				}
			} else if parsed := net.ParseIP(entry); parsed != nil {
				cachedTrustedIPs = append(cachedTrustedIPs, parsed)
			}
		}
	})
}
