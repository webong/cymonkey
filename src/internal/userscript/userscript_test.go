package userscript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// testdata has ext's own cases; see its README.

func load(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "v1alpha1", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func signed(r Record) Record {
	r.Revision = Revision(r)
	return r
}

func baseRecord() Record {
	return Record{Target: "session", ID: "demo", Name: "demo", Matches: []string{"https://example.com/*"}, ExcludeMatches: []string{}, Source: "console.log(1);\n"}
}

func expectOutcome(t *testing.T, err error, wantCode string) {
	t.Helper()
	if wantCode == "" {
		if err != nil {
			t.Fatalf("want valid, got %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("want error %q, got none", wantCode)
	}
	if got := ErrorCode(err); got != wantCode {
		t.Fatalf("want error code %q, got %q (%v)", wantCode, got, err)
	}
}

func TestFixtureMatchPatterns(t *testing.T) {
	var f struct {
		Cases []struct {
			Name    string `json:"name"`
			Pattern string `json:"pattern"`
			Valid   bool   `json:"valid"`
			Error   string `json:"error"`
		} `json:"cases"`
	}
	load(t, "match-patterns.json", &f)
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			r := baseRecord()
			r.Matches = []string{c.Pattern}
			expectOutcome(t, Validate(signed(r)), c.Error)
			if c.Valid != (c.Error == "") {
				t.Fatal("fixture inconsistent: valid must match the absence of error")
			}
		})
	}
}

func TestFixtureDirectives(t *testing.T) {
	var f struct {
		Cases []struct {
			Name           string   `json:"name"`
			Source         string   `json:"source"`
			Matches        []string `json:"matches"`
			ExcludeMatches []string `json:"excludeMatches"`
			Error          string   `json:"error"`
		} `json:"cases"`
	}
	load(t, "directives.json", &f)
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			r := baseRecord()
			r.Source, r.Matches, r.ExcludeMatches = c.Source, c.Matches, c.ExcludeMatches
			expectOutcome(t, Validate(signed(r)), c.Error)
		})
	}
}

type fixtureRecord struct {
	Target         string   `json:"target"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Revision       string   `json:"revision"`
	Matches        []string `json:"matches"`
	ExcludeMatches []string `json:"excludeMatches"`
	Source         string   `json:"source"`
}

func (f fixtureRecord) record() Record {
	return Record{Target: f.Target, ID: f.ID, Name: f.Name, Revision: f.Revision, Matches: f.Matches, ExcludeMatches: f.ExcludeMatches, Source: f.Source}
}

func TestFixtureRevision(t *testing.T) {
	var f struct {
		Cases []struct {
			Name   string        `json:"name"`
			Record fixtureRecord `json:"record"`
			Digest string        `json:"revision"`
		} `json:"cases"`
	}
	load(t, "revision.json", &f)
	if len(f.Cases) < 4 {
		t.Fatal("too few cases")
	}
	seen := map[string]string{}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if got := Revision(c.Record.record()); got != c.Digest {
				t.Fatalf("got %s want %s", got, c.Digest)
			}
			if other, dup := seen[c.Digest]; dup {
				t.Fatalf("vectors %q and %q share a digest", other, c.Name)
			}
			seen[c.Digest] = c.Name
		})
	}
}

func TestFixtureRecords(t *testing.T) {
	var f struct {
		Cases []struct {
			Name   string        `json:"name"`
			Record fixtureRecord `json:"record"`
			Error  string        `json:"error"`
		} `json:"cases"`
	}
	load(t, "record.json", &f)
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			r := c.Record.record()
			if r.Revision == "auto" {
				r.Revision = Revision(r)
			}
			expectOutcome(t, Validate(r), c.Error)
		})
	}
}

func TestErrorCodeIgnoresForeignErrors(t *testing.T) {
	if ErrorCode(nil) != "" || ErrorCode(os.ErrNotExist) != "" {
		t.Fatal("foreign errors have no code")
	}
	if !strings.Contains((&Error{Code: "x", Message: "m"}).Error(), "m") {
		t.Fatal("message lost")
	}
}

// ext's Go, Swift and Java stores read this record from the same on-disk layout.
func TestStoreFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "store", "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if err := Validate(record); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	if err := Save(directory, record, false); err != nil {
		t.Fatal(err)
	}
	stored, err := Load(directory, record.Target, record.ID)
	if err != nil || !reflect.DeepEqual(record, stored) {
		t.Fatalf("load: %v", err)
	}
	path, err := filePath(directory, record.Target, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(filepath.Dir(path)) != "edcb219f80355327e74351977daf7a16144d20773871f784ab3d5c725acc7ad0" {
		t.Fatal("target hash layout drift")
	}
	disabled, err := SetEnabled(directory, record.Target, record.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled || disabled.Revision != record.Revision {
		t.Fatal("enable flag changed review identity")
	}
	if err := Remove(directory, record.Target, record.ID); err != nil {
		t.Fatal(err)
	}
	records, err := List(directory, record.Target)
	if err != nil || len(records) != 0 {
		t.Fatalf("remove: %v", err)
	}
}
