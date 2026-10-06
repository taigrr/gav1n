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
)

func main() {
	out := flag.String("o", "", "output file (.y4m or raw); empty = discard")
	cpuprof := flag.String("cpuprofile", "", "write CPU profile")
	noGrain := flag.Bool("nograin", false, "disable film grain synthesis")
	threads := flag.Int("threads", 0, "worker threads (0 = all CPUs)")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: gav1ndec [-o out.y4m] input.ivf")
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
	r, err := ivf.NewReader(bufio.NewReaderSize(in, 1<<20))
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
	dec, _ := gav1n.NewDecoder(gav1n.DecoderOptions{DisableFilmGrain: *noGrain, Threads: *threads})
	start := time.Now()
	n := 0
	headerDone := false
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
		fr, err := r.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			log.Fatal(err)
		}
		if err := dec.Decode(fr.Data); err != nil {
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
