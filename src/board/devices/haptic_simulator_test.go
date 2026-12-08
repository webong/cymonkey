package devices

import (
	"context"
	"encoding/json"
	"jangolova/devicekit"
	"testing"
	"time"
)

func TestHapticSimulatorLimitAndExpiry(t *testing.T) {
	ctx := context.Background()
	provider, err := HapticSimulator("demo", "demo", 0.25)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := devicekit.NewRegistry(provider)
	if err != nil {
		t.Fatal(err)
	}
	c, err := registry.Open(ctx, devicekit.OpenRequest{ProviderID: "demo", DeviceID: "simulator", Grant: devicekit.Grant{Capabilities: []devicekit.Capability{devicekit.HapticPulse, devicekit.HapticStatus}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	pulse := func(raw string) error {
		_, err := c.Invoke(ctx, devicekit.Action{Capability: devicekit.HapticPulse, Input: json.RawMessage(raw)})
		return err
	}
	for _, input := range []string{`{"intensity":0.26,"durationMs":10}`, `{"intensity":0.2,"durationMs":251}`, `{"durationMs":3}`} {
		if pulse(input) == nil {
			t.Fatal("accepted", input)
		}
	}
	if err := pulse(`{"intensity":0.25,"durationMs":2}`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Millisecond)
	r, err := c.Invoke(ctx, devicekit.Action{Capability: devicekit.HapticStatus})
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Intensity float64
		Simulated bool
	}
	if err := json.Unmarshal(r.Output, &state); err != nil || state.Intensity != 0 || !state.Simulated {
		t.Fatal(r, err)
	}
}
