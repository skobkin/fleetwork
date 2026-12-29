// Package mcpserver offers the two plan tools over stateless streamable HTTP.
//
// The fleetwork hook adds the caller's identity to each call in fields that the
// schemas don't publish, so the tools parse their arguments themselves. No
// reply names anything but the calling session's own plan.
//
// The rate limit counts requests, so one request carries one message.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
)

// Every agent session pays for these in tokens, so keep them short.
const (
	setDescription = "Create or revise this session's plan, shown live to the user. " +
		"Use short items. Keep ids to keep history; omitted unfinished items are cancelled. " +
		"Only the user's dashboard changes, so call it in plan mode too, with planning steps as items."
	updateDescription = "Change items of the plan. Put all changes of one reply into one call: parallel calls may apply in any order. " +
		"Use blocked when waiting for the user."

	statusSchema = `{"type":"string","enum":["pending","in_progress","blocked","done","cancelled"]}`

	kindSchema = `{"type":"string","enum":["research","design","code","test","review","docs","release"]}`

	setSchema = `{"type":"object","properties":{
"goal":{"type":"string"},
"items":{"type":"array","items":{"type":"object","properties":{
"id":{"type":"string","description":"existing id; omit for new"},
"text":{"type":"string"},
"status":` + statusSchema + `,
"kind":` + kindSchema + `},"required":["text"]}},
"reason":{"type":"string","description":"why revised"}},
"required":["goal","items"]}`

	updateSchema = `{"type":"object","properties":{
"updates":{"type":"array","items":{"type":"object","properties":{
"id":{"type":"string"},
"status":` + statusSchema + `,
"text":{"type":"string"},
"note":{"type":"string"},
"kind":` + kindSchema + `},"required":["id"]}},
"add":{"type":"array","items":{"type":"object","properties":{
"text":{"type":"string"},
"after_id":{"type":"string"},
"kind":` + kindSchema + `},"required":["text"]}},
"goal":{"type":"string"}}}`
)

const notSaved = "Fleetwork could not save the plan."

var errArguments = errors.New("the arguments don't match the tool's input schema")

const notActive = "The Fleetwork plugin is not active in this session, so the call carries no session identity " +
	"and nothing was saved. Tell the user to install it and to run `fleetwork-client doctor`."

// New handles POST /mcp behind the machine authentication.
func New(svc *fleet.Service) http.Handler {
	server := mcp.NewServer(
		&mcp.Implementation{Name: "fleetwork", Version: buildinfo.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}},
	)
	server.AddTool(tool("plan_set", setDescription, setSchema), planTool(svc, svc.SetPlan))
	server.AddTool(tool("plan_update", updateDescription, updateSchema), planTool(svc, svc.UpdatePlan))

	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			// It refuses a public Host on a loopback connection, which is how a
			// reverse proxy on the same machine connects. DNS rebinding gains
			// nothing here: every request needs a machine key.
			DisableLocalhostProtection: true,
		},
	)

	return singleMessage(handler)
}

// singleMessage refuses JSON-RPC batches, which the SDK accepts from clients of
// older protocol versions.
func singleMessage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpapi.MaxBodyBytes))
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			httpapi.WriteProblem(w, http.StatusRequestEntityTooLarge, "the request body is too large")
		case err != nil:
			httpapi.WriteProblem(w, http.StatusBadRequest, "the request body could not be read")
		case bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("[")):
			httpapi.WriteProblem(w, http.StatusBadRequest, "JSON-RPC batches are not supported")
		default:
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
		}
	})
}

func tool(name, description, schema string) *mcp.Tool {
	no := false

	return &mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: json.RawMessage(schema),
		// Claude Code then offers the tool without a tool search step.
		Meta: mcp.Meta{"anthropic/alwaysLoad": true},
		// The tools write only to the user's dashboard, never to the project.
		// Without the read-only hint Claude Code asks before each call in plan
		// mode, whatever the allow rules say. It also runs read-only calls of
		// one reply in parallel, hence the advice in updateDescription.
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}
}

// readStamp reads what the hook added to the arguments, under the exact names
// only. encoding/json would also take a model's "_FW_AGENT" or "_fw_ſession"
// for them, so a call with such a name, or with a stamp twice, is refused.
func readStamp(arguments json.RawMessage) (who fleet.Identity, err error) {
	if len(arguments) == 0 {
		return who, nil
	}
	fields := []struct {
		name  string
		value *string
		seen  bool
	}{
		{name: hookproto.StampSession, value: &who.SessionID},
		{name: hookproto.StampAgent, value: &who.AgentID},
		{name: hookproto.StampHarness, value: &who.Harness},
	}
	dec := json.NewDecoder(bytes.NewReader(arguments))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return who, errArguments
	}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || dec.Decode(&value) != nil {
			return who, errArguments
		}
		for i := range fields {
			f := &fields[i]
			switch {
			case !strings.EqualFold(key, f.name):
				continue
			case key != f.name || f.seen:
				return who, errors.New(f.name + " is given twice or in another spelling")
			case json.Unmarshal(value, f.value) != nil:
				return who, errors.New("invalid value for " + f.name)
			}
			f.seen = true
		}
	}

	return who, nil
}

func planTool[In any](
	svc *fleet.Service, apply func(context.Context, int64, fleet.Identity, In) (string, error),
) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (result *mcp.CallToolResult, _ error) {
		// The SDK runs this in its own goroutine, where a panic would end the
		// process. The panic's value may quote the arguments: it isn't logged.
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(ctx, "plan tool panicked", "tool", req.Params.Name,
					"type", fmt.Sprintf("%T", p), "stack", string(debug.Stack()))
				result = refusal(notSaved)
			}
		}()
		machineID, ok := httpapi.MachineFrom(ctx)
		if !ok {
			return refusal("a valid machine key is required"), nil
		}
		if err := svc.SpendPlanBytes(machineID, len(req.Params.Arguments)); err != nil {
			return refusal(err.Error()), nil
		}
		who, err := readStamp(req.Params.Arguments)
		if err != nil {
			return refusal(err.Error()), nil
		}
		if who.SessionID == "" || who.Harness == "" {
			return refusal(notActive), nil
		}
		var in In
		if err := parse(req.Params.Arguments, &in); err != nil {
			return refusal(err.Error()), nil
		}
		text, err := apply(ctx, machineID, who, in)
		var forAgent domain.InputError
		switch {
		case errors.As(err, &forAgent):
			return refusal(forAgent.Error()), nil
		case err != nil:
			slog.ErrorContext(ctx, "plan tool", "tool", req.Params.Name, "machine", machineID, "error", err)

			return refusal(notSaved), nil
		}

		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	}
}

// parse reads the arguments; its error names the wrong field, not its value.
func parse(arguments json.RawMessage, into any) error {
	if len(arguments) == 0 {
		return nil
	}
	err := json.Unmarshal(arguments, into)
	var wrongType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &wrongType) && wrongType.Field != "":
		return errors.New("invalid value for " + wrongType.Field + "; see the tool's input schema")
	case err != nil:
		return errArguments
	}

	return nil
}

func refusal(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
