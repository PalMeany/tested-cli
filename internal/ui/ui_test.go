package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestTruncatePad(t *testing.T) {
	Color = true
	s := Green("hello") + " world"
	if VisibleLen(s) != 11 {
		t.Fatal(VisibleLen(s))
	}
	tr := Truncate(s, 6)
	if VisibleLen(tr) != 6 || !strings.HasSuffix(tr, "\x1b[0m") {
		t.Fatalf("%q", tr)
	}
	if VisibleLen(Pad(s, 15)) != 15 || VisibleLen(PadLeft("ab", 5)) != 5 {
		t.Fatal("pad")
	}
}

func TestLivePlain(t *testing.T) {
	var b bytes.Buffer
	l := NewLive(&b, false, false)
	l.Phase("cpu", "single")
	l.Tick("ignored")
	l.Done()
	if b.String() != "[cpu] single\n" {
		t.Fatalf("%q", b.String())
	}
}
