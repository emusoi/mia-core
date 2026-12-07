package tally

import (
	"strings"
	"testing"
)

func TestCount(t *testing.T) {
	got := Count(strings.NewReader("a b a\nB"))
	if got["a"] != 2 || got["b"] != 2 {
		t.Fatalf("got %v", got)
	}
}
