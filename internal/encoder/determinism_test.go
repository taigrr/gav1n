package encoder

import (
	"bytes"
	"testing"
)

func TestTileThreadDeterministic(t *testing.T) {
	w, h := 512, 320
	base := synthPicture(w, h, 8, 1, 1, false, 21)
	var outs [][]byte
	for _, th := range []int{2, 8} {
		enc, _ := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 100,
			GopSize: 4, Threads: th, TileColsLog2: 1})
		var all []byte
		for i := 0; i < 6; i++ {
			tp := shiftedPicture(base, i, i)
			pks, _ := enc.Encode(&tp.pic, int64(i))
			for _, pk := range pks {
				all = append(all, pk.Data...)
			}
		}
		pks, _ := enc.Flush()
		for _, pk := range pks {
			all = append(all, pk.Data...)
		}
		outs = append(outs, all)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatalf("differs %d vs %d", len(outs[0]), len(outs[1]))
	}
}
