package encoder

// pickCdef searches CDEF strengths on the deblocked reconstruction, applies
// them and records the frame parameters.
func (fe *frameEnc[P]) pickCdef() {
	fp := fe.fp
	if !fe.seq.cdef || fe.lossless || fp.allowIntrabc {
		return
	}
	in := &cdefInput[P]{
		width: fe.visW[0], height: fe.visH[0],
		miRows: fe.miRows, miCols: fe.miCols,
		subX: fe.subX, subY: fe.subY, numPlanes: fe.numPlanes, bitDepth: fe.bitDepth,
		skip:    func(r, c int) bool { return fe.grid.at(r, c).skip },
		workers: fe.filterWorkers(),
	}
	for p := 0; p < fe.numPlanes; p++ {
		in.rec[p], in.recStride[p] = fe.rec[p].pix, fe.rec[p].stride
		in.src[p], in.srcStride[p] = fe.src[p].pix, fe.src[p].stride
	}
	if fe.sp.cdefFromQ {
		fe.pickCdefFromQ(in)
		return
	}
	res := cdefSearch(in, fe.lambda, fe.sp.cdefSpeed)
	fp.cdefDamping = res.damping
	fp.cdefBits = res.bits
	fp.cdefY = res.y
	fp.cdefUV = res.uv
	fe.cfg.cdefBits = res.bits
	copy(fe.cdefIdx, res.idx)
	cdefApply(in, &res)
}
