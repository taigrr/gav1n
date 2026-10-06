package decoder

import (
	"sync"
	"sync/atomic"
)

// framePool recycles frame buffers. Frames are reference counted: the
// decoder holds one reference per reference slot and per pending output.
type framePool struct {
	mu   sync.Mutex
	free []*Frame
}

func (p *framePool) get(w, h, bitDepth, subX, subY, numPlanes int) *Frame {
	p.mu.Lock()
	for i := len(p.free) - 1; i >= 0; i-- {
		f := p.free[i]
		if f.Width == w && f.Height == h && f.BitDepth == bitDepth && f.SubX == subX && f.SubY == subY && f.NumPlanes == numPlanes {
			p.free[i] = p.free[len(p.free)-1]
			p.free = p.free[:len(p.free)-1]
			p.mu.Unlock()
			f.refs = 1
			f.pool = p
			return f
		}
	}
	p.mu.Unlock()
	f := newFrame(w, h, bitDepth, subX, subY, numPlanes)
	f.refs = 1
	f.pool = p
	return f
}

func (p *framePool) put(f *Frame) {
	p.mu.Lock()
	if len(p.free) < 48 {
		p.free = append(p.free, f)
	}
	p.mu.Unlock()
}

// Ref adds a reference to f.
func (f *Frame) Ref() {
	if f != nil {
		atomic.AddInt32(&f.refs, 1)
	}
}

var poolCheck func(d *Decoder, f *Frame)

// Unref drops a reference; the frame returns to its pool at zero.
func (f *Frame) Unref() {
	if f == nil {
		return
	}
	if atomic.AddInt32(&f.refs, -1) == 0 && f.pool != nil {
		f.pool.put(f)
	}
}

// allocFrame returns a frame from the decoder's pool with one reference.
func (d *Decoder) allocFrame(w, h, bitDepth, subX, subY, numPlanes int) *Frame {
	f := d.pool.get(w, h, bitDepth, subX, subY, numPlanes)
	if poolCheck != nil {
		poolCheck(d, f)
	}
	return f
}
