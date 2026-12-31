package browserwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
)

// CookieVersion is the version of CookieRequest.
const CookieVersion = 2

// MaxCookieQueryResultBytes bounds one encoded CookieQueryResult.
const MaxCookieQueryResultBytes = 32 << 20

// maxCookieExpiry is the last second of the year 9999.
const maxCookieExpiry = 253402300799

// Cookie is one cookie with its live value. String and GoString leave the value
// out, here and in the types that hold a cookie, so printing one cannot leak
// it. JSON carries the real value.
type Cookie struct {
	ID                int64             `json:"id,omitempty"`
	Ref               string            `json:"ref,omitempty"`
	Name              string            `json:"name"`
	Value             string            `json:"value"`
	Domain            string            `json:"domain"`
	Path              string            `json:"path"`
	Expiry            int64             `json:"expiry"` // 0 is a session cookie
	Secure            bool              `json:"secure"`
	HTTPOnly          bool              `json:"http_only"`
	SameSitePolicy    string            `json:"same_site_policy,omitempty"`
	PartitionKey      string            `json:"partition_key,omitempty"`
	CrossSiteAncestor bool              `json:"has_cross_site_ancestor,omitempty"`
	Attributes        map[string]string `json:"attributes,omitempty"` // adapter-owned, with namespaced keys
}

func (c Cookie) String() string {
	return fmt.Sprintf("cookie{name=%q domain=%q path=%q}", c.Name, c.Domain, c.Path)
}

func (c Cookie) GoString() string { return c.String() }

// CookieRequest is the input of the query and normalize operations. ext's
// import-only "bundle" field is not bound.
type CookieRequest struct {
	Version        int             `json:"version"`
	Site           string          `json:"site,omitempty"`
	Names          []string        `json:"names,omitempty"`
	IncludeExpired bool            `json:"include_expired,omitempty"`
	AllowAllHosts  bool            `json:"allow_all_hosts,omitempty"`
	Cookie         Cookie          `json:"cookie"`
	Replace        bool            `json:"replace,omitempty"`
	NativeExport   json.RawMessage `json:"native_export,omitempty"` // read only by the adapter that wrote it
	StoreID        string          `json:"store_id,omitempty"`
}

func (r CookieRequest) String() string {
	return fmt.Sprintf("cookie request{site=%q names=%q native_export=%d bytes}", r.Site, r.Names, len(r.NativeExport))
}

func (r CookieRequest) GoString() string { return r.String() }

// CookieQueryResult holds the cookies found and the warnings for those that
// could not be read.
type CookieQueryResult struct {
	Cookies   []Cookie `json:"cookies"`
	Warnings  []string `json:"warnings,omitempty"`
	StorePath string   `json:"store_path,omitempty"`
	StoreID   string   `json:"store_id,omitempty"`
}

func (r CookieQueryResult) String() string {
	return fmt.Sprintf("cookie result{cookies=%v warnings=%d}", r.Cookies, len(r.Warnings))
}

func (r CookieQueryResult) GoString() string { return r.String() }

// ValidateCookie checks a cookie's portable fields. An expired cookie is valid.
// Errors never contain the cookie's value.
func ValidateCookie(cookie Cookie) error {
	if cookie.Name == "" || strings.ContainsAny(cookie.Name, "()<>@,;:\\\"/[]?={} \t") || hasControl(cookie.Name) {
		return errors.New("cookie has an invalid name")
	}
	host := strings.TrimPrefix(cookie.Domain, ".")
	if host == "" || strings.HasPrefix(host, ".") || strings.ContainsAny(host, " /\\?#@") || hasControl(host) ||
		strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return errors.New("cookie has an invalid domain")
	}
	if !strings.HasPrefix(cookie.Path, "/") || hasControl(cookie.Path) || hasControl(cookie.Value) {
		return errors.New("cookie has an invalid path or value")
	}
	if !cookie.Secure && (strings.HasPrefix(cookie.Name, "__Secure-") || strings.HasPrefix(cookie.Name, "__Host-") || cookie.SameSitePolicy == "none") ||
		strings.HasPrefix(cookie.Name, "__Host-") && (strings.HasPrefix(cookie.Domain, ".") || cookie.Path != "/") {
		return errors.New("cookie violates secure prefix or SameSite requirements")
	}
	if cookie.Expiry > maxCookieExpiry {
		return errors.New("cookie expiry exceeds the portable range")
	}
	if hasControl(cookie.PartitionKey) || cookie.CrossSiteAncestor && cookie.PartitionKey == "" {
		return errors.New("cookie has an invalid partition scope")
	}
	if len(cookie.Attributes) > 32 {
		return errors.New("cookie has too many adapter attributes")
	}
	for key, value := range cookie.Attributes {
		if !strings.Contains(key, ".") || len(key) > 128 || len(value) > 1024 || strings.ContainsAny(key, " \t\r\n") {
			return errors.New("cookie has an invalid adapter attribute")
		}
	}
	return nil
}

func hasControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
