// Command gav1ndec decodes an AV1 IVF/OBU file to Y4M or raw YUV.
package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"runtime/pprof"
	"time"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
	"github.com/taigrr/gav1n/obu"
)

type tuReader interface{ Next() ([]byte, error) }

type ivfTU struct{ r *ivf.Reader }

func (i ivfTU) Next() ([]byte, error) {
	f, err := i.r.Next()
	if err != nil {
		return nil, err
	}
	return f.Data, nil
}

// openInput sniffs the container: IVF, Annex B or raw low-overhead OBUs.
func openInput(br *bufio.Reader, format string) (tuReader, error) {
	head, _ := br.Peek(4096)
	if format == "auto" {
		switch {
		case len(head) >= 4 && string(head[:4]) == "DKIF":
			format = "ivf"
		case obu.Detect(head) == obu.FormatAnnexB:
			format = "annexb"
		case obu.Detect(head) == obu.FormatLowOverhead:
			format = "obu"
		default:
			return nil, errors.New("unrecognized input format")
		}
	}
	switch format {
	case "ivf":
		r, err := ivf.NewReader(br)
		if err != nil {
			return nil, err
		}
		return ivfTU{r}, nil
	case "annexb":
		return obu.NewAnnexBReader(br), nil
	case "obu":
		return obu.NewLowOverheadReader(br), nil
	}
	return nil, fmt.Errorf("unknown format %q", format)
}

func main() {
	out := flag.String("o", "", "output file (.y4m or raw); empty = discard")
	cpuprof := flag.String("cpuprofile", "", "write CPU profile")
	noGrain := flag.Bool("nograin", false, "disable film grain synthesis")
	threads := flag.Int("threads", 0, "worker threads (0 = all CPUs)")
	annexb := flag.Bool("annexb", false, "input is an Annex B bitstream (same as -format annexb)")
	format := flag.String("format", "auto", "input format: auto, ivf, annexb, obu (raw low-overhead)")
	largeScale := flag.Bool("largescale", false, "large scale tile decoding: decode tile list OBUs against anchor frames")
	anchors := flag.Int("anchors", 0, "with -largescale: number of leading frames that are anchor frames (0 = all frames before the camera frame header)")
	tileList := flag.String("tilelist", "frame", "with -largescale: tile list output, frame (one frame per tile list) or tiles (one frame per tile)")
	oppoint := flag.Int("oppoint", 0, "operating point to decode (0 = all layers)")
	allLayers := flag.Bool("all-layers", false, "output all spatial layers of each temporal unit")
	flag.Parse()
	tlOut := gav1n.TileListFrame
	switch *tileList {
	case "frame":
	case "tiles":
		tlOut = gav1n.TileListTiles
	default:
		log.Fatalf("unknown -tilelist %q", *tileList)
	}
	if *annexb {
		*format = "annexb"
	}
	if flag.NArg() != 1 {
		log.Fatal("usage: gav1ndec [-o out.y4m] input.{ivf,obu}")
	}
	if *cpuprof != "" {
		f, err := os.Create(*cpuprof)
		if err != nil {
			log.Fatal(err)
		}
		pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}
	in, err := os.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	defer in.Close()
	r, err := openInput(bufio.NewReaderSize(in, 1<<20), *format)
	if err != nil {
		log.Fatal(err)
	}
	var w *bufio.Writer
	y4m := false
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		w = bufio.NewWriterSize(f, 4<<20)
		defer w.Flush()
		y4m = len(*out) > 4 && (*out)[len(*out)-4:] == ".y4m"
	}
	dec, _ := gav1n.NewDecoder(gav1n.DecoderOptions{Format: gav1n.FormatLowOverhead, DisableFilmGrain: *noGrain, Threads: *threads,
		LargeScaleTile: *largeScale, AnchorFrames: *anchors, TileListOutput: tlOut,
		OperatingPoint: *oppoint, AllLayers: *allLayers})
	start := time.Now()
	n := 0
	headerDone := false
	var y4mW, y4mH int
	drain := func() {
		for {
			f, err := dec.NextFrame()
			if errors.Is(err, gav1n.ErrNeedMoreData) {
				return
			}
			if err != nil {
				log.Fatal(err)
			}
			if w != nil {
				if y4m && !headerDone {
					writeY4MHeader(w, f)
					headerDone = true
					y4mW, y4mH = f.Width, f.Height
				}
				if y4m && (f.Width != y4mW || f.Height != y4mH) {
					log.Fatalf("frame %d is %dx%d but the y4m stream is %dx%d; use raw output", n, f.Width, f.Height, y4mW, y4mH)
				}
				if y4m {
					w.WriteString("FRAME\n")
				}
				writeFrame(w, f)
			}
			f.Release()
			n++
		}
	}
	for {
		tu, err := r.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			log.Fatal(err)
		}
		if err := dec.Decode(tu); err != nil {
			log.Fatalf("frame %d: %v", n, err)
		}
		drain()
	}
	if err := dec.Flush(); err != nil {
		log.Fatal(err)
	}
	drain()
	el := time.Since(start)
	fmt.Fprintf(os.Stderr, "%d frames in %v (%.2f fps)\n", n, el, float64(n)/el.Seconds())
}

func writeY4MHeader(w io.Writer, f *gav1n.Frame) {
	cs := map[gav1n.ChromaFormat]string{gav1n.Chroma420: "420", gav1n.Chroma422: "422", gav1n.Chroma444: "444", gav1n.Chroma400: "mono"}[f.Format]
	if f.BitDepth > 8 {
		if f.Format == gav1n.Chroma400 {
			cs = fmt.Sprintf("mono%d", f.BitDepth)
		} else {
			cs = fmt.Sprintf("%sp%d", cs, f.BitDepth)
		}
	} else if f.Format == gav1n.Chroma420 {
		cs = "420jpeg"
	}
	fmt.Fprintf(w, "YUV4MPEG2 W%d H%d F30:1 Ip A1:1 C%s\n", f.Width, f.Height, cs)
}

func writeFrame(w *bufio.Writer, f *gav1n.Frame) {
	var buf []byte
	for p := 0; p < f.NumPlanes(); p++ {
		pl := &f.Planes[p]
		for y := 0; y < pl.Height; y++ {
			if f.BitDepth == 8 {
				w.Write(pl.Pix8[y*pl.Stride : y*pl.Stride+pl.Width])
			} else {
				buf = buf[:0]
				for _, v := range pl.Pix16[y*pl.Stride : y*pl.Stride+pl.Width] {
					buf = binary.LittleEndian.AppendUint16(buf, v)
				}
				w.Write(buf)
			}
		}
	}
}
