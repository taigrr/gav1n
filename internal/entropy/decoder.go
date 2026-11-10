// Package entropy implements the AV1 multi-symbol arithmetic decoder
// (spec section 8.2) and its matching encoder.
//
// CDFs are stored in inverted form relative to the specification: each
// probability entry holds 32768 - cdf[i]. For an alphabet of N symbols the
// array has N+1 entries: N-1 probabilities, a terminating zero, and the
// adaptation counter at index N. This removes a subtraction from the inner
// decode loop.
package entropy

import (
	"encoding/binary"
	"math/bits"
)

const (
	probShift = 6
	minProb   = 4
	winSize   = 64
)

// Decoder is the symbol decoder state for one tile.
type Decoder struct {
	buf            []byte
	pos            int
	dif            uint64
	rng            uint32
	cnt            int
	fill           int // window bits added by refills (SymbolMaxBits accounting)
	AllowCDFUpdate bool
}

// Init initialises the decoder over data (init_symbol).
func (d *Decoder) Init(data []byte, disableCDFUpdate bool) {
	d.buf = data
	d.pos = 0
	d.dif = 0
	d.rng = 0x8000
	d.cnt = -15
	d.fill = 0
	d.AllowCDFUpdate = !disableCDFUpdate
	d.refill()
}

func (d *Decoder) refill() {
	in := d.cnt
	c := winSize - d.cnt - 24
	dif := d.dif
	buf := d.buf
	pos := d.pos
	if pos+8 <= len(buf) {
		w := binary.BigEndian.Uint64(buf[pos:])
		k := (c >> 3) + 1
		x := ^w >> uint(64-8*k)
		d.dif = dif | x<<uint(c&7)
		c = (c & 7) - 8
		d.cnt = winSize - c - 24
		d.fill += d.cnt - in
		d.pos = pos + k
		return
	}
	for {
		if pos >= len(buf) {
			dif |= ^(^uint64(0xff) << uint(c))
			break
		}
		dif |= uint64(buf[pos]^0xff) << uint(c)
		pos++
		c -= 8
		if c < 0 {
			break
		}
	}
	d.dif = dif
	d.cnt = winSize - c - 24
	d.fill += d.cnt - in
	d.pos = pos
}

// BoolEqui decodes an equiprobable bit (read_bool).
func (d *Decoder) BoolEqui() int {
	r := d.rng
	dif := d.dif
	v := ((r >> 8) << 7) + minProb
	vw := uint64(v) << (winSize - 16)
	ret := uint32(0)
	if dif >= vw {
		ret = 1
		dif -= vw
		v = r - v
	}
	{
		// renormalize (inlined by hand: hot path, over the inline budget)
		rn := v
		sh := uint(bits.LeadingZeros32(rn)-16) & 15
		old := d.cnt
		d.rng = rn << sh
		d.cnt = old - int(sh)
		d.dif = (dif) << sh
		if uint(old) < sh {
			d.refill()
		}
	}
	if traceEnabled && Trace != nil {
		Trace(int(ret^1), d.rng, -1)
	}
	return int(ret ^ 1)
}

// boolF decodes a bit with inverted probability f.
func (d *Decoder) boolF(f uint32) int {
	r := d.rng
	dif := d.dif
	v := ((r>>8)*(f>>probShift))>>(7-probShift) + minProb
	vw := uint64(v) << (winSize - 16)
	ret := uint32(0)
	if dif >= vw {
		ret = 1
		dif -= vw
		v = r - v
	}
	{
		// renormalize (inlined by hand: hot path, over the inline budget)
		rn := v
		sh := uint(bits.LeadingZeros32(rn)-16) & 15
		old := d.cnt
		d.rng = rn << sh
		d.cnt = old - int(sh)
		d.dif = (dif) << sh
		if uint(old) < sh {
			d.refill()
		}
	}
	if traceEnabled && Trace != nil {
		Trace(int(ret^1), d.rng, -1)
	}
	return int(ret ^ 1)
}

// BoolInv decodes a non-adaptive bit whose inverted probability of 0 is f
// (f = 32768 - spec cdf[0]).
func (d *Decoder) BoolInv(f uint32) int { return d.boolF(f) }

// Bool decodes an adaptive binary symbol with cdf of length 3.
func (d *Decoder) Bool(cdf []uint16) int {
	p := (*[3]uint16)(cdf[:3])
	r := d.rng
	dif := d.dif
	v := ((r>>8)*uint32(p[0]>>probShift))>>(7-probShift) + minProb
	vw := uint64(v) << (winSize - 16)
	bit := 1
	if dif >= vw {
		bit = 0
		dif -= vw
		v = r - v
	}
	{
		// renormalize (inlined by hand: hot path, over the inline budget)
		rn := v
		sh := uint(bits.LeadingZeros32(rn)-16) & 15
		old := d.cnt
		d.rng = rn << sh
		d.cnt = old - int(sh)
		d.dif = (dif) << sh
		if uint(old) < sh {
			d.refill()
		}
	}
	if traceEnabled && Trace != nil {
		Trace(bit, d.rng, -1)
	}
	if d.AllowCDFUpdate {
		count := uint32(p[2])
		rate := (4 + (count >> 4)) & 15
		up, dn := p[0]+((32768-p[0])>>rate), p[0]-(p[0]>>rate)
		if bit != 0 {
			dn = up
		}
		p[0] = dn
		if count < 32 {
			p[2] = uint16(count + 1)
		}
	}
	return bit
}

// Symbol decodes a symbol from an adaptive cdf with n symbols; cdf must have
// at least n+1 entries.
func (d *Decoder) Symbol(cdf []uint16, n int) int {
	switch n {
	case 2:
		return d.Bool(cdf)
	case 4:
		return d.Symbol4((*[5]uint16)(cdf[:5]))
	}
	return d.symbol(cdf, n)
}

func (d *Decoder) symbol(cdf []uint16, n int) int {
	var c0 uint16
	if traceEnabled {
		c0 = cdf[0]
	}
	ns := uint32(n - 1)
	probs := cdf[:ns:ns]
	cnt := &cdf[n]
	c := uint32(d.dif >> (winSize - 16))
	r := d.rng >> 8
	u := d.rng
	v := d.rng
	val := ns
	for i, p := range probs {
		u = v
		v = (r*uint32(p>>probShift))>>(7-probShift) + minProb*(ns-uint32(i))
		if c >= v {
			val = uint32(i)
			break
		}
	}
	if val == ns {
		u = v
		v = 0
	}
	{
		// renormalize (inlined by hand: hot path, over the inline budget)
		rn := u - v
		sh := uint(bits.LeadingZeros32(rn)-16) & 15
		old := d.cnt
		d.rng = rn << sh
		d.cnt = old - int(sh)
		d.dif = (d.dif - uint64(v)<<(winSize-16)) << sh
		if uint(old) < sh {
			d.refill()
		}
	}
	if traceEnabled && Trace != nil {
		Trace(int(val), d.rng, int(c0))
	}
	if d.AllowCDFUpdate {
		count := uint32(*cnt)
		rate := 4 + (count >> 4)
		if ns > 2 {
			rate++
		}
		lo := probs[:val]
		for i := range lo {
			lo[i] += (32768 - lo[i]) >> rate
		}
		hi := probs[val:]
		for i := range hi {
			hi[i] -= hi[i] >> rate
		}
		if count < 32 {
			*cnt = uint16(count + 1)
		}
	}
	return int(val)
}

// Literal reads n equiprobable bits MSB first (read_literal).
func (d *Decoder) Literal(n int) int {
	x := 0
	for i := 0; i < n; i++ {
		x = 2*x + d.BoolEqui()
	}
	return x
}

// Symbol4 decodes a symbol from a 4-symbol adaptive cdf (len >= 5); it is
// an unrolled Symbol(cdf, 4) used for coefficient levels.
func (d *Decoder) Symbol4(cdf *[5]uint16) int {
	dif := d.dif
	rng := d.rng
	c := uint32(dif >> (winSize - 16))
	r := rng >> 8
	u := rng
	var v uint32
	val := uint32(3)
	v0 := (r*uint32(cdf[0]>>probShift))>>(7-probShift) + 3*minProb
	if c >= v0 {
		val, v = 0, v0
	} else {
		v1 := (r*uint32(cdf[1]>>probShift))>>(7-probShift) + 2*minProb
		if c >= v1 {
			val, u, v = 1, v0, v1
		} else {
			v2 := (r*uint32(cdf[2]>>probShift))>>(7-probShift) + minProb
			if c >= v2 {
				val, u, v = 2, v1, v2
			} else {
				u, v = v2, 0
			}
		}
	}
	{
		// renormalize (inlined by hand: hot path, over the inline budget)
		rn := u - v
		sh := uint(bits.LeadingZeros32(rn)-16) & 15
		old := d.cnt
		d.rng = rn << sh
		d.cnt = old - int(sh)
		d.dif = (dif - uint64(v)<<(winSize-16)) << sh
		if uint(old) < sh {
			d.refill()
		}
	}
	if traceEnabled && Trace != nil {
		Trace(int(val), d.rng, int(cdf[0]))
	}
	if d.AllowCDFUpdate {
		count := uint32(cdf[4])
		rate := (5 + (count >> 4)) & 15
		// Entries below val move towards 32768, the rest towards 0; the
		// comparisons compile to conditional selects.
		a0, a1, a2 := cdf[0], cdf[1], cdf[2]
		u0, d0 := a0+((32768-a0)>>rate), a0-(a0>>rate)
		u1, d1 := a1+((32768-a1)>>rate), a1-(a1>>rate)
		u2, d2 := a2+((32768-a2)>>rate), a2-(a2>>rate)
		if val > 0 {
			d0 = u0
		}
		if val > 1 {
			d1 = u1
		}
		if val > 2 {
			d2 = u2
		}
		cdf[0], cdf[1], cdf[2] = d0, d1, d2
		if count < 32 {
			cdf[4] = uint16(count + 1)
		}
	}
	return int(val)
}

// Raw state access for callers that hand-inline symbol decoding in their
// hottest loops (keeping the window in registers across many symbols).

// State returns the decoder window state.
func (d *Decoder) State() (dif uint64, rng uint32, cnt int) { return d.dif, d.rng, d.cnt }

// SetState stores the decoder window state.
func (d *Decoder) SetState(dif uint64, rng uint32, cnt int) { d.dif, d.rng, d.cnt = dif, rng, cnt }

// Refill refills a caller-held window; cnt is the post-shift count.
func (d *Decoder) Refill(dif uint64, cnt int) (uint64, int) {
	d.dif, d.cnt = dif, cnt
	d.refill()
	return d.dif, d.cnt
}

// Overread reports whether the symbols decoded so far consumed more bits
// than the tile data holds: the exit_symbol requirement SymbolMaxBits >=
// -14 (spec 8.2.4) does not hold. libaom rejects such tiles ("Failed to
// decode tile data").
func (d *Decoder) Overread() bool {
	shifted := d.fill - d.cnt - 15
	return shifted > 8*len(d.buf)-1
}

// TrailingOK checks the exit_symbol requirements on the tile data after the
// last symbol (spec 8.2.4, libaom check_trailing_bits_after_symbol_coder):
// the bit following the consumed bits is 1 and every later bit of the tile
// is 0.
func (d *Decoder) TrailingOK() bool {
	if d.Overread() {
		return false
	}
	nb := d.fill - d.cnt - 15 + 1 // libaom aom_reader_tell
	nBytes := (nb + 7) >> 3
	last := d.buf[nBytes-1]
	pattern := byte(128 >> uint((nb-1)&7))
	if last&(2*pattern-1) != pattern {
		return false
	}
	for _, b := range d.buf[nBytes:] {
		if b != 0 {
			return false
		}
	}
	return true
}
