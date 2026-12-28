//go:build unix

package tui

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Terminal files do not necessarily support SetReadDeadline. Poll before
// reading so a standalone Escape cannot leave a read behind on stdin.
func readFileTail(f *os.File, tail []byte) (int, error) {
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}}
	deadline := time.Now().Add(escapeTimeout)
	n := 0
	for n < len(tail) {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		ready, err := unix.Poll(fds, int((left+time.Millisecond-1)/time.Millisecond))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return n, fmt.Errorf("waiting for escape sequence: %w", err)
		}
		if ready == 0 {
			break
		}
		m, err := f.Read(tail[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}
