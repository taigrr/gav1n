package entropy

import "math/bits"

// Encoder is the multi-symbol arithmetic encoder matching Decoder. It is a
// transcription of libaom's od_ec_enc using the same inverted CDF layout and
// adaptation as Decoder.
type Encoder struct {
	precarry       []uint16
	low            uint64
	rng            uint32
	cnt            int
	AllowCDFUpdate bool
}

// Init resets the encoder. The precarry buffer is retained for reuse.
func (e *Encoder) Init(disableCDFUpdate bool) {
	e.precarry = e.precarry[:0]
	e.low = 0
	e.rng = 0x8000
	e.cnt = -9
	e.AllowCDFUpdate = !disableCDFUpdate
}

func (e *Encoder) normalize(low uint64, rng uint32) {
	c := e.cnt
	d := 15 - (31 - bits.LeadingZeros32(rng))
	s := c + d
	if s >= 0 {
		c += 16
		m := uint64(1)<<uint(c) - 1
		if s >= 8 {
			e.precarry = append(e.precarry, uint16(low>>uint(c)))
			low &= m
			c -= 8
			m >>= 8
		}
		e.precarry = append(e.precarry, uint16(low>>uint(c)))
		s = c + d - 24
		low &= m
	}
	e.low = low << uint(d)
	e.rng = rng << uint(d)
	e.cnt = s
}

// encodeQ15 codes symbol s whose inverted interval is [fh, fl) out of n
// symbols (od_ec_encode_q15). fl == 32768 for s == 0.
func (e *Encoder) encodeQ15(fl, fh uint32, s, n int) {
	l := e.low
	r := e.rng
	ns := uint32(n - 1)
	if fl < 32768 {
		u := ((r>>8)*(fl>>probShift))>>(7-probShift) + minProb*(ns-uint32(s-1))
		v := ((r>>8)*(fh>>probShift))>>(7-probShift) + minProb*(ns-uint32(s))
		l += uint64(r - u)
		r = u - v
	} else {
		r -= ((r>>8)*(fh>>probShift))>>(7-probShift) + minProb*(ns-uint32(s))
	}
	e.normalize(l, r)
}

// boolF codes bit with inverted probability f of a zero.
func (e *Encoder) boolF(bit int, f uint32) {
	l := e.low
	r := e.rng
	v := ((r>>8)*(f>>probShift))>>(7-probShift) + minProb
	if bit != 0 {
		l += uint64(r - v)
		r = v
	} else {
		r -= v
	}
	e.normalize(l, r)
}

// BoolEqui codes an equiprobable bit.
func (e *Encoder) BoolEqui(bit int) { e.boolF(bit, 16384) }

// BoolInv codes a non-adaptive bit (counterpart of Decoder.BoolInv).
func (e *Encoder) BoolInv(bit int, f uint32) { e.boolF(bit, f) }

// Literal writes n equiprobable bits MSB first.
func (e *Encoder) Literal(v, n int) {
	for i := n - 1; i >= 0; i-- {
		e.BoolEqui((v >> uint(i)) & 1)
	}
}

// Bool codes an adaptive binary symbol with a cdf of length 3.
func (e *Encoder) Bool(bit int, cdf []uint16) {
	_ = cdf[2]
	e.boolF(bit, uint32(cdf[0]))
	if e.AllowCDFUpdate {
		Update(cdf, bit, 2)
	}
}

// Symbol codes val from an adaptive cdf with n symbols.
func (e *Encoder) Symbol(val int, cdf []uint16, n int) {
	if n == 2 {
		e.Bool(val, cdf)
		return
	}
	_ = cdf[n]
	fl := uint32(32768)
	if val > 0 {
		fl = uint32(cdf[val-1])
	}
	e.encodeQ15(fl, uint32(cdf[val]), val, n)
	if e.AllowCDFUpdate {
		Update(cdf, val, n)
	}
}

// Update applies the symbol adaptation of the decoder to cdf.
func Update(cdf []uint16, val, n int) {
	count := uint32(cdf[n])
	rate := 4 + (count >> 4)
	ns := n - 1
	if n > 3 {
		rate++
	}
	i := 0
	for ; i < val; i++ {
		cdf[i] += (32768 - cdf[i]) >> rate
	}
	for ; i < ns; i++ {
		cdf[i] -= cdf[i] >> rate
	}
	if count < 32 {
		cdf[n] = uint16(count + 1)
	}
}

// Tell returns an upper bound of bits written so far (in 1/8 bit is not
// provided; whole bits only).
func (e *Encoder) Tell() int {
	return (len(e.precarry))*8 + e.cnt + 10
}

// Finish flushes the encoder and appends the coded bytes to dst
// (od_ec_enc_done).
func (e *Encoder) Finish(dst []byte) []byte {
	l := e.low
	c := e.cnt
	s := 10
	m := uint64(0x3FFF)
	ev := ((l + m) &^ m) | (m + 1)
	s += c
	if s > 0 {
		n := uint64(1)<<uint(c+16) - 1
		for {
			e.precarry = append(e.precarry, uint16(ev>>uint(c+16)))
			ev &= n
			s -= 8
			c -= 8
			n >>= 8
			if s <= 0 {
				break
			}
		}
	}
	start := len(dst)
	for range e.precarry {
		dst = append(dst, 0)
	}
	out := dst[start:]
	carry := uint32(0)
	for i := len(e.precarry) - 1; i >= 0; i-- {
		carry += uint32(e.precarry[i])
		out[i] = byte(carry)
		carry >>= 8
	}
	return dst
}
