// Package bearer holds what the secrets sent as a bearer token share: their
// form, the header they come in and the rate of their owners. A scheme such as
// "fw_" tells one kind from another.
//
// A key is random, so a single SHA-256 is enough to store it: a slow password
// hash would only delay every request.
package bearer

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

const (
	prefixLen    = 8
	secretBytes  = 32
	secretLen    = 43 // unpadded base64url of secretBytes
	prefixLetter = "abcdefghijklmnopqrstuvwxyz234567"
)

// Generate creates a key. prefix finds the stored hash; only the two are kept.
func Generate(scheme string) (key, prefix string, hash [32]byte, err error) {
	secret := make([]byte, secretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", "", hash, fmt.Errorf("generate key: %w", err)
	}
	prefix = strings.ToLower(rand.Text()[:prefixLen])
	key = scheme + prefix + "_" + base64.RawURLEncoding.EncodeToString(secret)

	return key, prefix, sha256.Sum256([]byte(key)), nil
}

// Split returns the lookup prefix and hash of a well-formed key of the scheme.
func Split(scheme, key string) (prefix string, hash [32]byte, ok bool) {
	rest, found := strings.CutPrefix(key, scheme)
	if !found || len(rest) != prefixLen+1+secretLen || rest[prefixLen] != '_' ||
		strings.Trim(rest[:prefixLen], prefixLetter) != "" {
		return "", hash, false
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(rest[prefixLen+1:]); err != nil {
		return "", hash, false
	}

	return rest[:prefixLen], sha256.Sum256([]byte(key)), true
}
