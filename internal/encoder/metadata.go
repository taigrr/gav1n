package encoder

import "github.com/taigrr/gav1n/internal/bitio"

const obuMetadata = 5

// noteMetadata records the metadata OBUs to send with display index d.
func (e *Encoder) noteMetadata(pic *Picture, d int) {
	if len(pic.Metadata) == 0 {
		return
	}
	if e.gop.meta == nil {
		e.gop.meta = map[int][][]byte{}
	}
	var c [][]byte
	for _, m := range pic.Metadata {
		c = append(c, append([]byte(nil), m...))
	}
	e.gop.meta[d] = c
}

// finishTU inserts the metadata OBUs of the frame shown by a temporal unit
// (and on key frames the stream-level Config.Metadata) after its temporal
// delimiter and sequence header.
func (e *Encoder) finishTU(tu []byte, d int, key bool) []byte {
	fm := e.gop.meta[d]
	delete(e.gop.meta, d)
	if len(fm) == 0 && (!key || len(e.cfg.Metadata) == 0) {
		return tu
	}
	pos := 0
	for pos < len(tu) {
		typ := int(tu[pos]>>3) & 15
		if typ != obuTemporalDelimiter && typ != obuSequenceHeader {
			break
		}
		p := pos + 1
		if tu[pos]&4 != 0 {
			p++
		}
		v, n := bitio.ReadLEB128(tu[p:])
		pos = p + n + int(v)
	}
	out := append([]byte(nil), tu[:pos]...)
	if key {
		for _, m := range e.cfg.Metadata {
			out = writeOBU(out, obuMetadata, m)
		}
	}
	for _, m := range fm {
		out = writeOBU(out, obuMetadata, m)
	}
	return append(out, tu[pos:]...)
}
