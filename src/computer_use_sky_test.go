package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSkyPermissionResponse(t *testing.T) {
	for _, test := range []struct {
		name, server, fields string
		allow, prompt        bool
		action               string
	}{
		{"allow", "computer-use", "{}", true, true, "accept"},
		{"decline", "computer-use", "{}", false, true, "decline"},
		{"once", "computer-use", `{"scope":{"type":"string","oneOf":[{"const":"once"},{"const":"always"}],"default":"always"}}`, true, true, "accept"},
		{"unrelated server", "other", "{}", true, false, "decline"},
		{"unsupported field", "computer-use", `{"password":{"type":"string"}}`, true, false, "decline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			form := skyForm{ThreadID: "thread", Server: test.server, Mode: "form", Message: "Allow Firefox?"}
			form.Schema.Type = "object"
			if err := json.Unmarshal([]byte(test.fields), &form.Schema.Properties); err != nil {
				t.Fatal(err)
			}
			called := false
			got, err := skyDecision(t.Context(), "thread", form, func(_ context.Context, message string) (bool, error) {
				called = true
				if message != form.Message {
					t.Fatalf("wrong message %q", message)
				}
				return test.allow, nil
			})
			if called != test.prompt || got["action"] != test.action || (err != nil) == test.prompt {
				t.Fatalf("called=%t reply=%v err=%v", called, got, err)
			}
			if test.name == "once" && got["content"].(map[string]any)["scope"] != "once" {
				t.Fatal(got)
			}
		})
	}
}
