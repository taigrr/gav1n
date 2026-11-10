package gav1n_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
)

// TestRejectInvalidStreams checks streams that libaom and dav1d reject
// (testdata/invalid) are reported as ErrInvalidBitstream.
//
// dec_lenient.ivf: tile data with garbage after the last symbol (the
// trailing bit / zero padding requirement of exit_symbol, spec 8.2.4).
func TestRejectInvalidStreams(t *testing.T) {
	paths, _ := filepath.Glob("testdata/invalid/*.ivf")
	if len(paths) == 0 {
		t.Skip("no invalid streams")
	}
	for _, p := range paths {
		for _, threads := range []int{1, 4} {
			got := decodeStream(t, p, gav1n.DecoderOptions{Threads: threads})
			if !errors.Is(got, gav1n.ErrInvalidBitstream) {
				t.Errorf("%s threads %d: got %v, want ErrInvalidBitstream", filepath.Base(p), threads, got)
			}
		}
	}
}

// decodeStream decodes an IVF file packet by packet, returning frames as
// they come, and reports the first error.
func decodeStream(t *testing.T, path string, opts gav1n.DecoderOptions) error {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := ivf.NewReader(f)
	if err != nil {
		return err
	}
	frames, _ := r.ReadAll()
	d, _ := gav1n.NewDecoder(opts)
	defer d.Close()
	drain := func() error {
		for {
			fo, err := d.NextFrame()
			if err != nil {
				if errors.Is(err, gav1n.ErrNeedMoreData) {
					return nil
				}
				return err
			}
			fo.Release()
		}
	}
	for _, fr := range frames {
		if err := d.Decode(fr.Data); err != nil {
			return err
		}
		if err := drain(); err != nil {
			return err
		}
	}
	if err := d.Flush(); err != nil {
		return err
	}
	return drain()
}

// TestLibaomInvalidFiles runs libaom's invalid file set (test/invalid_file_test.cc,
// testdata/libaom-invalid). Each .res file lists libaom's per packet result;
// a stream with any nonzero entry must be rejected as ErrInvalidBitstream,
// the others must decode cleanly. Per packet results are not compared:
// frames that are not shown report their errors later here than in libaom.
func TestLibaomInvalidFiles(t *testing.T) {
	paths, _ := filepath.Glob("testdata/libaom-invalid/*.ivf")
	if len(paths) == 0 {
		t.Skip("no libaom invalid files")
	}
	for _, p := range paths {
		res, _ := filepath.Glob(p + ".res*")
		if len(res) == 0 {
			t.Fatalf("%s: no .res file", p)
		}
		b, err := os.ReadFile(res[0])
		if err != nil {
			t.Fatal(err)
		}
		wantErr := false
		for _, v := range strings.Fields(string(b)) {
			wantErr = wantErr || v != "0"
		}
		for _, threads := range []int{1, 4} {
			got := decodeStream(t, p, gav1n.DecoderOptions{Threads: threads, Format: gav1n.FormatLowOverhead})
			switch {
			case wantErr && !errors.Is(got, gav1n.ErrInvalidBitstream):
				t.Errorf("%s threads %d: got %v, want ErrInvalidBitstream", filepath.Base(p), threads, got)
			case !wantErr && got != nil:
				t.Errorf("%s threads %d: got %v, want no error", filepath.Base(p), threads, got)
			}
		}
	}
}
