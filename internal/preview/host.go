// Package preview exposes local dev servers on their own hostnames.
//
// A preview is reached at p-<id>.<any domain>: only the leftmost DNS label is
// read, so the console's domain can change without touching SoloQueue. The
// ingress (Cloudflare Tunnel + Access, an SSH tunnel, ...) owns TLS and
// authentication; this package only maps an id to a loopback port, and can
// own the dev server process that listens there.
package preview

import (
	"crypto/rand"
	"net"
	"strings"
)

// HostPrefix starts the leftmost label of every preview hostname.
const HostPrefix = "p-"

const (
	idLen      = 8
	idAlphabet = "abcdefghijklmnopqrstuvwxyz234567"
)

// ParseHost reports whether host (an HTTP Host header, port allowed) names a
// preview, and returns its id. Any label starting with HostPrefix is a preview
// host, valid id or not, so the console is never served on preview origins.
func ParseHost(host string) (id string, ok bool) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	label, _, _ := strings.Cut(strings.ToLower(host), ".")
	if !strings.HasPrefix(label, HostPrefix) {
		return "", false
	}
	return strings.TrimPrefix(label, HostPrefix), true
}

// HostLabel is the leftmost label that routes to the preview id.
func HostLabel(id string) string { return HostPrefix + id }

func validID(id string) bool {
	if len(id) != idLen {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune(idAlphabet, c) {
			return false
		}
	}
	return true
}

func newID() string {
	buf := make([]byte, idLen)
	_, _ = rand.Read(buf)
	for i, b := range buf {
		buf[i] = idAlphabet[int(b)%len(idAlphabet)]
	}
	return string(buf)
}
