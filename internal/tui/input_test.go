package tui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/branchbase/branchbase/internal/config"
	"github.com/branchbase/branchbase/internal/driver"
)

func TestRunSplitArrowKeys(t *testing.T) {
	for _, tt := range []struct {
		name  string
		reads []string
		want  []string
	}{
		{"split after escape", []string{"\x1b", "[Bq"}, []string{"main", "feature"}},
		{"split after bracket", []string{"\x1b[", "Bq"}, []string{"main", "feature"}},
		{"application cursor mode", []string{"\x1b", "O", "Bq"}, []string{"main", "feature"}},
		{"next key preserved", []string{"\x1b[B\x1b", "[", "Aq"}, []string{"main", "feature", "main"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var chunks []io.Reader
			for _, s := range tt.reads {
				chunks = append(chunks, strings.NewReader(s))
			}
			var out bytes.Buffer
			drv := &mockDriver{branches: []driver.BranchInfo{{Name: "main"}, {Name: "feature"}}}
			cfg := config.DefaultConfig()
			if err := Run(t.Context(), t.TempDir(), &cfg, drv, io.MultiReader(chunks...), &out); err != nil {
				t.Fatal(err)
			}
			var selected []string
			for _, line := range strings.Split(out.String(), "\n") {
				if strings.Contains(line, SelectedBg) {
					for _, branch := range drv.branches {
						if strings.Contains(line, branch.Name) {
							selected = append(selected, branch.Name)
						}
					}
				}
			}
			if !slices.Equal(selected, tt.want) {
				t.Fatalf("selected rows %v, want %v", selected, tt.want)
			}
		})
	}
}

func inputPipe(t *testing.T, input string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(w.Close(), r.Close()); err != nil {
			t.Error(err)
		}
	})
	if _, err := io.WriteString(w, input); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKeyInputAtBufferBoundary(t *testing.T) {
	// Force the first read to end at ESC with the rest of the key
	// and a subsequent key ready on the same descriptor.
	r := inputPipe(t, "j\x1b[Bq")
	var buf [4]byte
	n, err := (keyInput{r}).Read(buf[:])
	if err != nil || string(buf[:n]) != "j\x1b[B" {
		t.Fatalf("first read = %q, %v", buf[:n], err)
	}
	if _, err := io.ReadFull(r, buf[:1]); err != nil || buf[0] != 'q' {
		t.Fatalf("next key = %q, %v", buf[0], err)
	}
}

func TestRunStandaloneEscape(t *testing.T) {
	r := inputPipe(t, "\x1b")
	cfg := config.DefaultConfig()
	dir := t.TempDir()
	ctx := t.Context()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, dir, &cfg, nil, r, io.Discard) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Escape waited for another key on an open pipe")
	}
}
