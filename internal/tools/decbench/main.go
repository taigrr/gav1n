// Command decbench decodes an IVF file with the internal decoder (no public
// API dependencies) for benchmarking and verification.
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime/pprof"
	"runtime/trace"
	"time"

	"github.com/taigrr/gav1n/internal/decoder"
	"github.com/taigrr/gav1n/ivf"
)

func main() {
	out := flag.String("o", "", "raw output")
	threads := flag.Int("threads", 0, "threads")
	fthreads := flag.Int("fthreads", 0, "frame threads")
	parseOnly := flag.Bool("parseonly", false, "skip reconstruction")
	prof := flag.String("cpuprofile", "", "cpu profile")
	tr := flag.String("trace", "", "execution trace")
	flag.Parse()
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	if *tr != "" {
		f, _ := os.Create(*tr)
		trace.Start(f)
		defer trace.Stop()
	}
	if *prof != "" {
		f, _ := os.Create(*prof)
		pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}
	r, err := ivf.NewReader(bytes.NewReader(data))
	if err != nil {
		log.Fatal(err)
	}
	var w *bufio.Writer
	if *out != "" {
		f, _ := os.Create(*out)
		defer f.Close()
		w = bufio.NewWriterSize(f, 4<<20)
		defer w.Flush()
	}
	d := decoder.New(decoder.Options{Threads: *threads, FrameThreads: *fthreads, ParseOnly: *parseOnly})
	n := 0
	emit := func() {
		for _, o := range d.Outputs() {
			f := o.Frame
			if o.ApplyGrain {
				g, err := decoder.ApplyFilmGrain(o)
				if err != nil {
					log.Fatal(err)
				}
				f = g
			}
			if w != nil {
				writeRaw(w, f)
			}
			o.Frame.Unref()
			n++
		}
		if err := d.Err(); err != nil {
			log.Fatal(err)
		}
	}
	start := time.Now()
	for {
		fr, err := r.Next()
		if err != nil {
			break
		}
		if err := d.Decode(fr.Data); err != nil {
			log.Fatal(err)
		}
		emit()
	}
	d.Drain()
	emit()
	el := time.Since(start)
	fmt.Fprintf(os.Stderr, "%d frames in %v (%.2f fps)\n", n, el, float64(n)/el.Seconds())
}

func writeRaw(w *bufio.Writer, f *decoder.Frame) {
	var buf []byte
	for p := 0; p < f.NumPlanes; p++ {
		pw, ph := f.Width, f.Height
		if p > 0 {
			pw, ph = (pw+f.SubX)>>f.SubX, (ph+f.SubY)>>f.SubY
		}
		for y := 0; y < ph; y++ {
			if f.BitDepth == 8 {
				w.Write(f.Pix8[p][y*f.Stride[p] : y*f.Stride[p]+pw])
			} else {
				buf = buf[:0]
				for _, v := range f.Pix16[p][y*f.Stride[p] : y*f.Stride[p]+pw] {
					buf = binary.LittleEndian.AppendUint16(buf, v)
				}
				w.Write(buf)
			}
		}
	}
}
