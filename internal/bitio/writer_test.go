package bitio

import (
	"math/rand/v2"
	"testing"
)

func TestWriterRoundTrip(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	type rec struct{ kind, v, n int }
	var recs []rec
	w := NewWriter()
	for i := 0; i < 5000; i++ {
		r := rec{kind: rnd.IntN(5)}
		switch r.kind {
		case 0:
			r.n = 1 + rnd.IntN(32)
			r.v = int(rnd.Uint64() & (1<<uint(r.n) - 1))
			w.F(r.v, r.n)
		case 1:
			r.v = rnd.IntN(100000)
			w.UVLC(uint32(r.v))
		case 2:
			r.n = 2 + rnd.IntN(16)
			r.v = rnd.IntN(1<<uint(r.n-1)) - 1<<uint(r.n-2)
			w.SU(r.v, r.n)
		case 3:
			r.n = 1 + rnd.IntN(1000)
			r.v = rnd.IntN(r.n)
			w.NS(r.v, r.n)
		case 4:
			r.v = rnd.IntN(1 << 30)
			w.LEB128(uint64(r.v))
		}
		recs = append(recs, r)
	}
	rd := NewReader(w.Bytes())
	for i, r := range recs {
		var got int
		switch r.kind {
		case 0:
			got = rd.F(r.n)
		case 1:
			got = int(rd.UVLC())
		case 2:
			got = rd.SU(r.n)
		case 3:
			got = rd.NS(r.n)
		case 4:
			got = int(rd.LEB128())
		}
		if got != r.v {
			t.Fatalf("rec %d kind %d: got %d want %d", i, r.kind, got, r.v)
		}
	}
	b := AppendLEB128(nil, 5, 4)
	if v, n := ReadLEB128(b); v != 5 || n != 4 {
		t.Fatal("leb128 padded")
	}
}
