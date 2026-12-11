package safetext

import (
	"strings"
	"testing"
)

func TestLines(t *testing.T) {
	in := []byte("ok\n::add-mask::x\n\x1b[31mred\x1b[0m\n\xff\xfe\n")
	got := Lines(in, 0)
	if len(got) != 4 {
		t.Fatalf("got %d lines: %q", len(got), got)
	}
	for _, l := range got {
		if !strings.HasPrefix(l, `"`) || strings.HasPrefix(l, "::") {
			t.Errorf("line not quoted: %s", l)
		}
		for _, r := range l {
			if r < 0x20 || r > 0x7e {
				t.Errorf("non-printable %q in %s", r, l)
			}
		}
	}
	if got[1] != `"::add-mask::x"` {
		t.Errorf("got %s", got[1])
	}
	if l := Lines([]byte("a\nb\nc"), 2); len(l) != 3 || l[2] != "[1 more lines]" {
		t.Errorf("cap: %q", l)
	}
	if Lines(nil, 0) != nil {
		t.Error("empty input gave lines")
	}
	if Quote("a\nb") != `"a\nb"` {
		t.Error("Quote")
	}
}
