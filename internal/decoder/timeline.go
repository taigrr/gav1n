//go:build gav1ndebug

package decoder

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// GAV1N_TL=path writes a per-frame decode timeline (debugging aid; build
// with -tags gav1ndebug).
var tl = func() *tlog {
	p := os.Getenv("GAV1N_TL")
	if p == "" {
		return nil
	}
	f, err := os.Create(p)
	if err != nil {
		return nil
	}
	return &tlog{f: f, t0: time.Now()}
}()

type tlog struct {
	mu sync.Mutex
	f  *os.File
	t0 time.Time
}

func tlEvent(frame int, ev string, arg int) {
	if tl == nil {
		return
	}
	tl.mu.Lock()
	fmt.Fprintf(tl.f, "%d %d %s %d\n", time.Since(tl.t0).Microseconds(), frame, ev, arg)
	tl.mu.Unlock()
}

// tlStart returns the start time of a timed timeline event (zero when the
// timeline is off).
func tlStart() time.Time {
	if tl == nil {
		return time.Time{}
	}
	return time.Now()
}

// tlSince records a timed event started at t0 (microseconds).
func tlSince(frame int, ev string, t0 time.Time) {
	if tl == nil {
		return
	}
	tlEvent(frame, ev, int(time.Since(t0).Microseconds()))
}
