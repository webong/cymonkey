package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type fixtureRepresentation struct {
	Format string  `json:"format"`
	Text   *string `json:"text"`
	Zeros  int     `json:"zeros"`
}

type fixtureItem struct {
	Representations []fixtureRepresentation `json:"representations"`
	Times           int                     `json:"times"`
}

type fixtureCases struct {
	Policy []struct {
		Name     string   `json:"name"`
		MaxBytes int64    `json:"maxBytes"`
		Formats  []string `json:"formats"`
		Code     *string  `json:"code"`
	} `json:"policy"`
	Items []struct {
		Name     string        `json:"name"`
		MaxBytes int64         `json:"maxBytes"`
		Formats  []string      `json:"formats"`
		Items    []fixtureItem `json:"items"`
		Code     *string       `json:"code"`
	} `json:"items"`
}

func (i fixtureItem) build() []Item {
	times := i.Times
	if times == 0 {
		times = 1
	}
	var items []Item
	for n := 0; n < times; n++ {
		var item Item
		item.Representations = []Representation{}
		for _, r := range i.Representations {
			data := make([]byte, r.Zeros)
			if r.Text != nil {
				data = []byte(*r.Text)
			}
			item.Representations = append(item.Representations, Representation{Format: r.Format, Data: data})
		}
		items = append(items, item)
	}
	return items
}

func expect(t *testing.T, want *string, err error) {
	t.Helper()
	if want == nil {
		if err != nil {
			t.Fatalf("rejected: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("accepted, want %s", *want)
	}
	if got := Code(err); got != *want {
		t.Fatalf("code %q (%v), want %s", got, err, *want)
	}
}

// testdata has ext's own cases; see its README.
func TestFixtures(t *testing.T) {
	var cases fixtureCases
	data, err := os.ReadFile(filepath.Join("testdata", "v1", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Policy) == 0 || len(cases.Items) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases.Policy {
		t.Run("policy/"+c.Name, func(t *testing.T) {
			expect(t, c.Code, ValidatePolicy(Policy{MaxBytes: c.MaxBytes, AllowedFormats: c.Formats}))
		})
	}
	for _, c := range cases.Items {
		t.Run("items/"+c.Name, func(t *testing.T) {
			var items []Item
			for _, i := range c.Items {
				items = append(items, i.build()...)
			}
			expect(t, c.Code, ValidateItems(items, c.MaxBytes, c.Formats))
		})
	}
}

func TestCodeIsEmptyForOtherErrors(t *testing.T) {
	if got := Code(errors.New("native failure")); got != "" {
		t.Fatalf("code %q", got)
	}
}

type memoryBackend struct{ snapshot Snapshot }

func (b *memoryBackend) Read(context.Context, int64, []string) (Snapshot, error) {
	return b.snapshot, nil
}

func (b *memoryBackend) Write(_ context.Context, request WriteRequest, _ int64, _ []string) (Receipt, error) {
	if request.ExpectedGeneration != b.snapshot.Generation {
		return Receipt{}, ErrChanged
	}
	b.snapshot = Snapshot{Generation: request.ExpectedGeneration + ":next", Items: request.Items}
	return Receipt{Generation: b.snapshot.Generation, Dispatch: "dispatched"}, nil
}

func TestReadWriteAndClear(t *testing.T) {
	text := func(s string) []Item {
		return []Item{{Representations: []Representation{{Format: "text/plain", Data: []byte(s)}}}}
	}
	backend := &memoryBackend{snapshot: Snapshot{Generation: "g1", Items: text("one")}}
	board, err := New(backend, Policy{MaxBytes: 8, AllowedFormats: []string{"text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := board.Read(t.Context())
	if err != nil || snapshot.Generation != "g1" {
		t.Fatalf("read: %+v %v", snapshot, err)
	}
	if _, err := board.Write(t.Context(), WriteRequest{ExpectedGeneration: "g1", Items: text("much too long")}); !errors.Is(err, ErrLimit) {
		t.Fatalf("a write over the ceiling: %v", err)
	}
	if _, err := board.Write(t.Context(), WriteRequest{Items: text("two")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a write without a generation: %v", err)
	}
	receipt, err := board.Write(t.Context(), WriteRequest{ExpectedGeneration: "g1", Items: text("two")})
	if err != nil || receipt.Generation != "g1:next" {
		t.Fatalf("write: %+v %v", receipt, err)
	}
	if _, err := board.Clear(t.Context(), "g1"); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale clear: %v", err)
	}
	if _, err := board.Clear(t.Context(), receipt.Generation); err != nil || !reflect.DeepEqual(backend.snapshot.Items, []Item{}) {
		t.Fatalf("clear: %v, left %+v", err, backend.snapshot.Items)
	}
	backend.snapshot.Items = text("much too long")
	if _, err := board.Read(t.Context()); !errors.Is(err, ErrLimit) {
		t.Fatalf("a native snapshot over the ceiling: %v", err)
	}
}
