//go:build !gav1ndebug

package encoder

// Debug output is compiled out without the gav1ndebug build tag.
const (
	debugTiming = false
	debugFrames = false
	debugTPL    = false
	gmDebug     = false
)
