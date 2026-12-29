// Package clientip finds a client's address behind trusted reverse proxies.
package clientip

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Resolve returns the address of the client that sent r. X-Forwarded-For is
// read only when the connection comes from a trusted address, and from the
// right: each trusted proxy vouches for the entry before it, so the first
// untrusted entry is the client. When all are trusted the farthest one is the
// client. A malformed entry ends the chain and leaves the connection's
// address. The result is the zero Addr if even that can't be parsed.
func Resolve(r *http.Request, trusted []netip.Prefix) netip.Addr {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	// IPv4 arrives mapped into IPv6 on dual-stack sockets.
	peer := remote.Addr().Unmap().WithZone("")
	isTrusted := func(a netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	if !isTrusted(peer) {
		return peer
	}
	chain := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	client := peer
	for chain != "" {
		i := strings.LastIndexByte(chain, ',')
		entry := strings.TrimSpace(chain[i+1:])
		chain = chain[:max(i, 0)]
		hop, ok := parseHop(entry)
		if !ok {
			return peer
		}
		if !isTrusted(hop) {
			return hop
		}
		client = hop
	}

	return client
}

// parseHop accepts the forms proxies write: an address, with or without
// brackets or a port.
func parseHop(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil {
		ap, err := netip.ParseAddrPort(s)
		if err != nil {
			return netip.Addr{}, false
		}
		a = ap.Addr()
	}
	if a.Zone() != "" {
		return netip.Addr{}, false
	}

	return a.Unmap(), true
}
