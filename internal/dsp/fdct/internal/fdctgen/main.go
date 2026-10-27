// Command fdctgen translates the butterfly 1D forward transforms of libaom
// (av1/encoder/av1_fwd_txfm1d.c) into Go: a literal line-by-line reference
// used by the tests, an SSA-form scalar kernel set and a vector kernel set.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type fn struct {
	name  string // e.g. fdct8
	size  int
	lines []string
}

var (
	reFunc   = regexp.MustCompile(`^void av1_(fdct\d+|fadst8|fadst16)\(`)
	reStep   = regexp.MustCompile(`^int32_t step\[(\d+)\];$`)
	reAlias  = regexp.MustCompile(`^(bf[01]) = (output|step);$`)
	reAssign = regexp.MustCompile(`^bf1\[(\d+)\] = (.*);$`)
	reRef    = regexp.MustCompile(`^(-?)(bf[01]|input)\[(\d+)\]$`)
	reHalf   = regexp.MustCompile(`^half_btf\((-?)cospi\[(\d+)\], (bf[01])\[(\d+)\], (-?)cospi\[(\d+)\], (bf[01])\[(\d+)\], cos_bit\)$`)
	reBin    = regexp.MustCompile(`^(-?(?:bf[01]|input)\[\d+\]) ([+-]) ((?:bf[01]|input)\[\d+\])$`)
)

func parse(path string) []fn {
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	var fns []fn
	var cur *fn
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := reFunc.FindStringSubmatch(line); m != nil {
			fns = append(fns, fn{name: m[1]})
			cur = &fns[len(fns)-1]
			continue
		}
		if cur == nil {
			continue
		}
		if line == "}" {
			cur = nil
			continue
		}
		if m := reStep.FindStringSubmatch(line); m != nil {
			cur.size, _ = strconv.Atoi(m[1])
		}
		cur.lines = append(cur.lines, line)
	}
	if err := sc.Err(); err != nil {
		log.Fatal(err)
	}
	return fns
}

func goName(n string) string { return strings.ToUpper(n[:1]) + n[1:] }

// emitRef writes a literal transcription: every statement of the C source
// maps to one Go statement (range checks and stage counters dropped).
func emitRef(b *bytes.Buffer, f fn) {
	fmt.Fprintf(b, "// ref%s transcribes av1_%s.\n", goName(f.name), f.name)
	fmt.Fprintf(b, "func ref%s(input, output []int32, cosBit int8) {\n", goName(f.name))
	fmt.Fprintf(b, "var cospi []int32\nvar bf0, bf1 []int32\nvar step [%d]int32\n_ = cospi\n", f.size)
	for _, l := range f.lines {
		switch {
		case strings.HasPrefix(l, "//"):
			b.WriteString(l + "\n")
		case l == "cospi = cospi_arr(cos_bit);":
			b.WriteString("cospi = cospiArr(cosBit)\n")
		case reAlias.MatchString(l):
			m := reAlias.FindStringSubmatch(l)
			if m[2] == "step" {
				fmt.Fprintf(b, "%s = step[:]\n", m[1])
			} else {
				fmt.Fprintf(b, "%s = output\n", m[1])
			}
		case reAssign.MatchString(l):
			s := strings.TrimSuffix(l, ";")
			s = strings.ReplaceAll(s, "half_btf(", "refHalfBtf(")
			s = strings.ReplaceAll(s, "cos_bit)", "cosBit)")
			b.WriteString(s + "\n")
		}
	}
	b.WriteString("}\n\n")
}

type ssaDef struct{ name, expr string }

type ssa struct {
	defs   []ssaDef
	n      int
	arr    map[string][]string // "input","output","step" -> current value names
	alias  map[string]string
	vector bool
	consts map[string]bool
}

func (s *ssa) ref(arr string, idx int) string {
	if arr != "input" {
		arr = s.alias[arr]
	}
	v := s.arr[arr][idx]
	if v == "" {
		log.Fatalf("undefined %s[%d]", arr, idx)
	}
	return v
}

func (s *ssa) kname(neg string, k string) string {
	n := "kp" + k
	if neg == "-" {
		n = "kn" + k
	}
	s.consts[neg+k] = true
	return n
}

func (s *ssa) expr(e string) string {
	if m := reRef.FindStringSubmatch(e); m != nil {
		i, _ := strconv.Atoi(m[3])
		v := s.ref(m[2], i)
		if m[1] == "" {
			return v
		}
		return s.def(s.neg(v))
	}
	if m := reHalf.FindStringSubmatch(e); m != nil {
		i0, _ := strconv.Atoi(m[4])
		i1, _ := strconv.Atoi(m[8])
		a, c := s.ref(m[3], i0), s.ref(m[7], i1)
		w0, w1 := s.kname(m[1], m[2]), s.kname(m[5], m[6])
		if s.vector {
			return s.def(fmt.Sprintf("sra(%s.Mul(%s).Add(%s.Mul(%s)).Add(rnd), sh)", a, w0, c, w1))
		}
		return s.def(fmt.Sprintf("halfBtf(%s, %s, %s, %s, bit)", w0, a, w1, c))
	}
	if m := reBin.FindStringSubmatch(e); m != nil {
		lhs := m[1]
		neg := strings.HasPrefix(lhs, "-")
		rm := reRef.FindStringSubmatch(strings.TrimPrefix(lhs, "-"))
		i, _ := strconv.Atoi(rm[3])
		a := s.ref(rm[2], i)
		rm = reRef.FindStringSubmatch(m[3])
		i, _ = strconv.Atoi(rm[3])
		c := s.ref(rm[2], i)
		switch {
		case !neg && m[2] == "+":
			return s.def(s.op(a, "+", c))
		case !neg && m[2] == "-":
			return s.def(s.op(a, "-", c))
		case neg && m[2] == "+":
			return s.def(s.op(c, "-", a))
		}
	}
	log.Fatalf("cannot parse %q", e)
	return ""
}

func (s *ssa) neg(v string) string {
	if s.vector {
		return "zero.Sub(" + v + ")"
	}
	return "-" + v
}

func (s *ssa) op(a, o, c string) string {
	if s.vector {
		if o == "+" {
			return a + ".Add(" + c + ")"
		}
		return a + ".Sub(" + c + ")"
	}
	return a + " " + o + " " + c
}

func (s *ssa) def(e string) string {
	s.n++
	v := fmt.Sprintf("v%d", s.n)
	s.defs = append(s.defs, ssaDef{v, e})
	return v
}

var reIdent = regexp.MustCompile(`\b(?:v|x|kp|kn)\d+\b`)

// emitSSA emits f in SSA form. 64-point transforms only produce their first
// 32 outputs (libaom zeroes the rest), and dead code is removed.
func emitSSA(out *bytes.Buffer, f fn, vector bool) {
	s := &ssa{arr: map[string][]string{}, alias: map[string]string{}, vector: vector, consts: map[string]bool{}}
	in := make([]string, f.size)
	for i := range in {
		in[i] = fmt.Sprintf("x%d", i)
	}
	s.arr["input"] = in
	s.arr["output"] = make([]string, f.size)
	s.arr["step"] = make([]string, f.size)
	for _, l := range f.lines {
		if m := reAlias.FindStringSubmatch(l); m != nil {
			s.alias[m[1]] = m[2]
			continue
		}
		if m := reAssign.FindStringSubmatch(l); m != nil {
			i, _ := strconv.Atoi(m[1])
			v := s.expr(m[2])
			s.arr[s.alias["bf1"]][i] = v
		}
	}
	nOut := min(f.size, 32)
	live := map[string]bool{}
	for _, v := range s.arr["output"][:nOut] {
		live[v] = true
	}
	for i := len(s.defs) - 1; i >= 0; i-- {
		if live[s.defs[i].name] {
			for _, id := range reIdent.FindAllString(s.defs[i].expr, -1) {
				live[id] = true
			}
		}
	}
	name := f.name
	if vector {
		fmt.Fprintf(out, "func %sV(t *[%d]vec, k *kvec) {\n", name, f.size)
		out.WriteString("var zero vec\n_ = zero\nrnd, sh := k.rnd, k.sh\n")
	} else {
		fmt.Fprintf(out, "func %s(t *[%d]int32, c *[64]int32, bit uint) {\n", name, f.size)
	}
	keys := make([]string, 0, len(s.consts))
	for k := range s.consts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		n := "kp" + strings.TrimPrefix(k, "-")
		e := "c[" + strings.TrimPrefix(k, "-") + "]"
		if strings.HasPrefix(k, "-") {
			n = "kn" + k[1:]
			e = "-" + e
		}
		if !live[n] {
			continue
		}
		if vector {
			v := "k.p[" + strings.TrimPrefix(k, "-") + "]"
			if strings.HasPrefix(k, "-") {
				v = "k.n[" + k[1:] + "]"
			}
			fmt.Fprintf(out, "%s := %s\n", n, v)
		} else {
			fmt.Fprintf(out, "%s := %s\n", n, e)
		}
	}
	for i := range f.size {
		if live[fmt.Sprintf("x%d", i)] {
			fmt.Fprintf(out, "x%d := t[%d]\n", i, i)
		}
	}
	for _, d := range s.defs {
		if live[d.name] {
			fmt.Fprintf(out, "%s := %s\n", d.name, d.expr)
		}
	}
	for i, v := range s.arr["output"][:nOut] {
		fmt.Fprintf(out, "t[%d] = %s\n", i, v)
	}
	out.WriteString("}\n\n")
}

func write(path string, b []byte) {
	src, err := format.Source(b)
	if err != nil {
		os.WriteFile(path, b, 0o644)
		log.Fatalf("%s: %v", path, err)
	}
	if err := os.WriteFile(path, src, 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	src := flag.String("src", "/tmp/ref/aom/av1/encoder/av1_fwd_txfm1d.c", "libaom av1_fwd_txfm1d.c")
	dir := flag.String("o", ".", "output directory")
	flag.Parse()
	fns := parse(*src)
	if len(fns) != 7 {
		log.Fatalf("expected 7 butterfly transforms, got %d", len(fns))
	}
	const hdr = "// Code generated by fdctgen from libaom av1_fwd_txfm1d.c; DO NOT EDIT.\n\n"

	var ref bytes.Buffer
	ref.WriteString(hdr + "package fdct\n\n")
	for _, f := range fns {
		emitRef(&ref, f)
	}
	write(filepath.Join(*dir, "ref1d_gen_test.go"), ref.Bytes())

	var sc bytes.Buffer
	sc.WriteString(hdr + "package fdct\n\n")
	for _, f := range fns {
		emitSSA(&sc, f, false)
	}
	write(filepath.Join(*dir, "kernels_gen.go"), sc.Bytes())

	var vc bytes.Buffer
	vc.WriteString(hdr + "//go:build goexperiment.simd && (amd64 || arm64)\n\npackage fdct\n\n")
	for _, f := range fns {
		emitSSA(&vc, f, true)
	}
	write(filepath.Join(*dir, "kernels_simd_gen.go"), vc.Bytes())
}
