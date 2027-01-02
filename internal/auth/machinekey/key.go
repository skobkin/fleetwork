// Package machinekey creates and reads the keys machines authenticate with.
package machinekey

import "fleetwork/internal/auth/bearer"

const scheme = "fw_"

// Generate creates a key. prefix finds the stored hash; only the two are kept.
func Generate() (key, prefix string, hash [32]byte, err error) { return bearer.Generate(scheme) }

// Split returns the lookup prefix and hash of a well-formed key.
func Split(key string) (prefix string, hash [32]byte, ok bool) { return bearer.Split(scheme, key) }
