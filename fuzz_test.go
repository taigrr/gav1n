package gav1n_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
)

// fuzzFrame joins temporal units with 2-byte little-endian length prefixes,
// the input format of FuzzDecode.
func fuzzFrame(tus [][]byte) []byte {
	var b []byte
	for _, tu := range tus {
		if len(tu) > 0xffff {
			continue
		}
		b = binary.LittleEndian.AppendUint16(b, uint16(len(tu)))
		b = append(b, tu...)
	}
	return b
}

func fuzzSplit(data []byte) [][]byte {
	var out [][]byte
	for len(data) >= 2 {
		n := int(binary.LittleEndian.Uint16(data))
		data = data[2:]
		n = min(n, len(data))
		out = append(out, data[:n])
		data = data[n:]
	}
	if len(data) > 0 {
		out = append(out, data)
	}
	return out
}

// fuzzSeeds returns the first temporal units of the smallest conformance
// vectors, libaom's invalid file set and a few encoder streams with
// assorted tools.
func fuzzSeeds(tb testing.TB) [][]byte {
	var seeds [][]byte
	paths, _ := filepath.Glob("testdata/vectors/*.ivf")
	type sized struct {
		p string
		n int64
	}
	var ps []sized
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			ps = append(ps, sized{p, st.Size()})
		}
	}
	sort.Slice(ps, func(a, b int) bool { return ps[a].n < ps[b].n })
	for _, s := range ps[:min(len(ps), 40)] {
		f, err := os.Open(s.p)
		if err != nil {
			continue
		}
		r, err := ivf.NewReader(f)
		if err == nil {
			frames, _ := r.ReadAll()
			var tus [][]byte
			for _, fr := range frames[:min(len(frames), 4)] {
				tus = append(tus, fr.Data)
			}
			seeds = append(seeds, fuzzFrame(tus))
		}
		f.Close()
	}
	invalid, _ := filepath.Glob("testdata/libaom-invalid/*.ivf")
	for _, p := range invalid {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		if r, err := ivf.NewReader(f); err == nil {
			frames, _ := r.ReadAll()
			var tus [][]byte
			for _, fr := range frames {
				tus = append(tus, fr.Data)
			}
			seeds = append(seeds, fuzzFrame(tus))
		}
		f.Close()
	}
	for _, o := range []gav1n.EncoderOptions{
		{Width: 48, Height: 32, Speed: 9, Quality: 40},
		{Width: 40, Height: 24, Speed: 9, Quality: 30, BitDepth: 10, Format: gav1n.Chroma444, GopSize: 4},
		{Width: 64, Height: 40, Speed: 9, Quality: 50, FilmGrain: true, ErrorResilient: true, LowDelay: true},
		{Width: 32, Height: 32, Speed: 9, Lossless: true},
	} {
		tus, err := encodeClip(o, 4)
		if err != nil {
			tb.Fatal(err)
		}
		seeds = append(seeds, fuzzFrame(tus))
	}
	return seeds
}

// encodeClip encodes n synthetic frames with the public API.
func encodeClip(o gav1n.EncoderOptions, n int) ([][]byte, error) {
	enc, err := gav1n.NewEncoder(o)
	if err != nil {
		return nil, err
	}
	var tus [][]byte
	for i := 0; i < n; i++ {
		bd := max(o.BitDepth, 8)
		pks, err := enc.Encode(synthFrame(o.Width, o.Height, bd, o.Format, i))
		if err != nil {
			return nil, err
		}
		for _, p := range pks {
			tus = append(tus, p.Data)
		}
	}
	pks, err := enc.Flush()
	if err != nil {
		return nil, err
	}
	for _, p := range pks {
		tus = append(tus, p.Data)
	}
	return tus, nil
}

// FuzzDecode feeds arbitrary data to the public decoder: it must only
// ever return errors (no panic, no hang, bounded memory via MaxPixels).
func FuzzDecode(f *testing.F) {
	for _, s := range fuzzSeeds(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, threads := range []int{1, 3} {
			d, err := gav1n.NewDecoder(gav1n.DecoderOptions{Threads: threads, MaxPixels: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			for _, tu := range fuzzSplit(data) {
				if err := d.Decode(tu); err != nil && !isDecodeError(err) {
					t.Fatalf("unexpected error type: %v", err)
				}
				drain(t, d)
				if time.Since(start) > 20*time.Second {
					t.Fatal("decode too slow")
				}
			}
			d.Flush()
			drain(t, d)
			d.Close()
		}
	})
}

func drain(t *testing.T, d *gav1n.Decoder) {
	for {
		fr, err := d.NextFrame()
		if err != nil {
			if !errors.Is(err, gav1n.ErrNeedMoreData) && !isDecodeError(err) {
				t.Fatalf("NextFrame: %v", err)
			}
			return
		}
		if fr.Width <= 0 || fr.Height <= 0 || fr.Width*fr.Height > 1<<20 {
			t.Fatalf("bad frame size %dx%d", fr.Width, fr.Height)
		}
		_ = fr.Image()
		fr.Release()
	}
}

func isDecodeError(err error) bool {
	return errors.Is(err, gav1n.ErrInvalidBitstream) || errors.Is(err, gav1n.ErrUnsupported) ||
		errors.Is(err, gav1n.ErrNeedMoreData)
}

// TestFuzzSeedsDecode runs the fuzz seeds through the fuzz body (regular
// test runs; the fuzzer itself runs with -fuzz=FuzzDecode).
func TestFuzzSeedsDecode(t *testing.T) {
	for _, s := range fuzzSeeds(t) {
		d, _ := gav1n.NewDecoder(gav1n.DecoderOptions{Threads: 2, MaxPixels: 1 << 20})
		for _, tu := range fuzzSplit(s) {
			if err := d.Decode(tu); err != nil && !isDecodeError(err) {
				t.Fatal(err)
			}
			drain(t, d)
		}
		d.Close()
	}
	_ = bytes.Equal
}
