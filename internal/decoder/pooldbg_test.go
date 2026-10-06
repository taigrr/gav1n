package decoder

import "testing"

func TestPoolInvariant(t *testing.T) {
	poolCheck = func(d *Decoder, f *Frame) {
		for i := range d.refs {
			if d.refs[i].frame == f {
				panic("pool returned frame still in ref slot")
			}
		}
	}
	defer func() { poolCheck = nil }()
	_, err := decodeIVFFile(t, "av1-1-b8-05-mv.ivf")
	if err != nil {
		t.Fatal(err)
	}
}
