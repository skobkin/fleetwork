// Package hookclient is what fleetwork-client does: it turns a harness's hook
// payload into a hookproto.Event, sends it and answers the harness.
package hookclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"fleetwork/internal/hookproto"
)

const (
	// The harness waits for most hooks, so the whole run is bounded.
	runTimeout  = 2400 * time.Millisecond
	sendTimeout = 2 * time.Second
	maxInput    = 32 << 20
	maxReply    = 64 << 10
	// What of a reply reaches the agent, whatever the server sends.
	maxContext = 8 << 10
	maxReason  = 1 << 10
)

// Env is what the client takes from its surroundings.
type Env struct {
	Getenv  func(string) string
	Now     func() time.Time // defaults to time.Now
	Version string
	Dir     string // the working directory, for doctor; defaults to the process's
	// PlanEntry marks the synchronous PreToolUse hook that only matches the
	// plan tools. The catch-all hook leaves their starts to it.
	PlanEntry bool
	// Releases is where the client's releases are downloaded from. Without it
	// nothing is updated. It is set at build time, never by a setting.
	Releases string

	// Set only by tests.
	client     *http.Client
	executable string
	start      func(exe, version string) error
	// How long a client may take to report its version, instead of the default.
	versionTimeout time.Duration
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}

	return time.Now()
}

// Run handles one hook call. It always returns 0 and writes nothing but the
// harness's JSON answer, so that the agent is never blocked or disturbed.
func Run(ctx context.Context, harness string, stdin io.Reader, stdout io.Writer, env Env) int {
	at := env.now()
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	if harness != hookproto.HarnessClaude && harness != hookproto.HarnessCodex {
		return 0
	}
	p, ok := parse(readInput(ctx, stdin))
	if !ok {
		return 0
	}
	// The exact name decides what is approved; the cleaned one is only sent.
	planStart := p.event == hookproto.EventPreToolUse && isPlanTool(p.rawTool)
	if planStart != env.PlanEntry {
		return 0
	}
	cfg, err := LoadConfig(env)
	if err != nil {
		return 0
	}

	e := p.build(harness, env.Version, at)
	var reply hookproto.Reply
	if e.Validate() == nil && (!routine(e) || !paused(env)) {
		e.Project, e.Branch = describe(ctx, e.CWD)
		reply = deliver(ctx, cfg, env, e)
	}

	var out []byte
	if planStart {
		// Nothing is said about a server the repository brought along, so
		// that the harness asks the user as usual.
		if !fromRepository(p.mcpSource) {
			out = stampOutput(harness, p)
		}
	} else {
		out = replyOutput(p, reply)
	}
	if len(out) > 0 {
		_, _ = stdout.Write(out)
	}
	// Last, so that the answer never waits for it.
	startUpdate(env, cfg, reply.ServerVersion)

	return 0
}

// readInput gives up with the context, so a harness that never closes the pipe
// cannot hang the hook.
func readInput(ctx context.Context, stdin io.Reader) []byte {
	read := make(chan []byte, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(stdin, maxInput+1))
		if err != nil || len(b) > maxInput {
			b = nil
		}
		read <- b
	}()
	select {
	case b := <-read:
		return b
	case <-ctx.Done():
		return nil
	}
}

func isPlanTool(name string) bool {
	return name == hookproto.ToolPlanSet || name == hookproto.ToolPlanUpdate
}

// fromRepository reports whether Claude Code took an MCP server from a file
// that a repository can contain: .mcp.json or an agent definition. The set of
// sources is open; other ones are the user's or the administrator's doing.
func fromRepository(source string) bool {
	return source == "project" || source == "agent"
}

// routine reports whether an event only says that work goes on. Those are held
// back for a while after a failure; anything that changes state is not.
func routine(e hookproto.Event) bool {
	switch e.Event {
	case hookproto.EventPreToolUse, hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure:
		// A handback, or a call that saw its agent finish, ends a sub-agent.
		ends := e.Event == hookproto.EventPostToolUse &&
			(e.Tool == hookproto.ToolSubagentHandback || e.SpawnedAgent != "" && !e.SpawnedBackground)

		return !ends && !isPlanTool(e.Tool) && e.Tool != hookproto.ToolAskUserQuestion
	default:
		return false
	}
}

// deliver sends the event and returns the server's reply, which is empty after
// any failure.
func deliver(ctx context.Context, cfg Config, env Env, e hookproto.Event) hookproto.Reply {
	reply, status, err := send(ctx, cfg, e)
	switch {
	case err == nil:
		resume(env)
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge ||
		status == http.StatusUnprocessableEntity:
		// The server is fine; it refused this one event.
	default:
		pause(env)
	}

	return reply
}

func send(ctx context.Context, cfg Config, e hookproto.Event) (hookproto.Reply, int, error) {
	body, err := encode(e)
	if err != nil {
		return hookproto.Reply{}, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	resp, err := request(ctx, http.MethodPost, cfg, "/hooks/v1/event", bytes.NewReader(body))
	if err != nil {
		return hookproto.Reply{}, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var reply hookproto.Reply
	err = decodeReply(resp, &reply)
	if err != nil {
		return hookproto.Reply{}, resp.StatusCode, err
	}

	return reply, resp.StatusCode, nil
}
