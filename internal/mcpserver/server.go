// Package mcpserver offers the two plan tools over stateless streamable HTTP.
//
// The fleetwork hook adds the caller's identity to each call in fields that the
// schemas don't publish, so the tools parse their arguments themselves. No
// reply names anything but the calling session's own plan.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
)

// Every agent session pays for these in tokens, so keep them short.
const (
	setDescription = "Create or revise this session's plan, shown live to the user. " +
		"Use short items. Keep ids to keep history; omitted unfinished items are cancelled."
	updateDescription = "Change items of the plan. Put several status changes into one call. " +
		"Use blocked when waiting for the user."

	statusSchema = `{"type":"string","enum":["pending","in_progress","blocked","done","cancelled"]}`

	setSchema = `{"type":"object","properties":{
"goal":{"type":"string"},
"items":{"type":"array","items":{"type":"object","properties":{
"id":{"type":"string","description":"existing id; omit for new"},
"text":{"type":"string"},
"status":` + statusSchema + `},"required":["text"]}},
"reason":{"type":"string","description":"why revised"}},
"required":["goal","items"]}`

	updateSchema = `{"type":"object","properties":{
"updates":{"type":"array","items":{"type":"object","properties":{
"id":{"type":"string"},
"status":` + statusSchema + `,
"text":{"type":"string"},
"note":{"type":"string"}},"required":["id"]}},
"add":{"type":"array","items":{"type":"object","properties":{
"text":{"type":"string"},
"after_id":{"type":"string"}},"required":["text"]}}}}`
)

const notActive = "The Fleetwork plugin is not active in this session, so the call carries no session identity " +
	"and nothing was saved. Tell the user to install it and to run `fleetwork-client doctor`."

// New handles POST /mcp behind the machine authentication.
func New(svc *fleet.Service) http.Handler {
	server := mcp.NewServer(
		&mcp.Implementation{Name: "fleetwork", Version: buildinfo.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}},
	)
	server.AddTool(tool("plan_set", setDescription, setSchema), planTool(svc.SetPlan))
	server.AddTool(tool("plan_update", updateDescription, updateSchema), planTool(svc.UpdatePlan))

	return mcp.NewStreamableHTTPHandler(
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
}

func tool(name, description, schema string) *mcp.Tool {
	no := false

	return &mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: json.RawMessage(schema),
		// Claude Code then offers the tool without a tool search step.
		Meta:        mcp.Meta{"anthropic/alwaysLoad": true},
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
	}
}

// stamp is what the hook adds to the arguments.
type stamp struct {
	Session string `json:"_fw_session"`
	Agent   string `json:"_fw_agent"`
	Harness string `json:"_fw_harness"`
}

func planTool[In any](apply func(context.Context, int64, fleet.Identity, In) (string, error)) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		machineID, ok := httpapi.MachineFrom(ctx)
		if !ok {
			return refusal("a valid machine key is required"), nil
		}
		var who stamp
		var in In
		if err := parse(req.Params.Arguments, &who); err != nil {
			return refusal(err.Error()), nil
		}
		if who.Session == "" || who.Harness == "" {
			return refusal(notActive), nil
		}
		if err := parse(req.Params.Arguments, &in); err != nil {
			return refusal(err.Error()), nil
		}
		text, err := apply(ctx, machineID, fleet.Identity{Harness: who.Harness, SessionID: who.Session, AgentID: who.Agent}, in)
		var forAgent domain.InputError
		switch {
		case errors.As(err, &forAgent):
			return refusal(forAgent.Error()), nil
		case err != nil:
			slog.ErrorContext(ctx, "plan tool", "tool", req.Params.Name, "machine", machineID, "error", err)

			return refusal("Fleetwork could not save the plan."), nil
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
		return errors.New("the arguments don't match the tool's input schema")
	}

	return nil
}

func refusal(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
