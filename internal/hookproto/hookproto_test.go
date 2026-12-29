package hookproto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func valid() Event {
	return Event{
		V: 1, Harness: HarnessClaude, Event: EventStop, At: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		SessionID: "abc-1.2:3_4", CWD: "/home/dev/a b's ü \U0001f469\u200d\U0001f4bb \u200c",
	}
}

func TestValidate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	ok := valid()
	ok.AgentID, ok.SessionID, ok.CWD = strings.Repeat("a", 128), strings.Repeat("s", 128), "/"+strings.Repeat("d", 4095)
	ok.ToolUseID = "exec-328428f4-42a3-410a-a3fb-f9317ed8bcf0"
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Event){
		"version":          func(e *Event) { e.V = 2 },
		"harness":          func(e *Event) { e.Harness = "other" },
		"no event":         func(e *Event) { e.Event = "" },
		"long event":       func(e *Event) { e.Event = strings.Repeat("e", 65) },
		"no session":       func(e *Event) { e.SessionID = "" },
		"long session":     func(e *Event) { e.SessionID = strings.Repeat("s", 129) },
		"session chars":    func(e *Event) { e.SessionID = "a;rm -rf" },
		"session newline":  func(e *Event) { e.SessionID = "abc\n" },
		"agent chars":      func(e *Event) { e.AgentID = "a b" },
		"tool use chars":   func(e *Event) { e.ToolUseID = "a/b" },
		"long tool use":    func(e *Event) { e.ToolUseID = strings.Repeat("t", 129) },
		"relative cwd":     func(e *Event) { e.CWD = "src/x" },
		"empty cwd":        func(e *Event) { e.CWD = "" },
		"control in cwd":   func(e *Event) { e.CWD = "/a\nb" },
		"bidi in cwd":      func(e *Event) { e.CWD = "/a\u202eb" },
		"invisible in cwd": func(e *Event) { e.CWD = "/a\u200bb" },
		"long cwd":         func(e *Event) { e.CWD = "/" + strings.Repeat("d", 4096) },
		"negative waiting": func(e *Event) { e.BackgroundTasks = -1 },
	} {
		e := valid()
		mutate(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The IDs in the recorded payloads of both harnesses must be acceptable.
func TestRecordedIDsAreValid(t *testing.T) {
	files, err := filepath.Glob("../hookclient/testdata/*/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no payloads: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			SessionID string `json:"session_id"`
			AgentID   string `json:"agent_id"`
			ToolUseID string `json:"tool_use_id"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		e := valid()
		e.SessionID, e.AgentID, e.ToolUseID = payload.SessionID, payload.AgentID, payload.ToolUseID
		if err := e.Validate(); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}
