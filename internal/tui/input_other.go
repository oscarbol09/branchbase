//go:build !unix

package tui

import "os"

func readFileTail(f *os.File, tail []byte) (int, error) {
	return readTail(f, tail)
}
