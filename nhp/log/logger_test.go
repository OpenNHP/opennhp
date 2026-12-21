package log

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormatMessageLimitsLength(t *testing.T) {
	if got := formatMessage("user %s", "alice"); got != "user alice" {
		t.Errorf("a short message was changed to %q", got)
	}
	if got := formatMessage("%s", strings.Repeat("a", maxMessageLen)); len(got) != maxMessageLen {
		t.Errorf("a message at the limit was changed to %d bytes", len(got))
	}
	// Three-byte characters do not line up with the limit.
	got := formatMessage("%s", strings.Repeat("界", 1<<18))
	if len(got) > maxMessageLen+64 {
		t.Errorf("a long message was cut to %d bytes, limit %d", len(got), maxMessageLen)
	}
	if !utf8.ValidString(got) {
		t.Error("a character was cut in half")
	}
	if !strings.HasSuffix(got, "... (786432 bytes, truncated)") {
		t.Errorf("the cut is not marked: %q", got[len(got)-40:])
	}
}
