package entropy

import (
	"math/rand"
	"testing"
)

func benchSymbols(b *testing.B, n int) {
	data := make([]byte, 1<<16)
	rand.New(rand.NewSource(1)).Read(data)
	cdf := make([]uint16, n+1)
	for i := 0; i < n-1; i++ {
		cdf[i] = uint16(32768 - (i+1)*32768/n)
	}
	var d Decoder
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%20000 == 0 {
			d.Init(data, false)
		}
		d.Symbol(cdf, n)
	}
}

func BenchmarkSymbol2(b *testing.B)  { benchSymbols(b, 2) }
func BenchmarkSymbol4(b *testing.B)  { benchSymbols(b, 4) }
func BenchmarkSymbol8(b *testing.B)  { benchSymbols(b, 8) }
func BenchmarkSymbol16(b *testing.B) { benchSymbols(b, 16) }

func BenchmarkSymbol4Unrolled(b *testing.B) {
	data := make([]byte, 1<<16)
	rand.New(rand.NewSource(1)).Read(data)
	var cdf [5]uint16
	for i := 0; i < 3; i++ {
		cdf[i] = uint16(32768 - (i+1)*32768/4)
	}
	var d Decoder
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%20000 == 0 {
			d.Init(data, false)
		}
		d.Symbol4(&cdf)
	}
}

func TestSymbol4Matches(t *testing.T) {
	data := make([]byte, 1<<14)
	rand.New(rand.NewSource(2)).Read(data)
	var a, b Decoder
	a.Init(data, false)
	b.Init(data, false)
	var c1 [5]uint16
	c2 := make([]uint16, 5)
	for i := 0; i < 3; i++ {
		c1[i] = uint16(32768 - (i+1)*32768/4)
		c2[i] = c1[i]
	}
	for i := 0; i < 50000; i++ {
		x, y := a.Symbol4(&c1), b.Symbol(c2, 4)
		if x != y || c1[0] != c2[0] || c1[4] != c2[4] {
			t.Fatalf("mismatch at %d: %d vs %d", i, x, y)
		}
	}
}
