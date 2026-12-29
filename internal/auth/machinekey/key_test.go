package machinekey

import (
	"crypto/sha256"
	"regexp"
	"strings"
	"testing"
)

func TestGenerateAndSplit(t *testing.T) {
	key, prefix, hash, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^fw_[a-z2-7]{8}_[A-Za-z0-9_-]{43}$`).MatchString(key) {
		t.Fatalf("format: %d characters", len(key))
	}
	if key[3:11] != prefix || hash != sha256.Sum256([]byte(key)) {
		t.Error("prefix or hash do not match the key")
	}
	p, h, ok := Split(key)
	if !ok || p != prefix || h != hash {
		t.Error("Split does not return what Generate did")
	}
	other, _, _, err := Generate()
	if err != nil || other == key {
		t.Error("keys repeat")
	}
}

func TestSplitRefuses(t *testing.T) {
	key, _, _, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"empty":     "",
		"short":     key[:len(key)-1],
		"long":      key + "A",
		"scheme":    "xx" + key[2:],
		"separator": key[:11] + "-" + key[12:],
		"prefix":    "fw_ABCDEFGH" + key[11:],
		"secret":    key[:12] + strings.Repeat("!", 43),
	} {
		if _, _, ok := Split(bad); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}
