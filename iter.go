package gav1n

import (
	"errors"
	"io"
	"iter"

	"github.com/taigrr/gav1n/ivf"
)

// Frames returns an iterator over the frames that are ready after the last
// Decode or Flush call. It stops when the decoder needs more data; any other
// error is yielded once, with a nil frame, and ends the iteration. Frames
// left unconsumed after breaking out of the loop stay queued for the next
// call. Release each yielded frame when done with it.
//
//	for f, err := range dec.Frames() {
//		if err != nil { ... }
//		use(f)
//		f.Release()
//	}
func (d *Decoder) Frames() iter.Seq2[*Frame, error] {
	return func(yield func(*Frame, error) bool) {
		for {
			f, err := d.NextFrame()
			if errors.Is(err, ErrNeedMoreData) {
				return
			}
			if !yield(f, err) || err != nil {
				return
			}
		}
	}
}

// DecodeIVF returns an iterator over every frame of the IVF stream read from
// r, in output order. It creates a decoder with opts, flushes it at end of
// stream and closes it when the iteration ends, including on break. The
// first error (from reading or decoding) is yielded once, with a nil frame,
// and ends the iteration. Release each yielded frame when done with it.
//
//	for f, err := range gav1n.DecodeIVF(file, gav1n.DecoderOptions{}) {
//		if err != nil { ... }
//		use(f)
//		f.Release()
//	}
func DecodeIVF(r io.Reader, opts DecoderOptions) iter.Seq2[*Frame, error] {
	return func(yield func(*Frame, error) bool) {
		ir, err := ivf.NewReader(r)
		if err != nil {
			yield(nil, err)
			return
		}
		dec, err := NewDecoder(opts)
		if err != nil {
			yield(nil, err)
			return
		}
		defer dec.Close()
		drain := func() bool {
			for f, err := range dec.Frames() {
				if !yield(f, err) || err != nil {
					return false
				}
			}
			return true
		}
		for tu, err := range ir.All() {
			if err == nil {
				err = dec.DecodePTS(tu.Data, tu.Timestamp)
			}
			if err != nil {
				yield(nil, err)
				return
			}
			if !drain() {
				return
			}
		}
		if err := dec.Flush(); err != nil {
			yield(nil, err)
			return
		}
		drain()
	}
}
