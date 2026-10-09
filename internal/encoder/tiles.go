package encoder

import (
	"runtime"
	"sync"
)

type tileResult struct {
	blocks []blockInfo
	txbs   []txbInfo
	coefs  []int32
}

// searchTile runs the RD search (and the CDF adapt pass) of one tile on fe.
func (fe *frameEnc[P]) searchTile(fp *frameParams, tr, tc int, frameCDF *CDFContext) {
	fe.setTile(fp, tr, tc)
	fe.cdf = *frameCDF
	if !fp.frameIsIntra {
		fe.buildMvCosts()
	}
	fe.cc.clearAbove()
	fe.acc.clearAbove()
	aw := sbWriter[P]{fe: fe, s: sink{}, cdf: &fe.cdf, cc: &fe.acc, cursor: len(fe.blocks)}
	for r := fe.grid.tileRow0; r < fe.grid.tileRow1; r += fe.sbSize4 {
		fe.cc.clearLeft()
		fe.acc.clearLeft()
		for c := fe.grid.tileCol0; c < fe.grid.tileCol1; c += fe.sbSize4 {
			fe.clearBlockDecoded(r, c)
			fe.searchPartition(r, c, fe.sbSize, 0)
			aw.writeSB(r, c)
		}
	}
}

// clone returns a worker sharing the frame data of fe but owning its search
// state.
func (fe *frameEnc[P]) syncWorker(w *frameEnc[P]) {
	cc, acc := w.cc, w.acc
	snaps := w.snaps
	blocks, txbs, coefs := w.blocks[:0], w.txbs[:0], w.coefs[:0]
	arena := w.stackArena
	*w = *fe
	w.stackArena, w.stackUsed = arena, 0
	w.candBuf, w.seenBuf = nil, nil
	w.mvCost = [2][]int32{}
	if cc.aboveLevel[0] == nil {
		cc.alloc(fe.miCols, fe.miRows)
		acc.alloc(fe.miCols, fe.miRows)
	}
	w.cc, w.acc = cc, acc
	w.snaps = snaps
	w.blocks, w.txbs, w.coefs = blocks, txbs, coefs
	w.mvp.grid = &w.grid
	w.workers = nil
}

func (fe *frameEnc[P]) searchTiles(fp *frameParams, frameCDF *CDFContext) {
	n := fp.tileCols * fp.tileRows
	threads := fe.threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	threads = min(threads, n)
	if threads <= 1 {
		for t := 0; t < n; t++ {
			fe.searchTile(fp, t/fp.tileCols, t%fp.tileCols, frameCDF)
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
				w.searchTile(fp, t/fp.tileCols, t%fp.tileCols, frameCDF)
				results[t] = tileResult{
					blocks: append([]blockInfo(nil), w.blocks...),
					txbs:   append([]txbInfo(nil), w.txbs...),
					coefs:  append([]int32(nil), w.coefs...),
				}
			}
		}()
	}
	wg.Wait()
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
