package devices

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"cymonkey/src/board/extguest"
	"jangolova/devicekit"
	"jangolova/devicekit/device"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

const (
	pointerLeaseMS = 60_000
	// A lease cannot be renewed, so a hold starts on one with time left.
	pointerLeaseMargin = 30 * time.Second
	// An idle hold ends here even though its lease would allow more.
	pointerHoldIdle = 5 * time.Second
	pointerTimeout  = 3 * time.Second
	pointerStart    = 10 * time.Second // verifies, copies and starts the package
	// Board scrolls by lines. Ext's macOS package scrolls by pixels.
	pointerLinePixels = 10
)

var pointerContract = plugin.ContractRef{Name: "system.pointer", Version: "v1"}

// PointerOptions selects an installed package that serves system.pointer/v1 and
// the one display the host approved.
type PointerOptions struct {
	ID, Name, Package, Display string

	open guestOpener
}

// NativePointer binds pointer operations to one approved display. A single
// session owns this provider at a time. The guest releases held buttons when
// its session or process ends, and when its lease expires.
func NativePointer(o PointerOptions) (*device.Provider, error) {
	if o.ID == "" || o.Package == "" || o.Display == "" {
		return nil, errors.New("pointer needs an ID, an installed Ext pointer package and an approved display")
	}
	if o.open == nil {
		selection := extguest.Selection{Package: o.Package, Contract: pointerContract, Protocol: "system.pointer/v1"}
		if err := checkInstalled(selection); err != nil {
			return nil, err
		}
		o.open = openInstalled(selection)
	}
	var owner sync.Mutex
	caps := []devicekit.CapabilityDescriptor{}
	for _, cap := range []devicekit.Capability{devicekit.PointerMove, devicekit.PointerClick, devicekit.PointerScroll, devicekit.PointerDown, devicekit.PointerUp, devicekit.PointerRelease} {
		if cap == devicekit.PointerRelease {
			caps = append(caps, device.Descriptor(cap, device.EmptySchema, false))
			continue
		}
		caps = append(caps, device.Descriptor(cap, `{"type":"object","properties":{"x":{"type":"number","minimum":0,"maximum":1},"y":{"type":"number","minimum":0,"maximum":1},"button":{"enum":["left","right","middle"]},"deltaX":{"type":"integer","minimum":-100,"maximum":100},"deltaY":{"type":"integer","minimum":-100,"maximum":100}},"required":["x","y"],"additionalProperties":false}`, false))
	}
	return &device.Provider{ProviderID: o.ID, Device: devicekit.Device{ID: "pointer", Kind: "pointer", Name: o.Name, Capabilities: caps}, Bind: func(life context.Context, grant devicekit.Grant) (device.Binding, error) {
		allowed := map[devicekit.Capability]bool{}
		for _, cap := range grant.Capabilities {
			allowed[cap] = true
		}
		if allowed[devicekit.PointerDown] && (!allowed[devicekit.PointerUp] || !allowed[devicekit.PointerRelease] || !allowed[devicekit.PointerMove]) {
			return device.Binding{}, errors.New("held input requires pointer.move, pointer.up and pointer.release grants")
		}
		if !owner.TryLock() {
			return device.Binding{}, errors.New("pointer already owned by another session")
		}
		var mu sync.Mutex
		pointer := &pointerSession{open: o.open, display: o.Display, operations: pointerOperations(allowed)}
		closed := false
		closeSession := func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			if closed {
				return nil
			}
			closed = true
			defer owner.Unlock()
			return pointer.end()
		}
		// Nothing else ends a hold whose controller went quiet.
		pointer.idle = time.AfterFunc(time.Hour, func() {
			mu.Lock()
			defer mu.Unlock()
			if pointer.held != "" && time.Since(pointer.used) >= pointerHoldIdle {
				_ = pointer.end()
			}
		})
		pointer.idle.Stop()

		ops := map[devicekit.Capability]device.Operation{}
		for _, cap := range []devicekit.Capability{devicekit.PointerMove, devicekit.PointerClick, devicekit.PointerScroll, devicekit.PointerDown, devicekit.PointerUp, devicekit.PointerRelease} {
			ops[cap] = device.Operation{Invoke: func(ctx context.Context, a devicekit.Action) (result devicekit.Result, invokeErr error) {
				mu.Lock()
				defer mu.Unlock()
				defer func() {
					if invokeErr != nil {
						invokeErr = errors.Join(invokeErr, pointer.end())
					}
				}()
				if closed || life.Err() != nil {
					return devicekit.Result{}, devicekit.ErrClosed
				}
				if cap == devicekit.PointerRelease {
					if err := device.Empty(a.Input); err != nil {
						return devicekit.Result{}, err
					}
					if err := pointer.release(ctx); err != nil {
						return devicekit.Result{}, err
					}
					return device.Result(map[string]bool{"submitted": true})
				}
				var in struct {
					X      *float64 `json:"x"`
					Y      *float64 `json:"y"`
					Button string   `json:"button,omitempty"`
					DeltaX int      `json:"deltaX,omitempty"`
					DeltaY int      `json:"deltaY,omitempty"`
				}
				if err := device.Decode(a.Input, &in); err != nil {
					return devicekit.Result{}, err
				}
				if in.X == nil || in.Y == nil || math.IsNaN(*in.X) || math.IsNaN(*in.Y) || *in.X < 0 || *in.X > 1 || *in.Y < 0 || *in.Y > 1 || in.DeltaX < -100 || in.DeltaX > 100 || in.DeltaY < -100 || in.DeltaY > 100 {
					return devicekit.Result{}, errors.New("invalid pointer coordinates or delta")
				}
				switch cap {
				case devicekit.PointerClick, devicekit.PointerDown, devicekit.PointerUp:
					if in.Button != "left" && in.Button != "right" && in.Button != "middle" {
						return devicekit.Result{}, errors.New("explicit pointer button required")
					}
					if in.DeltaX != 0 || in.DeltaY != 0 {
						return devicekit.Result{}, errors.New("click cannot scroll")
					}
				case devicekit.PointerMove:
					if in.Button != "" || in.DeltaX != 0 || in.DeltaY != 0 {
						return devicekit.Result{}, errors.New("move cannot click or scroll")
					}
				case devicekit.PointerScroll:
					if in.Button != "" {
						return devicekit.Result{}, errors.New("scroll cannot click")
					}
				}
				if err := pointer.act(ctx, cap, *in.X, *in.Y, in.Button, in.DeltaX, in.DeltaY); err != nil {
					return devicekit.Result{}, err
				}
				return device.Result(map[string]bool{"submitted": true})
			}}
		}
		context.AfterFunc(life, func() { _ = closeSession(context.Background()) })
		return device.Binding{Operations: ops, Close: closeSession}, nil
	}}, nil
}

// pointerOperations asks the guest for no more than the grant needs.
func pointerOperations(allowed map[devicekit.Capability]bool) []string {
	var operations []string
	if allowed[devicekit.PointerMove] {
		operations = append(operations, "move")
	}
	if allowed[devicekit.PointerDown] || allowed[devicekit.PointerClick] {
		operations = append(operations, "down", "up")
	}
	if allowed[devicekit.PointerScroll] {
		operations = append(operations, "scroll")
	}
	return operations
}

type pointerDisplay struct {
	ID              string `json:"id"`
	X               int    `json:"x"`
	Y               int    `json:"y"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	CoordinateSpace string `json:"coordinateSpace"`
}

// pointerSession keeps one guest and its current lease. Its owner serializes
// every call.
type pointerSession struct {
	open       guestOpener
	display    string
	operations []string
	guest      extGuest
	handle     string
	bounds     pointerDisplay
	scrollUnit string
	expires    time.Time
	held       string
	used       time.Time
	idle       *time.Timer
}

func (p *pointerSession) act(ctx context.Context, cap devicekit.Capability, x, y float64, button string, deltaX, deltaY int) error {
	switch {
	case cap == devicekit.PointerUp && p.held == "":
		return nil
	case cap == devicekit.PointerUp && p.held != button,
		p.held != "" && cap != devicekit.PointerUp && cap != devicekit.PointerMove:
		return errors.New("another pointer button is held")
	}
	if err := p.lease(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pointerTimeout)
	defer cancel()
	point := map[string]int{
		"x": int(math.Round(x * float64(p.bounds.Width-1))),
		"y": int(math.Round(y * float64(p.bounds.Height-1))),
	}
	call := func(operation string, more map[string]any) error {
		input := map[string]any{"handle": p.handle, "point": point}
		for name, value := range more {
			input[name] = value
		}
		return p.guest.Call(ctx, "session."+operation, input, nil)
	}
	p.used = time.Now()
	switch cap {
	case devicekit.PointerMove:
		if err := call("move", nil); err != nil {
			return err
		}
	case devicekit.PointerClick:
		if err := call("down", map[string]any{"button": button}); err != nil {
			return err
		}
		return call("up", map[string]any{"button": button})
	case devicekit.PointerDown:
		p.held = button // Set before input, so a partial failure is cleaned up too.
		if err := call("down", map[string]any{"button": button}); err != nil {
			return err
		}
	case devicekit.PointerUp:
		if err := call("up", map[string]any{"button": button}); err != nil {
			return err
		}
		p.held = ""
	case devicekit.PointerScroll:
		if p.scrollUnit == "pixel" {
			deltaX, deltaY = deltaX*pointerLinePixels, deltaY*pointerLinePixels
		}
		return call("scroll", map[string]any{"deltaX": deltaX, "deltaY": deltaY})
	default:
		return devicekit.ErrNotGranted
	}
	if p.held == "" {
		p.idle.Stop()
	} else {
		p.idle.Reset(pointerHoldIdle)
	}
	return nil
}

// lease makes sure a session is open. One that holds a button is never
// replaced: the guest releases it at the end of its lease.
func (p *pointerSession) lease(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pointerStart)
	defer cancel()
	if p.guest != nil && ended(p.guest) {
		if err := p.end(); err != nil {
			return err
		}
	}
	if p.held != "" || p.handle != "" && time.Until(p.expires) > pointerLeaseMargin {
		return nil
	}
	if p.guest == nil {
		guest, err := p.open(ctx, extguest.Launch{
			// The guest grants this display only, whatever a request asks for.
			Environment: []string{"EXT_POINTER_DISPLAY_ID=" + p.display},
			Timeout:     pointerTimeout,
			AfterRevoke: []string{"session.close", "session.up"},
		})
		if err != nil {
			return err
		}
		p.guest = guest
	}
	if p.handle != "" {
		handle := p.handle
		p.handle = ""
		if err := p.guest.Call(ctx, "session.close", map[string]string{"handle": handle}, nil); err != nil {
			return err
		}
	}
	var native struct {
		Displays   []pointerDisplay `json:"displays"`
		ScrollUnit string           `json:"scrollUnit"`
	}
	if err := p.guest.Call(ctx, "displays", struct{}{}, &native); err != nil {
		return err
	}
	index := slices.IndexFunc(native.Displays, func(d pointerDisplay) bool { return d.ID == p.display })
	if index < 0 {
		var ids []string
		for _, display := range native.Displays {
			ids = append(ids, display.ID)
		}
		return fmt.Errorf("the approved display is not connected; connected displays: %q", ids)
	}
	p.bounds, p.scrollUnit = native.Displays[index], native.ScrollUnit
	started := time.Now()
	var session struct {
		Handle string `json:"handle"`
	}
	if err := p.guest.Call(ctx, "session.open", map[string]any{
		"display": p.bounds, "operations": p.operations, "leaseMilliseconds": pointerLeaseMS,
	}, &session); err != nil {
		return err
	}
	if session.Handle == "" {
		return errors.New("pointer package returned no session")
	}
	p.handle, p.expires = session.Handle, started.Add(pointerLeaseMS*time.Millisecond)
	return nil
}

// release lets go of a held button and keeps the guest for the next action.
func (p *pointerSession) release(ctx context.Context) error {
	if p.held == "" {
		return nil
	}
	p.idle.Stop()
	if ended(p.guest) {
		return p.end()
	}
	ctx, cancel := context.WithTimeout(ctx, pointerTimeout)
	defer cancel()
	handle := p.handle
	p.held, p.handle = "", ""
	return p.guest.Call(ctx, "session.close", map[string]string{"handle": handle}, nil)
}

// end closes the guest, which releases whatever it still holds.
func (p *pointerSession) end() error {
	if p.idle != nil {
		p.idle.Stop()
	}
	guest := p.guest
	p.guest, p.handle, p.held = nil, "", ""
	if guest == nil {
		return nil
	}
	return closeGuest(guest)
}
