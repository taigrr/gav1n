package decoder

import (
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/taigrr/gav1n/internal/conformance"
	"github.com/taigrr/gav1n/obu"
)

// decodeAnnexB decodes a complete Annex B bitstream, feeding one temporal
// unit (converted to low-overhead OBUs) per Decode call.
func decodeAnnexB(data []byte) (frames [][]byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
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
	for len(data) > 0 {
		tu, n, err := obu.ParseAnnexBTemporalUnit(data)
		if err != nil {
			return frames, err
		}
		data = data[n:]
		if err := d.Decode(tu.AppendLowOverhead(nil)); err != nil {
			return frames, err
		}
		if err := emit(); err != nil {
			return frames, err
		}
	}
	d.Drain()
	return frames, emit()
}

// TestConformanceAnnexB converts the SVC vectors (and, unless -short, every
// IVF vector) to Annex B and compares the Annex B decode with
// aomdec --annexb.
func TestConformanceAnnexB(t *testing.T) {
	names, err := conformance.ListVectors()
	if err != nil {
		t.Skip(err)
	}
	filter := os.Getenv("GAV1N_VECTORS")
	for _, n := range names {
		if filter != "" && !strings.Contains(n, filter) {
			continue
		}
		if testing.Short() && !strings.Contains(n, "-svc-") {
			continue
		}
		t.Run(n, func(t *testing.T) {
			ab, err := conformance.AnnexBVector(n)
			if err != nil {
				t.Skip(err)
			}
			conformance.Compare(t, ab, decodeAnnexB)
		})
	}
}

// TestAnnexBMatchesIVF checks that the Annex B decode of a converted vector
// is identical to the decode of the original IVF file.
func TestAnnexBMatchesIVF(t *testing.T) {
	names, err := conformance.ListVectors()
	if err != nil {
		t.Skip(err)
	}
	for _, n := range names {
		if !strings.Contains(n, "-svc-") && !strings.Contains(n, "b8-01-size-16x16") &&
			!strings.Contains(n, "b10-23-film_grain") {
			continue
		}
		t.Run(n, func(t *testing.T) {
			want, err := decodeIVFFile(t, n)
			if err != nil {
				t.Fatal(err)
			}
			ab, err := conformance.AnnexBVector(n)
			if err != nil {
				t.Skip(err)
			}
			data, err := os.ReadFile(ab)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeAnnexB(data)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) {
				t.Fatalf("got %d frames, want %d", len(got), len(want))
			}
			for i := range got {
				if string(got[i]) != string(want[i]) {
					t.Fatalf("frame %d differs", i)
				}
			}
		})
	}
}
