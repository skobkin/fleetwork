// Package ui authenticates the human user of the web interface.
package ui

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Parameters of new hashes.
const (
	argonMemoryKiB = 64 * 1024
	argonTime      = 3
	argonThreads   = 4
	saltLen        = 16
	keyLen         = 32
)

// Bounds a configured hash must respect, so that a mistake cannot make every
// login exhaust memory or CPU.
const (
	maxMemoryKiB = 256 * 1024
	maxTime      = 10
	maxThreads   = 16
	minSaltLen   = 8
	minKeyLen    = 16
	maxFieldLen  = 64
	maxPHCLen    = 256
)

// errHash deliberately says nothing about the rejected string.
var errHash = errors.New("not a supported argon2id hash (PHC format, m<=262144, t<=10, p<=16)")

// Hash is a parsed Argon2id password hash. The zero value matches nothing.
type Hash struct {
	memory, time uint32
	threads      uint8
	salt, key    []byte
	fingerprint  string
}

// HashPassword returns an Argon2id hash of pw in PHC string format.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemoryKiB, argonThreads, keyLen)
	b64 := base64.RawStdEncoding

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemoryKiB, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// ParseHash parses a PHC string produced by HashPassword or a compatible tool.
func ParseHash(phc string) (Hash, error) {
	parts := strings.Split(phc, "$")
	if len(phc) > maxPHCLen || len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return Hash{}, errHash
	}
	params := strings.Split(parts[3], ",")
	if len(params) != 3 {
		return Hash{}, errHash
	}
	var values [3]uint32
	for i, prefix := range []string{"m=", "t=", "p="} {
		digits, ok := strings.CutPrefix(params[i], prefix)
		n, err := strconv.ParseUint(digits, 10, 32)
		if !ok || err != nil {
			return Hash{}, errHash
		}
		values[i] = uint32(n)
	}
	memory, time, threads := values[0], values[1], values[2]
	if time < 1 || time > maxTime || threads < 1 || threads > maxThreads || memory < 8*threads || memory > maxMemoryKiB {
		return Hash{}, errHash
	}
	b64 := base64.RawStdEncoding.Strict()
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) < minSaltLen || len(salt) > maxFieldLen {
		return Hash{}, errHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) < minKeyLen || len(key) > maxFieldLen {
		return Hash{}, errHash
	}
	sum := sha256.Sum256([]byte(phc))

	return Hash{
		memory: memory, time: time, threads: uint8(threads), salt: salt, key: key,
		fingerprint: hex.EncodeToString(sum[:]),
	}, nil
}

// Verify reports whether pw matches the hash. It allocates the hash's memory
// cost, so callers must bound how many run at once.
func (h Hash) Verify(pw string) bool {
	if len(h.key) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(pw), h.salt, h.time, h.memory, h.threads, uint32(len(h.key))) //nolint:gosec // at most 64.

	return subtle.ConstantTimeCompare(got, h.key) == 1
}

// Fingerprint identifies the configured hash, so that UI sessions created
// under another password can be removed.
func (h Hash) Fingerprint() string { return h.fingerprint }

// String keeps the hash out of logs.
func (h Hash) String() string { return "[redacted]" }
