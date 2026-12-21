package grpctraces

import (
	"net"
	"testing"
)

type fuzzAddr string

func (a fuzzAddr) Network() string { return "fuzz" }
func (a fuzzAddr) String() string  { return string(a) }

func FuzzClientServerHostPort(f *testing.F) {
	f.Add("api.example.com:443", "10.0.0.1:443")
	f.Add("[2001:db8::1]", "[2001:db8::1]:9090")
	f.Add("", "/tmp/svc:1.sock")
	f.Add("", "pipe")
	f.Add("", ":1")
	f.Add(":1", "")
	f.Add("service.internal", "")

	f.Fuzz(func(t *testing.T, authority, rawAddr string) {
		var addr net.Addr
		if rawAddr != "" {
			addr = fuzzAddr(rawAddr)
		}
		host, port := clientServerHostPort(authority, addr)
		if port < 0 {
			t.Fatalf("clientServerHostPort(%q, %q) returned negative port %d", authority, rawAddr, port)
		}
		if host == "" && port != 0 {
			t.Fatalf("clientServerHostPort(%q, %q) returned empty host with port %d", authority, rawAddr, port)
		}
		// UnixAddr must always return empty host and zero port.
		uh, up := splitNetAddr(&net.UnixAddr{Name: rawAddr, Net: "unix"})
		if uh != "" || up != 0 {
			t.Fatalf("splitNetAddr(UnixAddr(%q)) = (%q, %d), want empty", rawAddr, uh, up)
		}
	})
}
