// Package config reads the server settings from FW_ environment variables.
// Errors name the offending variable and never repeat its value.
package config

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"fleetwork/internal/auth/ui"
)

const prefix = "FW_"

// Upper bounds that keep durations from overflowing.
const (
	maxDays  = 36500
	maxHours = 24 * 365
)

// Config holds the server settings.
type Config struct {
	PublicURL      string // normalised origin: scheme://host[:port], no trailing slash
	PasswordHash   ui.Hash
	ListenAddr     string
	DBPath         string
	TrustedProxies []netip.Prefix
	RetentionDays  int
	IdleEnd        time.Duration
	UISessionIdle  time.Duration
	UISessionMax   time.Duration
	LogLevel       slog.Level
	LogFormat      string // "text" or "json"
}

var defaults = map[string]string{
	"FW_PUBLIC_URL":           "",
	"FW_PASSWORD_HASH":        "",
	"FW_PASSWORD_HASH_FILE":   "",
	"FW_LISTEN_ADDR":          ":8080",
	"FW_DB_PATH":              "/data/fleetwork.db",
	"FW_TRUSTED_PROXIES":      "",
	"FW_RETENTION_DAYS":       "30",
	"FW_IDLE_END_HOURS":       "4",
	"FW_UI_SESSION_IDLE_DAYS": "7",
	"FW_UI_SESSION_MAX_DAYS":  "30",
	"FW_LOG_LEVEL":            "info",
	"FW_LOG_FORMAT":           "text",
}

// Load builds a Config from an environment in os.Environ form. An empty value
// counts as unset. Unknown FW_ variables are errors, which catches typos.
func Load(environ []string) (Config, error) {
	values := make(map[string]string, len(defaults))
	var unknown []string
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if _, ok := defaults[name]; !ok {
			unknown = append(unknown, name)

			continue
		}
		values[name] = value
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)

		return Config{}, fmt.Errorf("unknown environment variable: %s", strings.Join(unknown, ", "))
	}
	get := func(name string) string {
		if v := values[name]; v != "" {
			return v
		}

		return defaults[name]
	}

	c := Config{DBPath: get("FW_DB_PATH"), ListenAddr: get("FW_LISTEN_ADDR")}
	var errs []error
	fail := func(name, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: "+format, append([]any{name}, args...)...))
	}
	number := func(name string, limit int) int {
		n, err := strconv.Atoi(get(name))
		if err != nil || n < 1 || n > limit {
			fail(name, "must be a whole number from 1 to %d", limit)
		}

		return n
	}

	var err error
	if c.PublicURL, err = publicURL(get("FW_PUBLIC_URL")); err != nil {
		fail("FW_PUBLIC_URL", "%w", err)
	}
	c.PasswordHash, err = passwordHash(get("FW_PASSWORD_HASH"), get("FW_PASSWORD_HASH_FILE"))
	if err != nil {
		errs = append(errs, err)
	}
	if _, port, err := net.SplitHostPort(c.ListenAddr); err != nil {
		fail("FW_LISTEN_ADDR", "must be host:port or :port")
	} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		fail("FW_LISTEN_ADDR", "has an invalid port")
	}
	if c.TrustedProxies, err = prefixes(get("FW_TRUSTED_PROXIES")); err != nil {
		fail("FW_TRUSTED_PROXIES", "%w", err)
	}
	c.RetentionDays = number("FW_RETENTION_DAYS", maxDays)
	c.IdleEnd = time.Duration(number("FW_IDLE_END_HOURS", maxHours)) * time.Hour
	c.UISessionIdle = time.Duration(number("FW_UI_SESSION_IDLE_DAYS", maxDays)) * 24 * time.Hour
	c.UISessionMax = time.Duration(number("FW_UI_SESSION_MAX_DAYS", maxDays)) * 24 * time.Hour
	switch strings.ToLower(get("FW_LOG_LEVEL")) {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "info":
		c.LogLevel = slog.LevelInfo
	case "warn":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		fail("FW_LOG_LEVEL", "must be debug, info, warn or error")
	}
	c.LogFormat = strings.ToLower(get("FW_LOG_FORMAT"))
	if c.LogFormat != "text" && c.LogFormat != "json" {
		fail("FW_LOG_FORMAT", "must be text or json")
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	return c, nil
}

func publicURL(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", errors.New("must be an address like https://fw.example.com, without a path, query or user")
	}
	host := strings.ToLower(u.Hostname())
	// Browsers send the ASCII form as the Origin, so no request would match.
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) {
		return "", errors.New("must have an international host name in its ASCII form, which starts with xn--")
	}
	// They also shorten an IPv6 address, and open none with a zone.
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", errors.New("must not have an IPv6 address with a zone")
		}
		host = addr.String()
		if addr.Is4In6() { // written in hexadecimal by browsers, but not by String
			b := addr.As16()
			host = fmt.Sprintf("::ffff:%x:%x", binary.BigEndian.Uint16(b[12:]), binary.BigEndian.Uint16(b[14:]))
		}
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", errors.New("has an invalid port")
		}
		port = strconv.FormatUint(n, 10) // without leading zeros
	}
	switch u.Scheme {
	case "https":
		if port == "443" {
			port = ""
		}
	case "http":
		if addr, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !addr.IsLoopback()) {
			return "", errors.New("must use https unless the host is a loopback address")
		}
		if port == "80" {
			port = ""
		}
	default:
		return "", errors.New("must start with https://")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}

	return u.Scheme + "://" + host, nil
}

func passwordHash(value, file string) (ui.Hash, error) {
	name := "FW_PASSWORD_HASH"
	switch {
	case value != "" && file != "":
		return ui.Hash{}, errors.New("set only one of FW_PASSWORD_HASH and FW_PASSWORD_HASH_FILE")
	case value == "" && file == "":
		return ui.Hash{}, errors.New("set FW_PASSWORD_HASH or FW_PASSWORD_HASH_FILE (see: fleetwork hash-password)")
	case file != "":
		name = "FW_PASSWORD_HASH_FILE"
		data, err := os.ReadFile(file) //nolint:gosec // The operator chooses the file.
		if err != nil {
			// The path is the variable's value, so keep it out of the message.
			var pathErr *fs.PathError
			if errors.As(err, &pathErr) {
				err = pathErr.Err
			}

			return ui.Hash{}, fmt.Errorf("%s: cannot read the file: %w", name, err)
		}
		value = fromEnvLine(string(data))
	}
	h, err := ui.ParseHash(value)
	if err != nil {
		return ui.Hash{}, fmt.Errorf("%s: %w", name, err)
	}

	return h, nil
}

// fromEnvLine accepts a file with the bare hash, or with the line that
// `fleetwork hash-password` prints.
func fromEnvLine(content string) string {
	v := strings.TrimSpace(content)
	v, ok := strings.CutPrefix(v, "FW_PASSWORD_HASH=")
	if ok && len(v) > 1 && (v[0] == '\'' || v[0] == '"') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}

	return v
}

func prefixes(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			// Clients are compared as plain IPv4, which a mapped range never holds.
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out = append(out, p.Masked())

			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil || a.Zone() != "" {
			return nil, errors.New("must be a comma-separated list of addresses or CIDR ranges")
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}

	return out, nil
}
