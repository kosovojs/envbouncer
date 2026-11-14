//go:build !unix

package main

import (
	"fmt"
	"io"
)

func execMode(o options, stderr io.Writer) int {
	fmt.Fprintln(stderr, "envbouncer: exec mode is not supported on this platform")
	return 2
}
