package domain

import "time"

// Machine is a computer whose agents report with one key.
type Machine struct {
	ID            int64
	Name          string
	KeyPrefix     string // empty while revoked
	CreatedAt     time.Time
	LastUsedAt    *time.Time
	RevokedAt     *time.Time
	ClientVersion string
	OpenSessions  int
}

// SessionRecord is a stored session with what is shown along with it.
type SessionRecord struct {
	Session
	MachineName string
	HistorySeq  int64 // order in which sessions ended; the history cursor
}

// Event is one stored entry of a session's timeline.
type Event struct {
	ID   int64
	At   time.Time
	Kind string
	Data map[string]string
}

// SessionDetail is a session with all its plans and its timeline.
type SessionDetail struct {
	SessionRecord
	Plans  []Plan  // newest first
	Events []Event // newest first
}

// APIToken is what an app authenticates with to read the API.
type APIToken struct {
	ID         int64
	Name       string
	Prefix     string // of the secret, to tell the tokens apart
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// UISession is a signed-in browser.
type UISession struct {
	Fingerprint string // of the password hash it was created under
	CreatedAt   time.Time
	LastSeenAt  time.Time
}
