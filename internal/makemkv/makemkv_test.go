package makemkv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A program started by makemkvcon that keeps the output open must not hold up
// a scan or rip that has run out of time.
func TestEndsWithAChildThatGoesOn(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "makemkvcon")
	script := "#!/bin/sh\necho 'MSG:1005,0,1,\"MakeMKV v2.0.0 started\"'\nsleep 20 &\nwait\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	lines, err := (&Client{Binary: bin}).run(ctx, nil, nil)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
	if !errors.Is(err, context.DeadlineExceeded) || len(lines) != 1 {
		t.Errorf("got %v, %v", lines, err)
	}
}
