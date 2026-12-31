package realtimewire

import (
	"reflect"
	"testing"

	"cymonkey/src/console/internal/contracttest"
)

// The realtime client sends no contract operation, so only Event is held.
func TestContract(t *testing.T) {
	contracttest.Check(t, "testdata/v1", map[string]contracttest.Type{
		"Event":      reflect.TypeFor[Event](),
		"ToolCall":   reflect.TypeFor[ToolCall](),
		"TokenUsage": reflect.TypeFor[TokenUsage](),
	})
}
