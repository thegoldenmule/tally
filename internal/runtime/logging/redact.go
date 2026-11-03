package logging

import (
	"encoding/json"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
)

// Redacted replaces a removed value.
const Redacted = "[REDACTED]"

// sensitiveWords are attribute-key words whose values are always removed.
// A key is split into words on '_', '-', '.' and case changes, so
// "calendarURL", "auth_token" and "X-Prompt" all match, but "exit_code" and
// "port" do not.
var sensitiveWords = map[string]bool{
	"token": true, "secret": true, "password": true, "passwd": true, "credential": true, "credentials": true,
	"authorization": true, "auth": true, "bearer": true, "cookie": true, "apikey": true,
	"prompt": true, "command": true, "cmd": true, "commands": true, "text": true, "body": true,
	"url": true, "uri": true, "href": true, "ics": true, "caldav": true, "webcal": true,
	"otp": true, "hmac": true, "signature": true,
}

// SensitiveKey reports whether values logged under key are always redacted.
func SensitiveKey(key string) bool {
	for _, w := range keyWords(key) {
		if sensitiveWords[w] {
			return true
		}
	}
	return false
}

func keyWords(key string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	prevLower := false
	for _, r := range key {
		switch {
		case r == '_' || r == '-' || r == '.' || r == ' ' || r == '/':
			flush()
			prevLower = false
		case r >= 'A' && r <= 'Z':
			if prevLower {
				flush()
			}
			cur.WriteRune(r)
			prevLower = false
		default:
			cur.WriteRune(r)
			prevLower = r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		}
	}
	flush()
	return words
}

var (
	bearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	// 32+ byte hex runs: the auth token (64 hex), HMACs, one-time codes.
	hexSecretRe = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	urlRe       = regexp.MustCompile(`(?i)\b(?:https?|webcal|webcals|caldav|caldavs)://[^\s"'<>]+`)
	cookieRe    = regexp.MustCompile(`(?i)\btally_session=[^;\s]+`)
)

// RedactString scrubs secrets that may hide inside free text: bearer and
// basic credentials, long hex secrets, tally's session cookie, and the path,
// query and user info of URLs (a calendar URL's secret is usually in its
// path). Scheme and host are kept for diagnostics; a bare origin such as
// http://127.0.0.1:47615 is kept whole.
func RedactString(s string) string {
	if s == "" {
		return s
	}
	s = urlRe.ReplaceAllStringFunc(s, redactURL)
	s = bearerRe.ReplaceAllString(s, "$1 "+Redacted)
	s = cookieRe.ReplaceAllString(s, "tally_session="+Redacted)
	s = hexSecretRe.ReplaceAllString(s, Redacted)
	return s
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Redacted
	}
	if u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
		return raw
	}
	return u.Scheme + "://" + u.Host + "/" + Redacted
}

// Redact returns v with secrets removed: everything under a sensitive key
// ([SensitiveKey]), and [RedactString] applied to every string, error and
// Stringer value. Groups are redacted recursively.
func Redact(key string, v slog.Value) slog.Value {
	if SensitiveKey(key) {
		if v.Kind() == slog.KindGroup && len(v.Group()) == 0 {
			return v
		}
		return slog.StringValue(Redacted)
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(RedactString(v.String()))
	case slog.KindGroup:
		attrs := v.Group()
		out := make([]slog.Attr, len(attrs))
		for i, a := range attrs {
			out[i] = slog.Attr{Key: a.Key, Value: Redact(a.Key, a.Value.Resolve())}
		}
		return slog.GroupValue(out...)
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			return slog.StringValue(RedactString(x.Error()))
		case interface{ String() string }:
			return slog.StringValue(RedactString(x.String()))
		case []byte:
			return slog.StringValue(RedactString(string(x)))
		case string:
			return slog.StringValue(RedactString(x))
		case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			return v
		default:
			return slog.StringValue(redactComposite(x))
		}
	}
	return v
}

// redactComposite handles maps, structs and slices: it marshals the value
// to JSON, redacts the decoded tree (sensitive keys removed, every string
// scrubbed) and returns the result as a string. Anything that does not
// marshal is dropped whole.
func redactComposite(x any) string {
	b, err := json.Marshal(x)
	if err != nil {
		return Redacted
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return Redacted
	}
	out, err := json.Marshal(redactTree(tree))
	if err != nil {
		return Redacted
	}
	return string(out)
}

func redactTree(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if SensitiveKey(k) {
				x[k] = Redacted
			} else {
				x[k] = redactTree(e)
			}
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = redactTree(e)
		}
		return x
	case string:
		return RedactString(x)
	}
	return v
}

// ReplaceAttr is the slog.HandlerOptions.ReplaceAttr hook that applies
// [Redact]. Values inside a group whose name is sensitive are redacted too.
func ReplaceAttr(groups []string, a slog.Attr) slog.Attr {
	for _, g := range groups {
		if SensitiveKey(g) {
			a.Value = slog.StringValue(Redacted)
			return a
		}
	}
	a.Value = Redact(a.Key, a.Value.Resolve())
	return a
}
