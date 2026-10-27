package encoder

import (
	"runtime"
	"sync"
	"sync/atomic"
)

type tileResult struct {
	blocks []blockInfo
	txbs   []txbInfo
	coefs  []int32
}

// searchTile runs the RD search (and the CDF adapt pass) of one tile on fe.
// Rate estimation CDFs follow a row policy independent of threading: each
// SB row starts from the adapted CDFs of the row above after its second
// superblock (or its end), so row-parallel search gives identical output.
func (fe *frameEnc[P]) searchTile(fp *frameParams, tr, tc int, frameCDF *CDFContext, rowWorkers int) {
	fe.setTile(fp, tr, tc)
	fe.cdf = *frameCDF
	fe.coefCost.invalidate()
	if !fp.frameIsIntra {
		fe.buildMvCosts()
	}
	fe.cc.clearAbove()
	fe.acc.clearAbove()
	var rows []int
	for r := fe.grid.tileRow0; r < fe.grid.tileRow1; r += fe.sbSize4 {
		rows = append(rows, r)
	}
	nCols := (fe.grid.tileCol1 - fe.grid.tileCol0 + fe.sbSize4 - 1) / fe.sbSize4
	rowCDF := make([]CDFContext, len(rows)+1)
	rowCDF[0] = *frameCDF
	rowWorkers = min(rowWorkers, (nCols+1)/2, len(rows))
	if rowWorkers <= 1 || len(rows) < 2 {
		for i, r := range rows {
			fe.searchRow(r, i, nCols, rowCDF, nil)
		}
		return
	}
	fe.searchRowsParallel(fp, rows, nCols, rowCDF, rowWorkers)
}

// searchRow codes one SB row. progress (if non-nil) synchronises with the
// row above: SB j may start once the row above finished SB j+1.
func (fe *frameEnc[P]) searchRow(r, ri, nCols int, rowCDF []CDFContext, sync *rowSync) {
	if sync != nil {
		sync.wait(ri-1, min(2, nCols))
	}
	fe.cdf = rowCDF[ri]
	fe.coefCost.invalidate()
	fe.cc.clearLeft()
	fe.acc.clearLeft()
	aw := sbWriter[P]{fe: fe, s: sink{}, cdf: &fe.cdf, cc: &fe.acc, cursor: len(fe.blocks)}
	j := 0
	for c := fe.grid.tileCol0; c < fe.grid.tileCol1; c += fe.sbSize4 {
		if sync != nil {
			sync.wait(ri-1, min(j+2, nCols))
		}
		if fe.tokens != nil {
			<-fe.tokens
		}
		fe.clearBlockDecoded(r, c)
		fe.searchPartition(r, c, fe.sbSize, 0)
		aw.writeSB(r, c)
		fe.coefCost.invalidate()
		if fe.tokens != nil {
			fe.tokens <- struct{}{}
		}
		j++
		if j == min(2, nCols) {
			rowCDF[ri+1] = fe.cdf
		}
		if sync != nil {
			sync.done(ri, j)
		}
	}
}

// rowSync publishes per-SB-row progress. Readers poll an atomic counter,
// spin briefly and only then park on the row's own condition variable, so
// a finished SB wakes at most the row below.
type rowSync struct {
	rows []rowProg
}

type rowProg struct {
	prog    atomic.Int32
	waiting atomic.Int32
	mu      sync.Mutex
	cond    sync.Cond
	_       [32]byte // keep rows on separate cache lines
}

func newRowSync(n int) *rowSync {
	s := &rowSync{rows: make([]rowProg, n)}
	for i := range s.rows {
		s.rows[i].cond.L = &s.rows[i].mu
	}
	return s
}

func (s *rowSync) wait(row, n int) {
	if row < 0 {
		return
	}
	rp := &s.rows[row]
	for i := 0; i < 64; i++ {
		if int(rp.prog.Load()) >= n {
			return
		}
		runtime.Gosched()
	}
	rp.mu.Lock()
	rp.waiting.Add(1)
	for int(rp.prog.Load()) < n {
		rp.cond.Wait()
	}
	rp.waiting.Add(-1)
	rp.mu.Unlock()
}

func (s *rowSync) done(row, n int) {
	rp := &s.rows[row]
	rp.prog.Store(int32(n))
	if rp.waiting.Load() > 0 {
		rp.mu.Lock()
		rp.cond.Broadcast()
		rp.mu.Unlock()
	}
}

func (fe *frameEnc[P]) searchRowsParallel(fp *frameParams, rows []int, nCols int, rowCDF []CDFContext, nw int) {
	rs := newRowSync(len(rows))
	for len(fe.rowWorkerPool) < nw {
		fe.rowWorkerPool = append(fe.rowWorkerPool, &frameEnc[P]{})
	}
	for len(fe.rowRes) < len(rows) {
		fe.rowRes = append(fe.rowRes, tileResult{})
	}
	results := fe.rowRes[:len(rows)]
	var next int
	var nmu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < nw; i++ {
		w := fe.rowWorkerPool[i]
		fe.syncWorker(w)
		// share the above contexts with the tile owner
		for p := 0; p < 3; p++ {
			w.cc.aboveLevel[p], w.cc.aboveDc[p] = fe.cc.aboveLevel[p], fe.cc.aboveDc[p]
			w.acc.aboveLevel[p], w.acc.aboveDc[p] = fe.acc.aboveLevel[p], fe.acc.aboveDc[p]
		}
		w.mvCost, w.mvJointCost = fe.mvCost, fe.mvJointCost
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				nmu.Lock()
				ri := next
				next++
				nmu.Unlock()
				if ri >= len(rows) {
					return
				}
				res := &results[ri]
				w.blocks, w.txbs, w.coefs = res.blocks[:0], res.txbs[:0], res.coefs[:0]
				w.searchRow(rows[ri], ri, nCols, rowCDF, rs)
				res.blocks, res.txbs, res.coefs = w.blocks, w.txbs, w.coefs
				w.blocks, w.txbs, w.coefs = nil, nil, nil
			}
		}()
	}
	wg.Wait()
	for p := 0; p < 3; p++ {
		// the worker clones own fresh above arrays next time
		for _, w := range fe.rowWorkerPool[:nw] {
			w.cc.aboveLevel[p], w.cc.aboveDc[p] = nil, nil
			w.acc.aboveLevel[p], w.acc.aboveDc[p] = nil, nil
		}
	}
	fe.mergeResults(results)
}

func (fe *frameEnc[P]) mergeResults(results []tileResult) {
	for _, r := range results {
		tb, co := len(fe.txbs), len(fe.coefs)
		for _, b := range r.blocks {
			b.txbStart += tb
			b.txbEnd += tb
			fe.blocks = append(fe.blocks, b)
		}
		for _, t := range r.txbs {
			t.coefOff += co
			fe.txbs = append(fe.txbs, t)
		}
		fe.coefs = append(fe.coefs, r.coefs...)
	}
}

// clone returns a worker sharing the frame data of fe but owning its search
// state.
func (fe *frameEnc[P]) syncWorker(w *frameEnc[P]) {
	cc, acc := w.cc, w.acc
	snaps := w.snaps
	blocks, txbs, coefs := w.blocks[:0], w.txbs[:0], w.coefs[:0]
	arena, used, seq := w.stackArena, w.stackUsed, w.frameSeq
	rowPool, rowRes := w.rowWorkerPool, w.rowRes
	segScr := w.segScr
	*w = *fe
	w.rowRes = rowRes
	w.stackArena, w.stackUsed = arena, used
	if seq != fe.frameSeq {
		w.stackUsed = 0
	}
	w.candBuf, w.seenBuf, w.lumaCandBuf = nil, nil, nil
	w.mvCost = [2][]int32{}
	if cc.aboveLevel[0] == nil || cc.leftLevel[0] == nil {
		cc.alloc(fe.miCols, fe.miRows)
		acc.alloc(fe.miCols, fe.miRows)
	}
	w.cc, w.acc = cc, acc
	w.snaps = snaps
	w.blocks, w.txbs, w.coefs = blocks, txbs, coefs
	w.mvp.grid = &w.grid
	w.workers = nil
	w.rowWorkerPool = rowPool
	w.segScr = segScr
}

func (fe *frameEnc[P]) searchTiles(fp *frameParams, frameCDF *CDFContext) {
	n := fp.tileCols * fp.tileRows
	threads := fe.threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	rowThreads := 1
	if threads > n {
		rowThreads = threads / n
		threads = n
	}
	if threads <= 1 {
		for t := 0; t < n; t++ {
			fe.searchTile(fp, t/fp.tileCols, t%fp.tileCols, frameCDF, rowThreads)
		}
		return
	}
	if false {
		for t := 0; t < n; t++ {
			fe.searchTile(fp, t/fp.tileCols, t%fp.tileCols, frameCDF, 1)
		}
		return
	}
	for len(fe.workers) < threads {
		fe.workers = append(fe.workers, &frameEnc[P]{})
	}
	results := make([]tileResult, n)
	var wg sync.WaitGroup
	next := make(chan int, n)
	for t := 0; t < n; t++ {
		next <- t
	}
	close(next)
	for i := 0; i < threads; i++ {
		w := fe.workers[i]
		fe.syncWorker(w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range next {
				w.blocks, w.txbs, w.coefs = w.blocks[:0], w.txbs[:0], w.coefs[:0]
				w.searchTile(fp, t/fp.tileCols, t%fp.tileCols, frameCDF, rowThreads)
				results[t] = tileResult{
					blocks: append([]blockInfo(nil), w.blocks...),
					txbs:   append([]txbInfo(nil), w.txbs...),
					coefs:  append([]int32(nil), w.coefs...),
				}
			}
		}()
	}
	wg.Wait()
	fe.mergeResults(results)
}

func (fe *frameEnc[P]) setThreads(n int) { fe.threads = n }

// setTokens shares a CPU token pool between concurrently encoded frames:
// every SB search holds one token, so frames running together split the
// machine dynamically (nil: unlimited).
func (fe *frameEnc[P]) setTokens(t chan struct{}) { fe.tokens = t }
