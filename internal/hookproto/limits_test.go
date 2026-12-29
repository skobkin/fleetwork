package hookproto

import (
	"strings"
	"testing"
	"time"
)

func TestClientVersionAndTime(t *testing.T) {
	ok := valid()
	ok.ClientVersion = "v1.2.3-4-gabc+dirty " + strings.Repeat("x", 44)
	for _, at := range []time.Time{
		time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2099, 12, 31, 23, 0, 0, 0, time.UTC),
	} {
		ok.At = at
		if err := ok.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(*Event){
		"long version":    func(e *Event) { e.ClientVersion = strings.Repeat("v", 65) },
		"control version": func(e *Event) { e.ClientVersion = "v1\n" },
		"non-ASCII":       func(e *Event) { e.ClientVersion = "v1ü" },
		"no time":         func(e *Event) { e.At = time.Time{} },
		"too early":       func(e *Event) { e.At = time.Date(2019, 12, 31, 23, 59, 59, 0, time.UTC) },
		"too late":        func(e *Event) { e.At = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC) },
	} {
		e := valid()
		mutate(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
