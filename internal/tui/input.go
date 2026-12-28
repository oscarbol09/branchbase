package tui

import (
	"io"
	"os"
	"time"
)

const escapeTimeout = 20 * time.Millisecond

// keyInput keeps a three-byte cursor key in one bufio fill even when
// the terminal splits its ESC, CSI/SS3 introducer and final byte.
type keyInput struct{ io.Reader }

func (in keyInput) Read(p []byte) (int, error) {
	if len(p) < 3 {
		return in.Reader.Read(p)
	}
	// Reserve room for the suffix even if the first read fills the buffer.
	n, err := in.Reader.Read(p[:len(p)-2])
	if n == 0 || err != nil {
		return n, err
	}
	var missing int
	switch {
	case p[n-1] == 27:
		missing = 2
	case n >= 2 && p[n-2] == 27 && (p[n-1] == '[' || p[n-1] == 'O'):
		missing = 1
	default:
		return n, nil
	}

	tail := p[n : n+missing]
	var m int
	if f, ok := in.Reader.(*os.File); ok {
		m, err = readFileTail(f, tail)
	} else {
		m, err = readTail(in.Reader, tail)
	}
	return n + m, err
}

// Readers without polling support can block until their owner closes
// them. Never give a pending read the buffer bufio will reuse on timeout.
func readTail(r io.Reader, tail []byte) (int, error) {
	type result struct {
		data [2]byte
		n    int
		err  error
	}
	done := make(chan result, 1)
	want := len(tail)
	go func() {
		var res result
		res.n, res.err = io.ReadFull(r, res.data[:want])
		done <- res
	}()
	select {
	case res := <-done:
		return copy(tail, res.data[:res.n]), res.err
	case <-time.After(escapeTimeout):
		return 0, nil
	}
}
