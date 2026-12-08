package devices

import (
	"context"
	"errors"
	"sync"
	"time"

	"jangolova/devicekit"
	"jangolova/devicekit/device"
)

// HapticSimulator exposes one session-owned actuator. Each nonzero sample
// expires even if the media tab or transport disappears before sending stop.
func HapticSimulator(id, name string, maxIntensity float64) (*device.Provider, error) {
	if id == "" || !(maxIntensity > 0 && maxIntensity <= 1) {
		return nil, errors.New("haptic simulator requires an ID and maxIntensity in (0,1]")
	}
	const schema = `{"type":"object","properties":{"intensity":{"type":"number","minimum":0,"maximum":1},"durationMs":{"type":"integer","minimum":1,"maximum":250}},"required":["intensity","durationMs"],"additionalProperties":false}`
	return &device.Provider{ProviderID: id, Device: devicekit.Device{ID: "simulator", Kind: "haptic-simulator", Name: name, Capabilities: []devicekit.CapabilityDescriptor{
		device.Descriptor(devicekit.HapticPulse, schema, false), device.Descriptor(devicekit.HapticStatus, device.EmptySchema, false),
	}}, Bind: func(life context.Context, _ devicekit.Grant) (device.Binding, error) {
		var mu sync.Mutex
		var level float64
		var until time.Time
		status := func() (devicekit.Result, error) {
			if !time.Now().Before(until) {
				level = 0
			}
			return device.Result(map[string]any{"intensity": level, "simulated": true})
		}
		return device.Binding{Operations: map[devicekit.Capability]device.Operation{
			devicekit.HapticPulse: {Invoke: func(ctx context.Context, a devicekit.Action) (devicekit.Result, error) {
				var in struct {
					Intensity  *float64 `json:"intensity"`
					DurationMS int      `json:"durationMs"`
				}
				if err := device.Decode(a.Input, &in); err != nil {
					return devicekit.Result{}, err
				}
				if in.Intensity == nil || *in.Intensity < 0 || *in.Intensity > maxIntensity || in.DurationMS < 1 || in.DurationMS > 250 {
					return devicekit.Result{}, errors.New("haptic sample exceeds configured intensity or duration")
				}
				mu.Lock()
				defer mu.Unlock()
				if err := life.Err(); err != nil {
					return devicekit.Result{}, err
				}
				if err := ctx.Err(); err != nil {
					return devicekit.Result{}, err
				}
				level = *in.Intensity
				until = time.Now().Add(time.Duration(in.DurationMS) * time.Millisecond)
				return status()
			}},
			devicekit.HapticStatus: {Invoke: func(_ context.Context, a devicekit.Action) (devicekit.Result, error) {
				if err := device.Empty(a.Input); err != nil {
					return devicekit.Result{}, err
				}
				mu.Lock()
				defer mu.Unlock()
				return status()
			}},
		}, Close: func(context.Context) error { mu.Lock(); defer mu.Unlock(); level = 0; until = time.Time{}; return nil }}, nil
	}}, nil
}
