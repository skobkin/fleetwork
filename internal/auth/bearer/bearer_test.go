package bearer

import (
	"net/http"
	"testing"
	"time"
)

func TestSchemesDoNotMix(t *testing.T) {
	key, prefix, hash, err := Generate("fwa_")
	if err != nil {
		t.Fatal(err)
	}
	if p, h, ok := Split("fwa_", key); !ok || p != prefix || h != hash {
		t.Error("Split does not return what Generate did")
	}
	if _, _, ok := Split("fw_", key); ok {
		t.Error("another scheme was accepted")
	}
}

func TestFromHeader(t *testing.T) {
	for name, c := range map[string]struct {
		headers []string
		value   string
		ok      bool
	}{
		"none":    {nil, "", false},
		"bearer":  {[]string{"Bearer x"}, "x", true},
		"lower":   {[]string{"bearer x y"}, "x y", true},
		"basic":   {[]string{"Basic x"}, "", false},
		"bare":    {[]string{"Bearer"}, "", false},
		"several": {[]string{"Bearer x", "Bearer x"}, "", false},
	} {
		value, ok := FromHeader(http.Header{"Authorization": c.headers})
		if value != c.value || ok != c.ok {
			t.Errorf("%s: %q %v", name, value, ok)
		}
	}
}

func TestLimiterIsPerID(t *testing.T) {
	l, now := NewLimiter(1, 1), time.Unix(100, 0)
	if !l.Allow(1, now) || l.Allow(1, now) || !l.Allow(2, now) || !l.Allow(1, now.Add(time.Second)) {
		t.Error("wrong allowance")
	}
}
