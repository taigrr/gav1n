package encoder

import (
	"bytes"
	"testing"
)

// TestParallelStagesDeterministic checks that the job pipeline and the
// parallel CDEF / temporal filter / TPL paths produce the same bytes as the
// serial paths, across thread counts and several mini-GOPs.
func TestParallelStagesDeterministic(t *testing.T) {
	w, h := 256, 160
	base := synthPicture(w, h, 8, 1, 1, false, 7)
	enc := func(th int, pipeOff bool, serial int) []byte {
		pipelineOff, serialStages = pipeOff, serial
		defer func() { pipelineOff, serialStages = false, 0 }()
		e, err := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 100,
			GopSize: 4, Threads: th})
		if err != nil {
			t.Fatal(err)
		}
		var all []byte
		for i := 0; i < 11; i++ {
			tp := shiftedPicture(base, i, 2*i)
			pks, err := e.Encode(&tp.pic, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, pk := range pks {
				all = append(all, pk.Data...)
			}
		}
		pks, err := e.Flush()
		if err != nil {
			t.Fatal(err)
		}
		for _, pk := range pks {
			all = append(all, pk.Data...)
		}
		return all
	}
	ref := enc(1, true, 7)
	for _, c := range []struct {
		th      int
		pipeOff bool
		serial  int
	}{{4, true, 7}, {4, false, 0}, {8, false, 0}, {8, true, 0}} {
		if got := enc(c.th, c.pipeOff, c.serial); !bytes.Equal(got, ref) {
			t.Fatalf("threads %d pipeOff %v serial %d: %d bytes vs %d", c.th, c.pipeOff, c.serial, len(got), len(ref))
		}
	}
}
