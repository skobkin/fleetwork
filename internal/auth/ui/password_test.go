package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestHashRoundTrip(t *testing.T) {
	phc, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(phc, "$argon2id$v=19$m=65536,t=3,p=4$") || len(strings.Split(phc, "$")) != 6 {
		t.Fatalf("unexpected format: %s", phc)
	}
	h, err := ParseHash(phc)
	if err != nil {
		t.Fatal(err)
	}
	if !h.Verify("correct horse") {
		t.Error("correct password rejected")
	}
	if h.Verify("correct horsf") || h.Verify("") {
		t.Error("wrong password accepted")
	}
	other, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	o, err := ParseHash(other)
	if err != nil {
		t.Fatal(err)
	}
	if other == phc || o.Fingerprint() == h.Fingerprint() {
		t.Error("salt is not random")
	}
	if (Hash{}).Verify("") {
		t.Error("zero hash verifies")
	}
	if s := fmt.Sprintf("%v %+v", h, h); strings.Contains(s, "salt") || strings.ContainsAny(s, "0123456789") {
		t.Errorf("hash is printable: %s", s)
	}
}

func TestParseHashRefuses(t *testing.T) {
	const salt, key = "c29tZXNhbHQxMjM0NTY", "a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2U"
	build := func(alg, params string) string {
		return "$" + alg + "$v=19$" + params + "$" + salt + "$" + key
	}
	if _, err := ParseHash(build("argon2id", "m=262144,t=10,p=16")); err != nil {
		t.Errorf("limits must be accepted: %v", err)
	}
	for name, phc := range map[string]string{
		"argon2i":   build("argon2i", "m=65536,t=3,p=4"),
		"bcrypt":    "$2y$12$abcdefghijklmnopqrstuuabcdefghijklmnopqrstuvwxyzabcde",
		"big m":     build("argon2id", "m=262145,t=3,p=4"),
		"big t":     build("argon2id", "m=65536,t=11,p=4"),
		"big p":     build("argon2id", "m=65536,t=3,p=17"),
		"zero t":    build("argon2id", "m=65536,t=0,p=4"),
		"zero p":    build("argon2id", "m=65536,t=3,p=0"),
		"small m":   build("argon2id", "m=8,t=3,p=4"),
		"version":   "$argon2id$v=16$m=65536,t=3,p=4$" + salt + "$" + key,
		"short key": "$argon2id$v=19$m=65536,t=3,p=4$" + salt + "$a2V5",
		"bad b64":   "$argon2id$v=19$m=65536,t=3,p=4$" + salt + "$!!!",
		"trailing":  build("argon2id", "m=65536,t=3,p=4") + "$x",
		"params":    build("argon2id", "t=3,m=65536,p=4"),
		"empty":     "",
	} {
		if _, err := ParseHash(phc); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
