package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// budgetMarker is the positional token that marks a STAT line as the
// per-packet budget marker (isBudgetLine in export.go).
const budgetMarker = "EVENT_LOG_BUDGET_EXHAUSTED"

// A published record is **one JSON object on one line**, which is what the
// `.jsonl.gz` file name promises:
//
//	{"time":"00:00:01","component":"nhp-server","event":"DROP","REASON":"TCP_SYN_SCAN","SRC":"198.51.100.77","LEN":"60"}
//
// `time`, `component` and `event` are the first three fields of the log line
// (`event` is the tag name without the `[NHP-…]` wrapper); every other key is
// a whitelisted `KEY=VALUE` token of that tag, in the order the daemon wrote
// them. The budget line's positional marker becomes `"marker"`. Every value is
// a JSON **string**, including the counters: the sanitizer's value rules
// (enum, uint, secs, addr) are rules about text, and re-encoding them as JSON
// numbers would lose the exact form they were validated in.
//
// The key order is the field order, not a sorted one, so the same input always
// produces the same bytes — which is what makes a re-export a no-op instead of
// a new commit.

// appendJSONString writes s as a JSON string literal.
func appendJSONString(b *strings.Builder, s string) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	b.Write(raw)
	return nil
}

// encodeRecord renders sanitized log fields as one JSON object. It refuses
// anything the tag's key whitelist does not list, so a record can never carry
// a key the validator would not expect, whatever produced the fields.
func encodeRecord(f []string) (string, error) {
	if len(f) < 3 {
		return "", fmt.Errorf("a record needs a time, a component id and a tag")
	}
	tag, ok := nhpTag(f[2])
	if !ok {
		return "", fmt.Errorf("unknown tag %q", f[2])
	}
	keys := allowedKeys[tag]

	var b strings.Builder
	b.WriteByte('{')
	put := func(k, v string) error {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		if err := appendJSONString(&b, k); err != nil {
			return err
		}
		b.WriteByte(':')
		return appendJSONString(&b, v)
	}
	if err := put("time", f[0]); err != nil {
		return "", err
	}
	if err := put("component", f[1]); err != nil {
		return "", err
	}
	if err := put("event", tag); err != nil {
		return "", err
	}
	rest := f[3:]
	budget := isBudgetLine(tag, f)
	if budget {
		if err := put("marker", rest[0]); err != nil {
			return "", err
		}
		rest = rest[1:]
	}
	for _, tok := range rest {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" {
			return "", fmt.Errorf("malformed token %q", tok)
		}
		if budget {
			// A budget line carries the marker and, at most, its byte count;
			// BYTES is not one of the STAT line's key=value keys.
			if _, ok := budgetToken(tok); !ok {
				return "", fmt.Errorf("unexpected token %q on a budget line", tok)
			}
		} else if _, known := keys[k]; !known {
			return "", fmt.Errorf("key %q is not whitelisted for %s", k, tag)
		}
		if err := put(k, v); err != nil {
			return "", err
		}
	}
	b.WriteByte('}')
	return b.String(), nil
}

// decodeRecord is the inverse of encodeRecord: it turns one published record
// back into the log fields it encodes, and returns the name of the rule that
// was violated instead when the line is not a record this exporter could have
// written. It is deliberately strict, because it is what the independent
// second pass and the re-export path read a published file through:
//
//   - the line must be exactly one JSON object with nothing after it;
//   - every value must be a JSON string (a number, null or an object is not
//     a form this exporter writes);
//   - no key may appear twice — a duplicate would be checked once here and
//     read twice by a consumer;
//   - `time`, `component` and `event` are required, `event` must be a tag the
//     exporter knows (PASS included, so that each caller can tell a PASS event
//     from an unknown tag), and `marker` is only ever the budget marker on a
//     STAT record.
//
// The remaining keys become `KEY=VALUE` tokens, so every rule validateLine
// and the sanitizer apply to a log line applies to the decoded record too.
func decodeRecord(line string) ([]string, string) {
	dec := json.NewDecoder(strings.NewReader(line))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, "not-json-object"
	}

	var (
		time, component, event, marker  string
		hasTime, hasComponent, hasEvent bool
		hasMarker                       bool
		seen                            = make(map[string]bool)
		extra                           []string
	)
	for dec.More() {
		kt, err := dec.Token()
		key, ok := kt.(string)
		if err != nil || !ok {
			return nil, "not-json-object"
		}
		if seen[key] {
			return nil, "duplicate-key"
		}
		seen[key] = true

		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, "not-json-object"
		}
		// json.Unmarshal would accept null into a string and leave it empty.
		if len(raw) == 0 || raw[0] != '"' {
			return nil, "non-string-value"
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, "non-string-value"
		}

		switch key {
		case "time":
			time, hasTime = v, true
		case "component":
			component, hasComponent = v, true
		case "event":
			event, hasEvent = v, true
		case "marker":
			marker, hasMarker = v, true
		default:
			extra = append(extra, key+"="+v)
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, "not-json-object"
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, "trailing-data"
	}

	if !hasTime || !hasComponent || !hasEvent {
		return nil, "missing-field"
	}
	if _, ok := allowedKeys[event]; !ok {
		return nil, "unknown-tag"
	}
	f := make([]string, 0, 4+len(extra))
	f = append(f, time, component, "[NHP-"+event+"]")
	if hasMarker {
		if event != "STAT" || marker != budgetMarker {
			return nil, "bad-marker"
		}
		f = append(f, marker)
	}
	return append(f, extra...), ""
}

// recordText renders a published record as the log line it encodes, for the
// analyzer (which reads log lines) and for the deny lists' text rules (which
// must see the decoded values, not the JSON-escaped source text).
func recordText(line string) (string, string) {
	f, rule := decodeRecord(line)
	if rule != "" {
		return "", rule
	}
	return strings.Join(f, " "), ""
}
