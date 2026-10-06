package obu

import (
	"bytes"
	"crypto/md5"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n/ivf"
)

func TestLeb128(t *testing.T) {
	for _, v := range []uint64{0, 1, 127, 128, 300, 16383, 16384, 1<<32 - 1} {
		b := AppendLeb128(nil, v)
		if len(b) != Leb128Len(v) {
			t.Fatalf("len %d want %d", len(b), Leb128Len(v))
		}
		got, n, err := ReadLeb128(b)
		if err != nil || got != v || n != len(b) {
			t.Fatalf("v=%d got %d n=%d err=%v", v, got, n, err)
		}
	}
	// non-minimal encoding is valid
	if v, n, err := ReadLeb128([]byte{0x81, 0x80, 0x00}); err != nil || v != 1 || n != 3 {
		t.Fatalf("padded: %d %d %v", v, n, err)
	}
	if _, _, err := ReadLeb128([]byte{0x80}); err != ErrTruncated {
		t.Fatalf("want truncated, got %v", err)
	}
	if _, _, err := ReadLeb128(bytes.Repeat([]byte{0xff}, 9)); err != ErrLeb128 {
		t.Fatalf("want leb128 err, got %v", err)
	}
}

func TestHeader(t *testing.T) {
	h := Header{Type: TypeFrame, HasExtension: true, HasSize: true, TemporalID: 5, SpatialID: 2}
	b := h.AppendTo(nil)
	if len(b) != 2 {
		t.Fatal(len(b))
	}
	got, err := ParseHeader(b)
	if err != nil || got != h {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := ParseHeader([]byte{0x80}); err != ErrForbidden {
		t.Fatal(err)
	}
	if _, err := ParseHeader([]byte{0x34}); err != ErrTruncated {
		t.Fatal(err)
	}
}

func synthetic() []byte {
	var b []byte
	b = OBU{Header: Header{Type: TypeTemporalDelimiter}}.Append(b)
	b = OBU{Header: Header{Type: TypeSequenceHeader}, Payload: []byte{1, 2, 3}}.Append(b)
	b = OBU{Header: Header{Type: TypeFrameHeader}, Payload: []byte{4}}.Append(b)
	b = OBU{Header: Header{Type: TypeTileGroup}, Payload: bytes.Repeat([]byte{9}, 200)}.Append(b)
	b = OBU{Header: Header{Type: TypeMetadata}, Payload: []byte{5}}.Append(b)
	b = OBU{Header: Header{Type: TypeFrame, HasExtension: true, TemporalID: 1}, Payload: []byte{6, 7}}.Append(b)
	return b
}

func TestSplitAndGroup(t *testing.T) {
	obus, err := Split(synthetic())
	if err != nil {
		t.Fatal(err)
	}
	if len(obus) != 6 || obus[3].Header.Type != TypeTileGroup || len(obus[3].Payload) != 200 {
		t.Fatalf("bad split %+v", obus)
	}
	fus := groupFrameUnits(obus)
	if len(fus) != 2 || len(fus[0]) != 4 || len(fus[1]) != 2 || fus[1][0].Header.Type != TypeMetadata {
		t.Fatalf("bad grouping: %d units", len(fus))
	}
	if _, err := Split([]byte{0x10}); err != ErrNoSize {
		t.Fatalf("want ErrNoSize, got %v", err)
	}
	if _, err := Split([]byte{0x12, 5, 0}); err != ErrTruncated {
		t.Fatalf("want ErrTruncated, got %v", err)
	}
}

func TestAnnexBRoundTripSynthetic(t *testing.T) {
	tu := synthetic()
	ab, err := LowOverheadToAnnexB([][]byte{tu, tu})
	if err != nil {
		t.Fatal(err)
	}
	if Detect(ab) != FormatAnnexB || Detect(tu) != FormatLowOverhead {
		t.Fatalf("detect: %v %v", Detect(ab), Detect(tu))
	}
	back, err := AnnexBToLowOverhead(ab)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 2 || !bytes.Equal(back[0], tu) || !bytes.Equal(back[1], tu) {
		t.Fatal("round trip mismatch")
	}
	parsed, err := ParseAnnexB(ab)
	if err != nil || len(parsed) != 2 || len(parsed[0].FrameUnits) != 2 {
		t.Fatalf("parse: %v", err)
	}
	if Detect(nil) != FormatUnknown || Detect([]byte{0xff, 0xff}) != FormatUnknown {
		t.Fatal("garbage detected as valid")
	}
}

func readIVF(t *testing.T, path string) [][]byte {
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
	var out [][]byte
	for _, fr := range frames {
		out = append(out, fr.Data)
	}
	return out
}

func vectors(t *testing.T) []string {
	var all []string
	for _, d := range []string{"vectors", "gen"} {
		m, _ := filepath.Glob(filepath.Join("..", "testdata", d, "*.ivf"))
		all = append(all, m...)
	}
	if len(all) == 0 {
		t.Skip("no vectors")
	}
	return all
}

func normalize(tu []byte) []byte {
	obus, _ := Split(tu)
	var b []byte
	for _, o := range obus {
		b = o.Append(b)
	}
	return b
}

func TestAnnexBRoundTripVectors(t *testing.T) {
	for _, p := range vectors(t) {
		tus := readIVF(t, p)
		for i, tu := range tus {
			if _, err := Split(tu); err != nil {
				t.Fatalf("%s tu %d: %v", p, i, err)
			}
		}
		if Detect(tus[0]) != FormatLowOverhead {
			t.Errorf("%s: not detected as low-overhead", p)
		}
		ab, err := LowOverheadToAnnexB(tus)
		if err != nil {
			t.Fatal(err)
		}
		if Detect(ab) != FormatAnnexB {
			t.Errorf("%s: annexb not detected", p)
		}
		back, err := AnnexBToLowOverhead(ab)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for i := range tus {
			if !bytes.Equal(back[i], normalize(tus[i])) {
				t.Fatalf("%s: tu %d mismatch", p, i)
			}
		}
	}
}

// TestAnnexBAomdec checks that aomdec --annexb decodes our Annex B output to
// the same result as the original IVF.
func TestAnnexBAomdec(t *testing.T) {
	if _, err := exec.LookPath("aomdec"); err != nil {
		t.Skip("aomdec not found")
	}
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	for _, p := range vectors(t) {
		tus := readIVF(t, p)
		if len(tus) > 20 {
			tus = tus[:20]
		}
		ab, err := LowOverheadToAnnexB(tus)
		if err != nil {
			t.Fatal(err)
		}
		abPath := filepath.Join(dir, "x.obu")
		if err := os.WriteFile(abPath, ab, 0o644); err != nil {
			t.Fatal(err)
		}
		want, err := exec.Command("aomdec", "--rawvideo", "--md5", "--limit=20", p).Output()
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		got, err := exec.Command("aomdec", "--rawvideo", "--md5", "--annexb", abPath).Output()
		if err != nil {
			t.Fatalf("%s annexb: %v", p, err)
		}
		if md5.Sum(got) != md5.Sum(want) {
			t.Errorf("%s: annexb md5 %q want %q", p, got, want)
		}
	}
}
