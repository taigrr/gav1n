//go:build gav1ndebug

package encoder

import "os"

// Debug output (build with -tags gav1ndebug).
var (
	debugTiming = os.Getenv("GAV1N_TIMING") != ""
	debugFrames = os.Getenv("GAV1N_FRAMEDBG") != ""
	debugTPL    = os.Getenv("GAV1N_TPLDBG") != ""
	gmDebug     = os.Getenv("GAV1N_GMDBG") != ""
)
