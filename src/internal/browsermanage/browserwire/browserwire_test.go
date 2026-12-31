package browserwire

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadFixture(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
}

func TestManagementFixtures(t *testing.T) {
	var fixture struct {
		Operations map[string][]string `json:"operations"`
		Statuses   []string            `json:"statuses"`
		Cases      []struct {
			Name          string  `json:"name"`
			Request       string  `json:"request"`
			Valid         bool    `json:"valid"`
			Response      *string `json:"response"`
			ResponseValid bool    `json:"response_valid"`
		} `json:"cases"`
	}
	loadFixture(t, "management/v1/protocol.json", &fixture)
	if len(fixture.Cases) == 0 {
		t.Fatal("no cases")
	}
	if !reflect.DeepEqual(fixture.Operations, operations) {
		t.Fatal("the operations differ from ext's")
	}
	for _, status := range []string{StatusInstalled, StatusActivated} {
		if !strings.Contains(strings.Join(fixture.Statuses, " ")+" ", status+" ") {
			t.Fatalf("ext has no status %q", status)
		}
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var request Request
			err := json.Unmarshal([]byte(c.Request), &request)
			if err == nil {
				err = ValidateRequest(request)
			}
			if (err == nil) != c.Valid {
				t.Fatalf("request: valid = %v, error = %v", c.Valid, err)
			}
			if c.Response == nil || !c.Valid {
				return
			}
			var response Response
			err = json.Unmarshal([]byte(*c.Response), &response)
			if err == nil {
				err = ValidateResponse(response, request)
			}
			if (err == nil) != c.ResponseValid {
				t.Fatalf("response: valid = %v, error = %v", c.ResponseValid, err)
			}
		})
	}
}

const secret = "s3cr3t-9d41"

func TestCookieFixtures(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name   string `json:"name"`
			Cookie Cookie `json:"cookie"`
			Valid  bool   `json:"valid"`
		} `json:"cases"`
	}
	loadFixture(t, "cookie/v2/cookie.json", &fixture)
	if len(fixture.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if err := ValidateCookie(c.Cookie); (err == nil) != c.Valid {
				t.Fatalf("valid = %v, error = %v", c.Valid, err)
			}
			c.Cookie.Value = secret + "\n"
			if err := ValidateCookie(c.Cookie); err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("a bad value was accepted or leaked: %v", err)
			}
		})
	}
}

func TestPrintingNeverLeaksSecrets(t *testing.T) {
	cookie := Cookie{Name: "sid", Value: secret, Domain: "example.com", Path: "/"}
	request := CookieRequest{Cookie: cookie, NativeExport: json.RawMessage(`"` + secret + `"`)}
	result := CookieQueryResult{Cookies: []Cookie{cookie}}
	endpoint := EndpointResult{Protocol: "cdp", Endpoint: "ws://127.0.0.1:9222/" + secret}
	broken := EndpointResult{Protocol: "cdp", Endpoint: secret}
	for _, value := range []any{cookie, &cookie, request, &request, result, &result, []Cookie{cookie}, struct{ C Cookie }{cookie}, endpoint, &endpoint, broken} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			if text := fmt.Sprintf(format, value); strings.Contains(text, secret) {
				t.Errorf("%T with %s leaks: %s", value, format, text)
			}
		}
	}
	for _, value := range []any{cookie, endpoint} {
		if data, err := json.Marshal(value); err != nil || !strings.Contains(string(data), secret) {
			t.Errorf("%T: the wire form lost its value: %v", value, err)
		}
	}
	if err := ValidateEndpoint(EndpointResult{Protocol: "cdp", Endpoint: "ws://192.0.2.1:9/" + secret}); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("a remote endpoint was accepted or leaked: %v", err)
	}
}
