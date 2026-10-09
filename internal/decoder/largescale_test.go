package decoder

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"os"
	"testing"

	"github.com/taigrr/gav1n/ivf"
)

// lf256_tl.ivf was made with libaom's lightfield_encoder (16 synthetic
// 256x256 views, 4x4 light field, block size 2: 4 anchor frames) and
// lightfield_bitstream_parsing (3 tile lists of 10, 17 and 24 tiles). The
// expected hashes are lightfield_tile_list_decoder's output in YUV1D (0) and
// YUV (1) formats.
const (
	lstStream   = "../../testdata/largescale/lf256_tl.ivf"
	lstAnchors  = 4
	lstMD5Tiles = "662da4a35519dd0d0cc2104989ce4df8"
	lstMD5Frame = "c28889cc6014b082edf937a686048e99"
)

func decodeLST(t *testing.T, opts Options) (anchors, lists [][]byte) {
	t.Helper()
	data, err := os.ReadFile(lstStream)
	if err != nil {
		t.Skip(err)
	}
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	d := New(opts)
	n := 0
	for {
		pkt, err := r.Next()
		if err != nil {
			break
		}
		if err := d.Decode(pkt.Data); err != nil {
			t.Fatalf("packet %d: %v", n, err)
		}
		if n < lstAnchors {
			if err := d.Drain(); err != nil {
				t.Fatal(err)
			}
		}
		for _, o := range d.Outputs() {
			if n < lstAnchors {
				anchors = append(anchors, rawFrame(o.Frame))
			} else {
				lists = append(lists, rawFrame(o.Frame))
			}
			o.Frame.Unref()
		}
		n++
	}
	if err := d.Drain(); err != nil {
		t.Fatal(err)
	}
	if len(d.Outputs()) != 0 {
		t.Fatal("unexpected trailing outputs")
	}
	d.ResetLargeScale()
	return anchors, lists
}

func md5Of(frames [][]byte) string {
	h := md5.New()
	for _, f := range frames {
		h.Write(f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestLargeScaleTile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		opts  Options
		count int
		want  string
	}{
		{"tiles", Options{LargeScaleTile: true, TileListOutput: TileListTiles}, 51, lstMD5Tiles},
		{"frame", Options{LargeScaleTile: true}, 3, lstMD5Frame},
		{"frame-count", Options{LargeScaleTile: true, AnchorFrames: lstAnchors, Threads: 1}, 3, lstMD5Frame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			anchors, lists := decodeLST(t, tc.opts)
			if len(anchors) != lstAnchors {
				t.Fatalf("got %d anchor outputs, want %d", len(anchors), lstAnchors)
			}
			if len(lists) != tc.count {
				t.Fatalf("got %d outputs, want %d", len(lists), tc.count)
			}
			if got := md5Of(lists); got != tc.want {
				t.Fatalf("md5 %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLargeScaleTileExternalAnchors(t *testing.T) {
	data, err := os.ReadFile(lstStream)
	if err != nil {
		t.Skip(err)
	}
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Decode the anchors with a plain decoder, then hand them to a large
	// scale tile decoder that has only seen the same stream.
	plain := New(Options{})
	lst := New(Options{LargeScaleTile: true, TileListOutput: TileListTiles})
	var anchors []*Frame
	var lists [][]byte
	for n := 0; ; n++ {
		pkt, err := r.Next()
		if err != nil {
			break
		}
		if n < lstAnchors {
			if err := plain.Decode(pkt.Data); err != nil {
				t.Fatal(err)
			}
			if err := plain.Drain(); err != nil {
				t.Fatal(err)
			}
			for _, o := range plain.Outputs() {
				anchors = append(anchors, o.Frame)
			}
		}
		if n == lstAnchors {
			if err := lst.SetAnchorFrames(anchors); err != nil {
				t.Fatal(err)
			}
			for _, f := range anchors {
				f.Unref()
			}
		}
		if err := lst.Decode(pkt.Data); err != nil {
			t.Fatalf("packet %d: %v", n, err)
		}
		lst.Drain()
		for _, o := range lst.Outputs() {
			if n > lstAnchors {
				lists = append(lists, rawFrame(o.Frame))
			}
			o.Frame.Unref()
		}
	}
	if got := md5Of(lists); got != lstMD5Tiles {
		t.Fatalf("md5 %s, want %s", got, lstMD5Tiles)
	}
	lst.ResetLargeScale()
}

func TestTileListWithoutLargeScale(t *testing.T) {
	d := New(Options{})
	// tile list OBU: type 8, has_size, 4-byte header payload
	if err := d.Decode([]byte{8<<3 | 2, 4, 0, 0, 0, 0}); err != ErrUnsupported {
		t.Fatalf("got %v, want ErrUnsupported", err)
	}
}
