package clipboard

import (
	"context"
	"errors"
	"fmt"
)

const (
	MaxPolicyBytes = 16 << 20
	MaxItems       = 64
	MaxFormats     = 32
)

var (
	ErrChanged = errors.New("clipboard generation changed")
	ErrDenied  = errors.New("clipboard operation denied")
	ErrInvalid = errors.New("invalid clipboard value")
	ErrLimit   = errors.New("clipboard limit exceeded")
)

// Policy bounds a clipboard. Board grants decide which capabilities a session may call, so it
// says nothing of reading or writing.
type Policy struct {
	MaxBytes       int64    `json:"maxBytes"`
	AllowedFormats []string `json:"allowedFormats"`
}

type Representation struct {
	Format string `json:"format"`
	Data   []byte `json:"data"`
}

type Item struct {
	Representations []Representation `json:"representations"`
}

// Snapshot is a finite copy. Generation is opaque and is only meaningful to
// the backend instance that produced it.
type Snapshot struct {
	Generation string `json:"generation"`
	Items      []Item `json:"items"`
}

type WriteRequest struct {
	ExpectedGeneration string `json:"expectedGeneration"`
	Items              []Item `json:"items"`
}

// Receipt distinguishes a dispatched native mutation from later verification.
type Receipt struct {
	Generation string `json:"generation"`
	Dispatch   string `json:"dispatch"`
}

// Backend must serialize operations and compare ExpectedGeneration directly
// before changing the native clipboard, with ErrChanged when it moved on. Native
// APIs may still lack atomicity against other processes. Restoration is another
// explicit write.
type Backend interface {
	Read(context.Context, int64, []string) (Snapshot, error)
	Write(context.Context, WriteRequest, int64, []string) (Receipt, error)
}

type Clipboard struct {
	backend Backend
	policy  Policy
}

func New(backend Backend, policy Policy) (*Clipboard, error) {
	if backend == nil {
		return nil, fmt.Errorf("%w: backend is required", ErrInvalid)
	}
	if err := ValidatePolicy(policy); err != nil {
		return nil, err
	}
	policy.AllowedFormats = append([]string(nil), policy.AllowedFormats...)
	return &Clipboard{backend: backend, policy: policy}, nil
}

func ValidatePolicy(policy Policy) error {
	if policy.MaxBytes <= 0 || policy.MaxBytes > MaxPolicyBytes || len(policy.AllowedFormats) == 0 || len(policy.AllowedFormats) > MaxFormats {
		return fmt.Errorf("%w: clipboard needs a byte ceiling and 1-%d formats", ErrInvalid, MaxFormats)
	}
	seen := map[string]bool{}
	for _, format := range policy.AllowedFormats {
		if format == "" || len(format) > 256 || seen[format] {
			return fmt.Errorf("%w: invalid or repeated clipboard format", ErrInvalid)
		}
		seen[format] = true
	}
	return nil
}

func ValidateSnapshot(snapshot Snapshot, maxBytes int64, formats []string) error {
	if snapshot.Generation == "" {
		return fmt.Errorf("%w: generation is required", ErrInvalid)
	}
	return ValidateItems(snapshot.Items, maxBytes, formats)
}

func ValidateItems(items []Item, maxBytes int64, formats []string) error {
	if maxBytes <= 0 || maxBytes > MaxPolicyBytes {
		return fmt.Errorf("%w: byte ceiling", ErrInvalid)
	}
	if len(items) > MaxItems {
		return ErrLimit
	}
	allowed := make(map[string]bool, len(formats))
	for _, format := range formats {
		allowed[format] = true
	}
	var size int64
	for _, item := range items {
		if len(item.Representations) == 0 || len(item.Representations) > MaxFormats {
			return fmt.Errorf("%w: item representations", ErrInvalid)
		}
		seen := map[string]bool{}
		for _, representation := range item.Representations {
			if !allowed[representation.Format] || seen[representation.Format] {
				return fmt.Errorf("%w: format is not allowed or is repeated", ErrDenied)
			}
			seen[representation.Format] = true
			size += int64(len(representation.Data))
			if size > maxBytes {
				return ErrLimit
			}
		}
	}
	return nil
}

// Code is ext's stable code of err: invalid, denied, too_large or changed. It is empty for an
// error this package does not define.
func Code(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "invalid"
	case errors.Is(err, ErrDenied):
		return "denied"
	case errors.Is(err, ErrLimit):
		return "too_large"
	case errors.Is(err, ErrChanged):
		return "changed"
	}
	return ""
}

func (c *Clipboard) Read(ctx context.Context) (Snapshot, error) {
	snapshot, err := c.backend.Read(ctx, c.policy.MaxBytes, c.policy.AllowedFormats)
	if err != nil {
		return Snapshot{}, err
	}
	if err := ValidateSnapshot(snapshot, c.policy.MaxBytes, c.policy.AllowedFormats); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func (c *Clipboard) Write(ctx context.Context, request WriteRequest) (Receipt, error) {
	if request.ExpectedGeneration == "" {
		return Receipt{}, fmt.Errorf("%w: expected generation is required", ErrInvalid)
	}
	if err := ValidateItems(request.Items, c.policy.MaxBytes, c.policy.AllowedFormats); err != nil {
		return Receipt{}, err
	}
	receipt, err := c.backend.Write(ctx, request, c.policy.MaxBytes, c.policy.AllowedFormats)
	if err != nil {
		return Receipt{}, err
	}
	if receipt.Generation == "" || receipt.Dispatch != "dispatched" {
		return Receipt{}, fmt.Errorf("%w: native mutation returned an unknown dispatch", ErrInvalid)
	}
	return receipt, nil
}

func (c *Clipboard) Clear(ctx context.Context, expectedGeneration string) (Receipt, error) {
	return c.Write(ctx, WriteRequest{ExpectedGeneration: expectedGeneration, Items: []Item{}})
}
