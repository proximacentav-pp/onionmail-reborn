package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestEofHint(t *testing.T) {
	err := eofHint(io.EOF)
	if err == nil || !strings.Contains(err.Error(), "docker exec -it") {
		t.Fatalf("eofHint(io.EOF) = %v, want a hint mentioning docker exec -it", err)
	}
	if err := eofHint(io.ErrClosedPipe); err != io.ErrClosedPipe {
		t.Fatalf("eofHint(non-EOF) = %v, want the error unchanged", err)
	}
	if err := eofHint(errors.New("custom")); err == nil || err.Error() != "custom" {
		t.Fatalf("eofHint(custom) = %v", err)
	}
}
