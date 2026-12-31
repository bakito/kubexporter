package log

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
)

const (
	// ColorReset reset color.
	ColorReset = "\033[0m"
	// ColorGreen green.
	ColorGreen = "\033[32m"
	// Check a green check tick.
	Check = ColorGreen + "✓" + ColorReset
)

// check returns the check tick, which is not colored if NO_COLOR is set.
func check() string {
	if v, ok := os.LookupEnv("NO_COLOR"); ok && v != "" {
		return "✓"
	}
	return Check
}

var nonASCII = regexp.MustCompile("[[:^ascii:]]")

// YALI yet another logger interface ;).
type YALI interface {
	Printf(format string, a ...any)
	Checkf(format string, a ...any)
	// Simple reports whether the logger prints plain ASCII output only.
	Simple() bool
	// Redirect writes the output to the given writer instead of stdout, until the
	// returned function is called.
	Redirect(w io.Writer) (restore func())
}

// New logger.
func New(quiet, simple bool) YALI {
	return &log{
		quiet:  quiet,
		simple: simple,
	}
}

type log struct {
	quiet  bool
	simple bool

	mx sync.Mutex
	// out is the writer the output is redirected to; stdout is used if it is nil.
	out io.Writer
}

// Redirect writes the output to the given writer instead of stdout, until the
// returned function is called.
func (l *log) Redirect(w io.Writer) (restore func()) {
	l.mx.Lock()
	defer l.mx.Unlock()
	previous := l.out
	l.out = w
	return func() {
		l.mx.Lock()
		defer l.mx.Unlock()
		l.out = previous
	}
}

// Simple reports whether the logger prints plain ASCII output only.
func (l *log) Simple() bool {
	return l.simple
}

// Printf print a message.
func (l *log) Printf(format string, a ...any) {
	if !l.quiet {
		if l.simple {
			format = strings.ReplaceAll(format, "✓", "-")
			format = strings.ReplaceAll(format, ColorReset, "")
			format = strings.ReplaceAll(format, ColorGreen, "")
			format = nonASCII.ReplaceAllLiteralString(format, "")
			format = strings.ReplaceAll(format, "- \t", "\t")
		}
		l.mx.Lock()
		defer l.mx.Unlock()
		if l.out != nil {
			_, _ = fmt.Fprintf(l.out, format, a...)
			return
		}
		fmt.Printf(format, a...)
	}
}

// Checkf print a check message.
func (l *log) Checkf(format string, a ...any) {
	l.Printf(fmt.Sprintf("  %s %s", check(), format), a...)
}
