package gav1n

import "testing"

func TestScalabilityPublic(t *testing.T) {
	const w, h, n = 64, 64, 12
	for _, c := range []struct {
		mode   string
		counts []int
	}{{"L1T2", []int{12, 6}}, {"L1T3", []int{12, 6, 3}}, {"L2T1", []int{12, 12}}, {"L2T2", []int{12, 6, 12, 6}},
		{"L3T3", []int{12, 6, 3, 12, 6, 3, 12, 6, 3}}} {
		m, err := ParseScalabilityMode(c.mode)
		if err != nil {
			t.Fatal(err)
		}
		enc, err := NewEncoder(EncoderOptions{Width: w, Height: h, BitDepth: 8, Format: Chroma420, Speed: 9, Quality: 30, ScalabilityMode: m})
		if err != nil {
			t.Fatal(err)
		}
		var pkts []Packet
		for i := 0; i < n; i++ {
			p, err := enc.Encode(lstFrame(w, h, i))
			if err != nil {
				t.Fatal(err)
			}
			pkts = append(pkts, p...)
		}
		p, err := enc.Flush()
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p...)
		for op, want := range c.counts {
			dec, err := NewDecoder(DecoderOptions{OperatingPoint: op})
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, pk := range pkts {
				if err := dec.Decode(pk.Data); err != nil {
					t.Fatal(err)
				}
				drainFrames(t, dec, func(*Frame) { got++ })
			}
			if err := dec.Flush(); err != nil {
				t.Fatal(err)
			}
			drainFrames(t, dec, func(*Frame) { got++ })
			dec.Close()
			if got != want {
				t.Errorf("%s op %d: %d frames, want %d", c.mode, op, got, want)
			}
		}
	}
}
