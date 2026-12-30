package utils

import (
	"fmt"
	"io"
	"time"
)

// Age converts an RFC3339 creation timestamp to a human-readable age string.
func Age(createdAt string) string {
	if createdAt == "" {
		return "<unknown>"
	}
	t, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		t, err = time.Parse(time.RFC3339, createdAt)
	}
	if err != nil {
		return "<unknown>"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Confirm writes prompt to w, reads one word from in and reports whether it was y or Y.
func Confirm(in io.Reader, w io.Writer, prompt string) bool {
	fmt.Fprintf(w, "%s [y/N] ", prompt) //nolint:errcheck
	var answer string
	fmt.Fscan(in, &answer) //nolint:errcheck
	if answer != "y" && answer != "Y" {
		fmt.Fprintln(w, "Aborted.") //nolint:errcheck
		return false
	}
	return true
}
