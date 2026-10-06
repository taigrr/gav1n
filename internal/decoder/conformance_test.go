package decoder

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/taigrr/gav1n/internal/conformance"
	"github.com/taigrr/gav1n/ivf"
)

func rawFrame(f *Frame) []byte {
	var out []byte
	for p := 0; p < f.NumPlanes; p++ {
		w, h := f.Width, f.Height
		if p > 0 {
			w, h = (w+f.SubX)>>f.SubX, (h+f.SubY)>>f.SubY
		}
		for y := 0; y < h; y++ {
			if f.BitDepth == 8 {
				out = append(out, f.Pix8[p][y*f.Stride[p]:y*f.Stride[p]+w]...)
			} else {
				row := f.Pix16[p][y*f.Stride[p] : y*f.Stride[p]+w]
				for _, v := range row {
					out = binary.LittleEndian.AppendUint16(out, v)
				}
			}
		}
	}
	return out
}

func decodeIVF(data []byte) (frames [][]byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	d := New(Options{})
	emit := func() error {
		for _, o := range d.Outputs() {
			f := o.Frame
			if o.ApplyGrain {
				g, err := ApplyFilmGrain(o)
				if err != nil {
					return err
				}
				f = g
			}
			frames = append(frames, rawFrame(f))
			o.Frame.Unref()
		}
		return d.Err()
	}
	for {
		fr, err := r.Next()
		if err != nil {
			break
		}
		if err := d.Decode(fr.Data); err != nil {
			return frames, err
		}
		if err := emit(); err != nil {
			return frames, err
		}
	}
	d.Drain()
	if err := emit(); err != nil {
		return frames, err
	}
	return frames, nil
}

func TestConformance(t *testing.T) {
	names, err := conformance.ListVectors()
	if err != nil {
		t.Skip(err)
	}
	filter := os.Getenv("GAV1N_VECTORS")
	for _, n := range names {
		if filter != "" && !strings.Contains(n, filter) {
			continue
		}
		t.Run(n, func(t *testing.T) {
			conformance.Compare(t, n, decodeIVF)
		})
	}
}

// TestDump decodes $GAV1N_DUMP_IN to $GAV1N_DUMP_OUT (raw planar) with
// filters skipped per $GAV1N_SKIP (bitmask) for debugging against dav1d.
func TestDump(t *testing.T) {
	in := os.Getenv("GAV1N_DUMP_IN")
	if in == "" {
		t.Skip()
	}
	data, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	skip := 0
	fmt.Sscan(os.Getenv("GAV1N_SKIP"), &skip)
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	d := New(Options{SkipFilters: skip})
	var out []byte
	for {
		fr, err := r.Next()
		if err != nil {
			break
		}
		if err := d.Decode(fr.Data); err != nil {
			t.Log(err)
			break
		}
		for _, o := range d.Outputs() {
			out = append(out, rawFrame(o.Frame)...)
			o.Frame.Unref()
		}
	}
	d.Drain()
	for _, o := range d.Outputs() {
		out = append(out, rawFrame(o.Frame)...)
		o.Frame.Unref()
	}
	os.WriteFile(os.Getenv("GAV1N_DUMP_OUT"), out, 0o644)
}

func decodeIVFFile(t *testing.T, name string) ([][]byte, error) {
	p, err := conformance.VectorPath(name)
	if err != nil {
		t.Skip(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Skip(err)
	}
	return decodeIVF(data)
}
