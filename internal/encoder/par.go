package encoder

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// parFor runs fn(i) for i in [0, n) on up to workers goroutines. Work items
// are claimed dynamically; fn must only write state owned by item i.
func parFor(n, workers int, fn func(i int)) {
	workers = min(workers, n)
	if workers <= 1 {
		for i := range n {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				fn(i)
			}
		}()
	}
	wg.Wait()
}

// filterWorkers is the goroutine count for whole-frame filter search and
// application.
func (fe *frameEnc[P]) filterWorkers() int {
	if serialStages&1 != 0 {
		return 1
	}
	if fe.threads > 0 {
		return fe.threads
	}
	return runtime.GOMAXPROCS(0)
}
