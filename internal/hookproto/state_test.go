package hookproto

import (
	"slices"
	"strings"
	"testing"
)

func TestValidateStateFields(t *testing.T) {
	ok := valid()
	ok.PromptID, ok.Command, ok.SpawnedAgent = "c130e249-1857", "superpowers:brainstorm_2.x-y", "a11a62e61e5ba7b42"
	ok.BackgroundAgents = slices.Repeat([]string{"a1"}, 64)
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Event){
		"prompt id":    func(e *Event) { e.PromptID = "a b" },
		"command":      func(e *Event) { e.Command = "two words" },
		"slash":        func(e *Event) { e.Command = "/review" },
		"long command": func(e *Event) { e.Command = strings.Repeat("c", 65) },
		"agent list":   func(e *Event) { e.BackgroundAgents = []string{"a1", "a b"} },
		"empty agent":  func(e *Event) { e.BackgroundAgents = []string{""} },
		"many agents":  func(e *Event) { e.BackgroundAgents = slices.Repeat([]string{"a1"}, 65) },
		"spawned":      func(e *Event) { e.SpawnedAgent = "a/b" },
	} {
		e := valid()
		mutate(&e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
