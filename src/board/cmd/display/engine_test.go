package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"jangolova/displaykit/sdk"
)

type failingViewer struct {
	sdk.EngineInstance
	err error
}

func TestDisplayWireErrorLeavesMalformedFailuresForTheTransport(t *testing.T) {
	for _, remote := range []*sdk.RemoteError{
		{Code: "invalid code", Message: "runtime error"},
		{Code: "unsupported", Message: strings.Repeat("a", 4097)},
	} {
		if got := displayWireError(remote); got != remote {
			t.Fatalf("displayWireError changed a malformed SDK error of code %q", remote.Code)
		}
	}
	var remote *sdk.RemoteError
	if got := displayWireError(remote); got == nil || got.Error() != "display operation failed" {
		t.Fatalf("displayWireError returned %v for a nil SDK error", got)
	}
}

func (v failingViewer) Call(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	return nil, v.err
}

func TestDisplaySessionPreservesFailureCodesOnTheExtWire(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		code string
	}{
		{"stale capture", fmt.Errorf("viewer: %w", &sdk.RemoteError{Code: "stale_reference", Message: "capture expired"}), "stale_reference"},
		{"revoked approval", fmt.Errorf("adapter: %w", plugin.ErrDenied), "denied"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &session{instance: failingViewer{err: test.err}}
			_, err := s.Call(context.Background(), "act", nil)
			var remote *plugin.RemoteError
			if !errors.As(err, &remote) || remote.Code != test.code {
				t.Fatalf("display failed with %v, want Ext wire code %q", err, test.code)
			}
		})
	}
}
