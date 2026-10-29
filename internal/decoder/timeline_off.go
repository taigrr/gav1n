//go:build !gav1ndebug

package decoder

import "time"

// Timeline hooks compile to nothing without -tags gav1ndebug.

func tlEvent(frame int, ev string, arg int) {}

func tlStart() time.Time { return time.Time{} }

func tlSince(frame int, ev string, t0 time.Time) {}

// tl is always nil without the debug tag.
var tl *struct{}
