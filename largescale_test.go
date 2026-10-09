package gav1n

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"testing"

	"github.com/taigrr/gav1n/ivf"
)

// See internal/decoder/largescale_test.go for how the stream was made; the
// hashes are libaom lightfield_tile_list_decoder output (YUV1D and YUV).
const (
	lstStream   = "testdata/largescale/lf256_tl.ivf"
	lstAnchors  = 4
	lstMD5Tiles = "662da4a35519dd0d0cc2104989ce4df8"
	lstMD5Frame = "c28889cc6014b082edf937a686048e99"
)

func hashFrame(h hash.Hash, f *Frame) {
	for p := 0; p < f.NumPlanes(); p++ {
		pl := &f.Planes[p]
		for y := 0; y < pl.Height; y++ {
			h.Write(pl.Pix8[y*pl.Stride : y*pl.Stride+pl.Width])
		}
	}
}

func openLST(t *testing.T) *ivf.Reader {
	t.Helper()
	in, err := os.Open(lstStream)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { in.Close() })
	r, err := ivf.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// drainFrames calls fn for every available frame and releases it.
func drainFrames(t *testing.T, dec *Decoder, fn func(*Frame)) {
	t.Helper()
	for {
		f, err := dec.NextFrame()
		if errors.Is(err, ErrNeedMoreData) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		fn(f)
		f.Release()
	}
}

func TestLargeScaleTilePublic(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  TileListOutput
		count int
		want  string
	}{
		{"tiles", TileListTiles, 51, lstMD5Tiles},
		{"frame", TileListFrame, 3, lstMD5Frame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := openLST(t)
			dec, err := NewDecoder(DecoderOptions{LargeScaleTile: true, AnchorFrames: lstAnchors, TileListOutput: tc.mode})
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			h := md5.New()
			outputs := 0
			for n := 0; ; n++ {
				pkt, err := r.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := dec.Decode(pkt.Data); err != nil {
					t.Fatalf("packet %d: %v", n, err)
				}
				if err := dec.Flush(); err != nil {
					t.Fatal(err)
				}
				drainFrames(t, dec, func(f *Frame) {
					if n > lstAnchors {
						hashFrame(h, f)
						outputs++
					}
				})
			}
			if outputs != tc.count {
				t.Fatalf("got %d outputs, want %d", outputs, tc.count)
			}
			if got := hex.EncodeToString(h.Sum(nil)); got != tc.want {
				t.Fatalf("md5 %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLargeScaleTileSetAnchorFrames(t *testing.T) {
	r := openLST(t)
	plain, _ := NewDecoder(DecoderOptions{})
	defer plain.Close()
	dec, _ := NewDecoder(DecoderOptions{LargeScaleTile: true, TileListOutput: TileListTiles})
	defer dec.Close()
	var anchors []*Frame
	h := md5.New()
	for n := 0; ; n++ {
		pkt, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if n < lstAnchors {
			if err := plain.Decode(pkt.Data); err != nil {
				t.Fatal(err)
			}
			plain.Flush()
			for {
				f, err := plain.NextFrame()
				if err != nil {
					break
				}
				anchors = append(anchors, f)
			}
			continue
		}
		if n == lstAnchors {
			if err := dec.SetAnchorFrames(anchors); err != nil {
				t.Fatal(err)
			}
			for _, f := range anchors {
				f.Release()
			}
			// The camera frame header needs the sequence header and the
			// references it was coded against, so feed the anchor TUs too.
			r2 := openLST(t)
			for i := 0; i < lstAnchors; i++ {
				p, _ := r2.Next()
				if err := dec.Decode(p.Data); err != nil {
					t.Fatal(err)
				}
			}
			dec.Flush()
			drainFrames(t, dec, func(*Frame) {})
		}
		if err := dec.Decode(pkt.Data); err != nil {
			t.Fatalf("packet %d: %v", n, err)
		}
		dec.Flush()
		drainFrames(t, dec, func(f *Frame) { hashFrame(h, f) })
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != lstMD5Tiles {
		t.Fatalf("md5 %s, want %s", got, lstMD5Tiles)
	}
	if err := dec.SetAnchorFrames([]*Frame{{}}); err == nil {
		t.Fatal("SetAnchorFrames accepted a frame not from a decoder")
	}
}
