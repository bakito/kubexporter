package log

import (
	"fmt"
	"os"
	"regexp"
	"strings"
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
		fmt.Printf(format, a...)
	}
}

// Checkf print a check message.
func (l *log) Checkf(format string, a ...any) {
	l.Printf(fmt.Sprintf("  %s %s", check(), format), a...)
}
