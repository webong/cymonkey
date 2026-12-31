// Package contracttest holds Go types to an ext contract's schema and cases.
// Only tests import it.
package contracttest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/webong/ext/pkg/ext-go/engine/plugin/validate/jsonschema"
)

// Type is the Go type of a definition. Its Validate method, if it has one,
// must refuse every invalid case.
type Type = reflect.Type

// Check holds types, by definition name, to the contract copied to dir. The
// types have the schema's fields, accept its valid cases, encode them as the
// schema allows, and refuse the invalid ones.
func Check(t *testing.T, dir string, types map[string]Type) {
	t.Helper()
	var document struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	read(t, filepath.Join(dir, "schema.json"), &document)
	schemas := map[string]*jsonschema.Schema{}
	for name, bound := range types {
		var definition struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(document.Defs[name], &definition); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var want, got []string
		for property := range definition.Properties {
			want = append(want, property)
		}
		for i := range bound.NumField() {
			tag, _, _ := strings.Cut(bound.Field(i).Tag.Get("json"), ",")
			got = append(got, tag)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s has the fields %v, %s has %v", name, want, bound, got)
		}
		wrapped, err := json.Marshal(map[string]any{"$ref": "#/$defs/" + name, "$defs": document.Defs})
		if err != nil {
			t.Fatal(err)
		}
		if schemas[name], err = jsonschema.Compile(wrapped); err != nil {
			t.Fatalf("schema %s: %v", name, err)
		}
	}

	var suite struct {
		Cases []struct {
			Name       string          `json:"name"`
			Definition string          `json:"definition"`
			Value      json.RawMessage `json:"value"`
			Valid      bool            `json:"valid"`
		} `json:"cases"`
	}
	read(t, filepath.Join(dir, "cases.json"), &suite)
	covered := map[string]bool{}
	for _, c := range suite.Cases {
		bound := types[c.Definition]
		if bound == nil {
			continue
		}
		covered[c.Definition] = true
		t.Run(c.Definition+"/"+c.Name, func(t *testing.T) {
			value := reflect.New(bound)
			decoder := json.NewDecoder(bytes.NewReader(c.Value))
			decoder.DisallowUnknownFields()
			err := decoder.Decode(value.Interface())
			rules, checked := value.Interface().(interface{ Validate() error })
			if err == nil && checked {
				err = rules.Validate()
			}
			if !c.Valid {
				if err == nil && checked {
					t.Error("accepted")
				}
				return
			}
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			encoded, err := json.Marshal(value.Interface())
			if err != nil {
				t.Fatal(err)
			}
			if err := schemas[c.Definition].Validate(encoded); err != nil {
				t.Errorf("encoded as %s: %v", encoded, err)
			}
		})
	}
	for name, bound := range types {
		if _, checked := reflect.New(bound).Interface().(interface{ Validate() error }); checked && !covered[name] {
			t.Errorf("%s has rules but no cases", name)
		}
	}
}

func read(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
