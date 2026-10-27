// Command itxgen generates the straight-line 1D inverse transform kernels of
// package itx for the scalar backend and the archsimd backends.
//
// The kernels are derived symbolically from the butterfly description in the
// AV1 specification (section 7.13.2): array permutations become variable
// renames, so the emitted code only contains the arithmetic.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"sort"
	"strings"

	"github.com/taigrr/gav1n/internal/spec"
)

type backend struct {
	name     string // suffix for function names
	file     string
	header   string
	elem     string // element type
	vector   bool
	negShift bool   // NEON: shift right by a negated count vector (hoisted constant)
	bcast    string // broadcast function for constants
	needsCon map[int]bool
}

type emitter struct {
	be    *backend
	body  strings.Builder
	n     int
	names []string
}

func (e *emitter) fresh() string {
	e.n++
	return fmt.Sprintf("v%d", e.n)
}

func (e *emitter) assign(expr string) string {
	v := e.fresh()
	fmt.Fprintf(&e.body, "\t%s := %s\n", v, expr)
	return v
}

func (e *emitter) con(c int) string {
	if !e.be.vector {
		return fmt.Sprint(c)
	}
	e.be.needsCon[c] = true
	if c < 0 {
		return fmt.Sprintf("kn%d", -c)
	}
	return fmt.Sprintf("k%d", c)
}

func (e *emitter) mulc(a string, c int) string {
	if e.be.vector {
		return fmt.Sprintf("%s.Mul(%s)", a, e.con(c))
	}
	return fmt.Sprintf("%s*%d", a, c)
}

func (e *emitter) add(a, b string) string {
	if e.be.vector {
		return fmt.Sprintf("%s.Add(%s)", a, b)
	}
	return fmt.Sprintf("(%s + %s)", a, b)
}

func (e *emitter) sub(a, b string) string {
	if e.be.vector {
		return fmt.Sprintf("%s.Sub(%s)", a, b)
	}
	return fmt.Sprintf("(%s - %s)", a, b)
}

func (e *emitter) round12(x string) string {
	if e.be.vector {
		if e.be.negShift {
			return fmt.Sprintf("%s.Add(%s).Shift(%s)", x, e.con(2048), e.con(-12))
		}
		return fmt.Sprintf("%s.Add(%s).ShiftAllRight(12)", x, e.con(2048))
	}
	return fmt.Sprintf("(%s + 2048) >> 12", x)
}

func (e *emitter) clip(x string) string {
	if e.be.vector {
		return fmt.Sprintf("%s.Max(lo).Min(hi)", x)
	}
	return fmt.Sprintf("min(max(%s, lo), hi)", x)
}

func (e *emitter) neg(x string) string {
	if e.be.vector {
		return fmt.Sprintf("%s.Neg()", x)
	}
	return "-" + x
}

func (e *emitter) shl(x string, s int) string {
	if e.be.vector {
		return fmt.Sprintf("%s.ShiftAllLeft(%d)", x, s)
	}
	return fmt.Sprintf("%s << %d", x, s)
}

func cos128(angle int) int {
	a := angle & 255
	switch {
	case a <= 64:
		return int(spec.Cos128_Lookup[a])
	case a <= 128:
		return -int(spec.Cos128_Lookup[128-a])
	case a <= 192:
		return -int(spec.Cos128_Lookup[a-128])
	default:
		return int(spec.Cos128_Lookup[256-a])
	}
}

func sin128(angle int) int { return cos128(angle - 64) }

// rot returns Round2(a*ca + b*cb, 12), simplified for trivial constants.
func (e *emitter) rot(a string, ca int, b string, cb int) string {
	switch {
	case ca == 0 && cb == 0:
		return e.assign(e.mulc(a, 0))
	case cb == 0:
		return e.assign(e.round12(e.mulc(a, ca)))
	case ca == 0:
		return e.assign(e.round12(e.mulc(b, cb)))
	case ca == cb:
		return e.assign(e.round12(e.mulc(e.add(a, b), ca)))
	case ca == -cb:
		return e.assign(e.round12(e.mulc(e.sub(a, b), ca)))
	}
	return e.assign(e.round12(e.add(e.mulc(a, ca), e.mulc(b, cb))))
}

// B is the spec butterfly B(a, b, angle, flip).
func (e *emitter) B(a, b, angle int, flip bool) {
	c, s := cos128(angle), sin128(angle)
	ta, tb := e.names[a], e.names[b]
	x := e.rot(ta, c, tb, -s)
	y := e.rot(ta, s, tb, c)
	if flip {
		x, y = y, x
	}
	e.names[a], e.names[b] = x, y
}

// H is the spec Hadamard rotation H(a, b, flip).
func (e *emitter) H(a, b int, flip bool) {
	if flip {
		a, b = b, a
	}
	x, y := e.names[a], e.names[b]
	e.names[a] = e.assign(e.clip(e.add(x, y)))
	e.names[b] = e.assign(e.clip(e.sub(x, y)))
}

func brev(numBits, x int) int {
	t := 0
	for i := range numBits {
		bit := (x >> i) & 1
		t += bit << (numBits - 1 - i)
	}
	return t
}

func b2(x int) bool { return x != 0 }

func (e *emitter) dct(n int) {
	cp := append([]string(nil), e.names...)
	for i := range 1 << n {
		e.names[i] = cp[brev(n, i)]
	}
	if n == 6 {
		for i := range 16 {
			e.B(32+i, 63-i, 63-4*brev(4, i), false)
		}
	}
	if n >= 5 {
		for i := range 8 {
			e.B(16+i, 31-i, 6+(brev(3, 7-i)<<3), false)
		}
	}
	if n == 6 {
		for i := range 16 {
			e.H(32+i*2, 33+i*2, b2(i&1))
		}
	}
	if n >= 4 {
		for i := range 4 {
			e.B(8+i, 15-i, 12+(brev(2, 3-i)<<4), false)
		}
	}
	if n >= 5 {
		for i := range 8 {
			e.H(16+2*i, 17+2*i, b2(i&1))
		}
	}
	if n == 6 {
		for i := range 4 {
			for j := range 2 {
				e.B(62-i*4-j, 33+i*4+j, 60-16*brev(2, i)+64*j, true)
			}
		}
	}
	if n >= 3 {
		for i := range 2 {
			e.B(4+i, 7-i, 56-32*i, false)
		}
	}
	if n >= 4 {
		for i := range 4 {
			e.H(8+2*i, 9+2*i, b2(i&1))
		}
	}
	if n >= 5 {
		for i := range 2 {
			for j := range 2 {
				e.B(30-4*i-j, 17+4*i+j, 24+(j<<6)+((1-i)<<5), true)
			}
		}
	}
	if n == 6 {
		for i := range 8 {
			for j := range 2 {
				e.H(32+i*4+j, 35+i*4-j, b2(i&1))
			}
		}
	}
	for i := range 2 {
		e.B(2*i, 2*i+1, 32+16*i, b2(1-i))
	}
	if n >= 3 {
		for i := range 2 {
			e.H(4+2*i, 5+2*i, b2(i))
		}
	}
	if n >= 4 {
		for i := range 2 {
			e.B(14-i, 9+i, 48+64*i, true)
		}
	}
	if n >= 5 {
		for i := range 4 {
			for j := range 2 {
				e.H(16+4*i+j, 19+4*i-j, b2(i&1))
			}
		}
	}
	if n == 6 {
		for i := range 2 {
			for j := range 4 {
				e.B(61-i*8-j, 34+i*8+j, 56-i*32+(j>>1)*64, true)
			}
		}
	}
	for i := range 2 {
		e.H(i, 3-i, false)
	}
	if n >= 3 {
		e.B(6, 5, 32, true)
	}
	if n >= 4 {
		for i := range 2 {
			for j := range 2 {
				e.H(8+4*i+j, 11+4*i-j, b2(i))
			}
		}
	}
	if n >= 5 {
		for i := range 4 {
			e.B(29-i, 18+i, 48+(i>>1)*64, true)
		}
	}
	if n == 6 {
		for i := range 4 {
			for j := range 4 {
				e.H(32+8*i+j, 39+8*i-j, b2(i&1))
			}
		}
	}
	if n >= 3 {
		for i := range 4 {
			e.H(i, 7-i, false)
		}
	}
	if n >= 4 {
		for i := range 2 {
			e.B(13-i, 10+i, 32, true)
		}
	}
	if n >= 5 {
		for i := range 2 {
			for j := range 4 {
				e.H(16+i*8+j, 23+i*8-j, b2(i))
			}
		}
	}
	if n == 6 {
		for i := range 8 {
			a := 112
			if i < 4 {
				a = 48
			}
			e.B(59-i, 36+i, a, true)
		}
	}
	if n >= 4 {
		for i := range 8 {
			e.H(i, 15-i, false)
		}
	}
	if n >= 5 {
		for i := range 4 {
			e.B(27-i, 20+i, 32, true)
		}
	}
	if n == 6 {
		for i := range 8 {
			e.H(32+i, 47-i, false)
			e.H(48+i, 63-i, true)
		}
	}
	if n >= 5 {
		for i := range 16 {
			e.H(i, 31-i, false)
		}
	}
	if n == 6 {
		for i := range 8 {
			e.B(55-i, 40+i, 32, true)
		}
	}
	if n == 6 {
		for i := range 32 {
			e.H(i, 63-i, false)
		}
	}
}

func (e *emitter) adstInPerm(n int) {
	n0 := 1 << n
	cp := append([]string(nil), e.names...)
	for i := range n0 {
		idx := n0 - i - 1
		if i&1 != 0 {
			idx = i - 1
		}
		e.names[i] = cp[idx]
	}
}

func (e *emitter) adstOutPerm(n int) {
	n0 := 1 << n
	cp := append([]string(nil), e.names...)
	for i := range n0 {
		a := (i >> 3) & 1
		b := ((i >> 2) & 1) ^ ((i >> 3) & 1)
		c := ((i >> 1) & 1) ^ ((i >> 2) & 1)
		d := (i & 1) ^ ((i >> 1) & 1)
		idx := ((d << 3) | (c << 2) | (b << 1) | a) >> (4 - n)
		if i&1 != 0 {
			e.names[i] = e.assign(e.neg(cp[idx]))
		} else {
			e.names[i] = cp[idx]
		}
	}
}

func (e *emitter) adst4() {
	t := e.names
	s0 := e.assign(e.mulc(t[0], spec.SINPI_1_9))
	s1 := e.assign(e.mulc(t[0], spec.SINPI_2_9))
	s2 := e.assign(e.mulc(t[1], spec.SINPI_3_9))
	s3 := e.assign(e.mulc(t[2], spec.SINPI_4_9))
	s4 := e.assign(e.mulc(t[2], spec.SINPI_1_9))
	s5 := e.assign(e.mulc(t[3], spec.SINPI_2_9))
	s6 := e.assign(e.mulc(t[3], spec.SINPI_4_9))
	a7 := e.assign(e.sub(t[0], t[2]))
	b7 := e.assign(e.add(a7, t[3]))
	s0 = e.assign(e.add(s0, s3))
	s1 = e.assign(e.sub(s1, s4))
	s3 = s2
	s2 = e.assign(e.mulc(b7, spec.SINPI_3_9))
	s0 = e.assign(e.add(s0, s5))
	s1 = e.assign(e.sub(s1, s6))
	x0 := e.assign(e.add(s0, s3))
	x1 := e.assign(e.add(s1, s3))
	x2 := s2
	x3 := e.assign(e.add(s0, s1))
	x3 = e.assign(e.sub(x3, s3))
	t[0] = e.assign(e.round12(x0))
	t[1] = e.assign(e.round12(x1))
	t[2] = e.assign(e.round12(x2))
	t[3] = e.assign(e.round12(x3))
}

func (e *emitter) adst8() {
	e.adstInPerm(3)
	for i := range 4 {
		e.B(2*i, 2*i+1, 60-16*i, true)
	}
	for i := range 4 {
		e.H(i, 4+i, false)
	}
	for i := range 2 {
		e.B(4+3*i, 5+i, 48-32*i, true)
	}
	for i := range 2 {
		for j := range 2 {
			e.H(4*j+i, 2+4*j+i, false)
		}
	}
	for i := range 2 {
		e.B(2+4*i, 3+4*i, 32, true)
	}
	e.adstOutPerm(3)
}

func (e *emitter) adst16() {
	e.adstInPerm(4)
	for i := range 8 {
		e.B(2*i, 2*i+1, 62-8*i, true)
	}
	for i := range 8 {
		e.H(i, 8+i, false)
	}
	for i := range 2 {
		e.B(8+2*i, 9+2*i, 56-32*i, true)
		e.B(13+2*i, 12+2*i, 8+32*i, true)
	}
	for i := range 4 {
		for j := range 2 {
			e.H(8*j+i, 4+8*j+i, false)
		}
	}
	for i := range 2 {
		for j := range 2 {
			e.B(4+8*j+3*i, 5+8*j+i, 48-32*i, true)
		}
	}
	for i := range 2 {
		for j := range 4 {
			e.H(4*j+i, 2+4*j+i, false)
		}
	}
	for i := range 4 {
		e.B(2+4*i, 3+4*i, 32, true)
	}
	e.adstOutPerm(4)
}

func (e *emitter) identity(n int) {
	for i := range 1 << n {
		t := e.names[i]
		switch n {
		case 2:
			e.names[i] = e.assign(e.round12(e.mulc(t, 5793)))
		case 3:
			e.names[i] = e.assign(e.shl(t, 1))
		case 4:
			e.names[i] = e.assign(e.round12(e.mulc(t, 11586)))
		case 5:
			e.names[i] = e.assign(e.shl(t, 2))
		}
	}
}

type kernel struct {
	kind string
	n    int
	fn   func(e *emitter)
	clip bool
}

func kernels() []kernel {
	var ks []kernel
	for n := 2; n <= 6; n++ {
		ks = append(ks, kernel{"dct", n, func(e *emitter) { e.dct(n) }, true})
	}
	ks = append(ks,
		kernel{"adst", 2, func(e *emitter) { e.adst4() }, false},
		kernel{"adst", 3, func(e *emitter) { e.adst8() }, true},
		kernel{"adst", 4, func(e *emitter) { e.adst16() }, true},
	)
	for n := 2; n <= 5; n++ {
		ks = append(ks, kernel{"identity", n, func(e *emitter) { e.identity(n) }, false})
	}
	return ks
}

func gen(be *backend) []byte {
	var out bytes.Buffer
	out.WriteString("// Code generated by itxgen; DO NOT EDIT.\n\n")
	out.WriteString(be.header)
	var names []string
	for _, k := range kernels() {
		be.needsCon = map[int]bool{}
		e := &emitter{be: be}
		size := 1 << k.n
		for i := range size {
			e.names = append(e.names, e.assign(fmt.Sprintf("t[%d]", i)))
		}
		for len(e.names) < 64 {
			e.names = append(e.names, "")
		}
		k.fn(e)
		fname := fmt.Sprintf("%s%d%s", k.kind, size, be.name)
		names = append(names, fname)
		fmt.Fprintf(&out, "func %s(t *[64]%s, lo, hi %s) {\n", fname, be.elem, be.elem)
		if !k.clip {
			out.WriteString("\t_, _ = lo, hi\n")
		}
		var cs []int
		for c := range be.needsCon {
			cs = append(cs, c)
		}
		sort.Ints(cs)
		for _, c := range cs {
			fmt.Fprintf(&out, "\t%s := %s(%d)\n", e.con(c), be.bcast, c)
		}
		out.WriteString(e.body.String())
		for i := range size {
			fmt.Fprintf(&out, "\tt[%d] = %s\n", i, e.names[i])
		}
		out.WriteString("}\n\n")
	}
	// Dispatch tables indexed by [kind][log2n].
	fmt.Fprintf(&out, "var kernels%s = [3][7]func(t *[64]%s, lo, hi %s){\n", be.name, be.elem, be.elem)
	for ki, kind := range []string{"dct", "adst", "identity"} {
		fmt.Fprintf(&out, "\t%d: {", ki)
		for n := 2; n <= 6; n++ {
			fn := fmt.Sprintf("%s%d%s", kind, 1<<n, be.name)
			for _, x := range names {
				if x == fn {
					fmt.Fprintf(&out, "%d: %s, ", n, fn)
				}
			}
		}
		out.WriteString("},\n")
	}
	out.WriteString("}\n")
	src, err := format.Source(out.Bytes())
	if err != nil {
		log.Fatalf("%s: %v\n%s", be.file, err, out.Bytes())
	}
	return src
}

func main() {
	dir := flag.String("o", ".", "output directory")
	flag.Parse()
	bes := []*backend{
		{name: "", file: "kernels_gen.go", elem: "int",
			header: "package itx\n\n"},
		{name: "V4", file: "kernels_gen_arm64.go", elem: "archsimd.Int32x4", vector: true, negShift: true,
			bcast:  "archsimd.BroadcastInt32x4",
			header: "//go:build goexperiment.simd\n\npackage itx\n\nimport \"simd/archsimd\"\n\n"},
		{name: "V8", file: "kernels_gen_amd64.go", elem: "archsimd.Int32x8", vector: true,
			bcast:  "archsimd.BroadcastInt32x8",
			header: "//go:build goexperiment.simd\n\npackage itx\n\nimport \"simd/archsimd\"\n\n"},
	}
	for _, be := range bes {
		if err := os.WriteFile(*dir+"/"+be.file, gen(be), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
