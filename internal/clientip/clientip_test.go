package clientip

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestResolve(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	for name, c := range map[string]struct {
		remote string
		xff    []string
		want   string
	}{
		"direct":                    {"203.0.113.5:1000", nil, "203.0.113.5"},
		"untrusted peer is ignored": {"203.0.113.5:1000", []string{"198.51.100.1"}, "203.0.113.5"},
		"one proxy":                 {"10.0.0.1:1000", []string{"198.51.100.1"}, "198.51.100.1"},
		"read from the right":       {"10.0.0.1:1000", []string{"1.2.3.4, 198.51.100.1, 10.0.0.2"}, "198.51.100.1"},
		"several headers":           {"10.0.0.1:1000", []string{"1.2.3.4", "198.51.100.1", "10.0.0.2"}, "198.51.100.1"},
		"client inside the range":   {"10.0.0.1:1000", []string{"10.1.1.1, 10.0.0.2"}, "10.1.1.1"},
		"no header":                 {"10.0.0.1:1000", nil, "10.0.0.1"},
		"garbage stops the walk":    {"10.0.0.1:1000", []string{"198.51.100.1, nonsense"}, "10.0.0.1"},
		"garbage left of client":    {"10.0.0.1:1000", []string{"nonsense, 198.51.100.1"}, "198.51.100.1"},
		"ports and brackets":        {"[::1]:1000", []string{"[2001:db8::1]:443"}, "2001:db8::1"},
		"mapped peer":               {"[::ffff:10.0.0.1]:1000", []string{"198.51.100.1"}, "198.51.100.1"},
	} {
		r := &http.Request{RemoteAddr: c.remote, Header: http.Header{}}
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		r.Header.Set("X-Real-IP", "192.0.2.9")
		r.Header.Set("Forwarded", "for=192.0.2.9")
		if got := Resolve(r, trusted); got.String() != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if got := Resolve(&http.Request{RemoteAddr: "pipe"}, trusted); got.IsValid() {
		t.Errorf("unparsable peer: %s", got)
	}
}
