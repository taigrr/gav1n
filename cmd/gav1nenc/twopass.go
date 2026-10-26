package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"os"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/internal/y4m"
)

// runFirstPass collects first-pass statistics over the input file.
func runFirstPass(path string, opts gav1n.EncoderOptions, limit int) []byte {
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	yr, err := y4m.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		log.Fatal(err)
	}
	opts.Pass = 1
	enc, err := gav1n.NewEncoder(opts)
	if err != nil {
		log.Fatal(err)
	}
	defer enc.Close()
	var buf []byte
	for n := 0; limit == 0 || n < limit; n++ {
		buf, err = yr.ReadFrame(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		fr := frameFromY4M(yr.Header, opts.Format, buf)
		fr.PTS = int64(n)
		if _, err := enc.Encode(fr); err != nil {
			log.Fatal(err)
		}
	}
	if _, err := enc.Flush(); err != nil {
		log.Fatal(err)
	}
	return enc.FirstPassStats()
}
