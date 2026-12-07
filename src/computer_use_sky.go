package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Only Sky's form elicitation is routed to the desktop. The app server still
// owns the turn, correlates the response, and enforces the read-only sandbox.
type skyForm struct {
	ThreadID string `json:"threadId"`
	Server   string `json:"serverName"`
	Mode     string `json:"mode"`
	Message  string `json:"message"`
	Schema   struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	} `json:"requestedSchema"`
}

func skyApprovalDialog(ctx context.Context, message string) (bool, error) {
	// The untrusted prompt is an argv value, never AppleScript source.
	const script = `on run argv
set answer to display dialog (item 1 of argv) with title "Cymonkey · Codex Computer Use" buttons {"Decline", "Allow"} default button "Decline" cancel button "Decline" with icon caution
return button returned of answer
end run`
	text, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", message).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && strings.Contains(string(exit.Stderr), "(-128)") {
			return false, nil
		}
		return false, fmt.Errorf("show Sky permission dialog: %w", err)
	}
	return strings.TrimSpace(string(text)) == "Allow", nil
}

func skyDecision(ctx context.Context, thread string, form skyForm, ask func(context.Context, string) (bool, error)) (map[string]any, error) {
	reply := map[string]any{"action": "decline", "content": nil, "_meta": nil}
	if thread == "" || form.ThreadID != thread || form.Server != "computer-use" || form.Mode != "form" || form.Schema.Type != "object" || strings.TrimSpace(form.Message) == "" {
		return reply, errors.New("unsupported Sky permission form")
	}
	// Some Sky versions ask whether to remember an approval. Select only
	// the advertised one-time scope, and never inherit a persistent default.
	content := map[string]any{}
	for name, raw := range form.Schema.Properties {
		var field struct {
			Type    string
			Enum    []string
			Options []struct {
				Value string `json:"const"`
			} `json:"oneOf"`
		}
		if err := json.Unmarshal(raw, &field); err != nil {
			return reply, err
		}
		switch {
		case field.Type == "boolean" && name == "alwaysAllow":
			content[name] = false
		case field.Type == "string" && (name == "scope" || name == "decision" || name == "duration"):
			for _, option := range field.Options {
				field.Enum = append(field.Enum, option.Value)
			}
			if !slices.Contains(field.Enum, "once") {
				return reply, errors.New("Sky form has no one-time approval option")
			}
			content[name] = "once"
		default:
			return reply, fmt.Errorf("unsupported Sky approval field %q", name)
		}
	}
	for _, name := range form.Schema.Required {
		if _, ok := content[name]; !ok {
			return reply, errors.New("Sky form has an unknown required field")
		}
	}
	allowed, err := ask(ctx, form.Message)
	if err == nil && allowed {
		reply["action"] = "accept"
		reply["content"] = content
	}
	return reply, err
}

func runSkyTurn(ctx context.Context, cmd *exec.Cmd, prompt string, schema json.RawMessage, ask func(context.Context, string) (bool, error)) (string, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { in.Close(); cmd.Process.Kill(); cmd.Wait() }()
	write := json.NewEncoder(in)
	request := func(id int, method string, params any) error {
		return write.Encode(map[string]any{"id": id, "method": method, "params": params})
	}
	err = request(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "cymonkey", "title": "Cymonkey", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}})
	if err != nil {
		return "", err
	}
	var thread, turn, final string
	lines := bufio.NewScanner(output)
	lines.Buffer(make([]byte, 65536), 32<<20)
	for lines.Scan() {
		var frame struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := json.Unmarshal(lines.Bytes(), &frame); err != nil {
			return "", err
		}
		switch {
		case frame.Method == "":
			if frame.Error != nil {
				return "", fmt.Errorf("Codex app server: %s", frame.Error.Message)
			}
			switch string(frame.ID) {
			case "1":
				err = write.Encode(map[string]string{"method": "initialized"})
				if err == nil {
					err = request(2, "thread/start", map[string]any{"cwd": cmd.Dir, "ephemeral": true, "approvalPolicy": "on-request", "approvalsReviewer": "user", "sandbox": "read-only"})
				}
			case "2":
				var result struct{ Thread struct{ ID string } }
				if err = json.Unmarshal(frame.Result, &result); err == nil {
					thread = result.Thread.ID
					if thread == "" {
						return "", errors.New("missing Sky thread ID")
					}
					err = request(3, "turn/start", map[string]any{"threadId": thread, "input": []map[string]any{{"type": "text", "text": prompt, "text_elements": []any{}}}, "outputSchema": schema})
				}
			case "3":
				var result struct{ Turn struct{ ID string } }
				if err = json.Unmarshal(frame.Result, &result); err == nil {
					turn = result.Turn.ID
				}
			}
		case frame.Method == "mcpServer/elicitation/request" && len(frame.ID) > 0:
			var form skyForm
			if err = json.Unmarshal(frame.Params, &form); err != nil {
				return "", err
			}
			fmt.Fprintln(os.Stderr, "Cymonkey received a Sky permission request")
			decision, promptErr := skyDecision(ctx, thread, form, ask)
			err = write.Encode(map[string]any{"id": frame.ID, "result": decision})
			if promptErr != nil {
				return "", fmt.Errorf("Sky permission request: %w", promptErr)
			}
		case len(frame.ID) > 0:
			err = write.Encode(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "Unsupported client request"}})
		case frame.Method == "item/completed":
			var event struct {
				ThreadID, TurnID string
				Item             struct{ Type, Text, Server, Tool, Status string }
			}
			if err = json.Unmarshal(frame.Params, &event); err != nil {
				return "", err
			}
			if event.ThreadID != thread || event.TurnID != turn {
				continue
			}
			switch event.Item.Type {
			case "agentMessage":
				final = event.Item.Text
			case "mcpToolCall":
				if event.Item.Server == "computer-use" {
					fmt.Fprintf(os.Stderr, "Sky %s: %s\n", event.Item.Tool, event.Item.Status)
				}
			}
		case frame.Method == "turn/completed":
			var event struct {
				ThreadID string
				Turn     struct {
					ID, Status string
					Error      *struct{ Message string }
				}
			}
			if err = json.Unmarshal(frame.Params, &event); err != nil {
				return "", err
			}
			if event.ThreadID != thread || event.Turn.ID != turn {
				continue
			}
			if event.Turn.Error != nil {
				return "", errors.New(event.Turn.Error.Message)
			}
			if event.Turn.Status != "completed" || final == "" {
				return "", fmt.Errorf("Sky turn %s without a final answer", event.Turn.Status)
			}
			return final, nil
		}
		if err != nil {
			return "", err
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err := lines.Err(); err != nil {
		return "", err
	}
	return "", errors.New("Codex app server disconnected before completing the Sky turn")
}
