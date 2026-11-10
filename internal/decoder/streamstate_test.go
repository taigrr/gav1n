package decoder

import (
	"errors"
	"os"
	"testing"

	"github.com/taigrr/gav1n/ivf"
	"github.com/taigrr/gav1n/obu"
)

func readTUs(t *testing.T, path string) [][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := ivf.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	tus := make([][]byte, len(frames))
	for i, fr := range frames {
		tus[i] = fr.Data
	}
	return tus
}

// splitTU returns the OBUs of a temporal unit up to and including the
// sequence header, and the rest.
func splitTU(t *testing.T, tu []byte) (head, rest []byte) {
	t.Helper()
	obus, err := obu.Split(tu)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range obus {
		if o.Header.Type == obu.TypeTemporalDelimiter || o.Header.Type == obu.TypeSequenceHeader {
			head = o.Append(head)
		} else {
			rest = o.Append(rest)
		}
	}
	return head, rest
}

func decodeTU(d *Decoder, tu []byte) error {
	if err := d.Decode(tu); err != nil {
		return err
	}
	err := d.Drain()
	for _, o := range d.Outputs() {
		o.Frame.Unref()
	}
	return err
}

func wantInvalid(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("%s: got %v, want ErrInvalid", what, err)
	}
}

func TestStreamStateChecks(t *testing.T) {
	a := readTUs(t, "../../testdata/gen/gen-8bit-420.ivf")
	b := readTUs(t, "../../testdata/gen/gen-8bit-444-p1.ivf")
	if len(a) < 3 || len(b) < 1 {
		t.Fatal("short test streams")
	}
	headA, _ := splitTU(t, a[0])
	headB, _ := splitTU(t, b[0])
	_, interA := splitTU(t, a[1])
	opts := Options{Threads: 1, FrameThreads: 1}

	t.Run("resync at start", func(t *testing.T) {
		d := New(opts)
		wantInvalid(t, "inter frame first", decodeTU(d, append(append([]byte{}, headA...), interA...)))
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatalf("key frame after error: %v", err)
		}
		if err := decodeTU(d, a[1]); err != nil {
			t.Fatalf("inter frame after resync: %v", err)
		}
	})
	t.Run("resync after error", func(t *testing.T) {
		d := New(opts)
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatal(err)
		}
		wantInvalid(t, "missing obu_size", decodeTU(d, []byte{0x10}))
		wantInvalid(t, "inter frame after error", decodeTU(d, a[1]))
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatalf("key frame after error: %v", err)
		}
	})
	t.Run("sequence change", func(t *testing.T) {
		d := New(opts)
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatal(err)
		}
		wantInvalid(t, "changed sequence without key frame", decodeTU(d, append(append([]byte{}, headB...), interA...)))
		d = New(opts)
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatal(err)
		}
		if err := decodeTU(d, b[0]); err != nil {
			t.Fatalf("changed sequence with key frame: %v", err)
		}
		d = New(opts)
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatal(err)
		}
		if err := decodeTU(d, append(append([]byte{}, headA...), interA...)); err != nil {
			t.Fatalf("repeated sequence header: %v", err)
		}
	})
	t.Run("temporal delimiter inside frame", func(t *testing.T) {
		d := New(opts)
		if err := decodeTU(d, a[0]); err != nil {
			t.Fatal(err)
		}
		d.seenFrameHeader = true
		wantInvalid(t, "TD inside frame", d.Decode([]byte{0x12, 0x00}))
	})
	t.Run("zero padding", func(t *testing.T) {
		d := New(opts)
		if err := decodeTU(d, append(append([]byte{}, a[0]...), 0, 0, 0)); err != nil {
			t.Fatalf("zero bytes after a frame: %v", err)
		}
		wantInvalid(t, "zero byte before a frame", decodeTU(New(opts), append([]byte{0}, a[0]...)))
	})
	t.Run("reserved OBU", func(t *testing.T) {
		d := New(opts)
		if err := decodeTU(d, append(append([]byte{}, a[0]...), 0x4a, 0x01, 0x80)); err != nil {
			t.Fatalf("reserved OBU with trailing bits: %v", err)
		}
		wantInvalid(t, "reserved OBU of zeros", decodeTU(d, append(append([]byte{}, a[1]...), 0x4a, 0x01, 0x00)))
	})
}
