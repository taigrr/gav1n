package fdct

import "github.com/taigrr/gav1n/internal/spec"

// This file transcribes libaom av1/encoder/av1_fwd_txfm2d.c,
// av1_fwd_txfm1d.c (the non-butterfly kernels; the butterflies are in
// ref1d_gen_test.go) and hybrid_fwd_txfm.c (av1_fwht4x4_c).

func cospiArr(n int8) []int32 { return cospiData[n-cosBitMin][:] }
func sinpiArr(n int8) []int32 { return sinpiData[n-cosBitMin][:] }

func refRoundShift(value int64, bit int) int32 {
	return int32((value + (int64(1) << (bit - 1))) >> bit)
}

func refHalfBtf(w0, in0, w1, in1 int32, bit int8) int32 {
	result64 := int64(w0*in0) + int64(w1*in1)
	intermediate := result64 + (int64(1) << (bit - 1))
	return int32(intermediate >> bit)
}

func refRoundShiftArray(arr []int32, size, bit int) {
	if bit == 0 {
		return
	}
	if bit > 0 {
		for i := range size {
			arr[i] = refRoundShift(int64(arr[i]), bit)
		}
	} else {
		for i := range size {
			arr[i] = int32(min(max((int64(1)<<(-bit))*int64(arr[i]), -1<<31), 1<<31-1))
		}
	}
}

func refFadst4(input, output []int32, cosBit int8) {
	bit := cosBit
	sinpi := sinpiArr(bit)
	var x0, x1, x2, x3 int32
	var s0, s1, s2, s3, s4, s5, s6, s7 int32
	x0 = input[0]
	x1 = input[1]
	x2 = input[2]
	x3 = input[3]
	if x0|x1|x2|x3 == 0 {
		output[0], output[1], output[2], output[3] = 0, 0, 0, 0
		return
	}
	// stage 1
	s0 = sinpi[1] * x0
	s1 = sinpi[4] * x0
	s2 = sinpi[2] * x1
	s3 = sinpi[1] * x1
	s4 = sinpi[3] * x2
	s5 = sinpi[4] * x3
	s6 = sinpi[2] * x3
	s7 = x0 + x1
	// stage 2
	s7 = s7 - x3
	// stage 3
	x0 = s0 + s2
	x1 = sinpi[3] * s7
	x2 = s1 - s3
	x3 = s4
	// stage 4
	x0 = x0 + s5
	x2 = x2 + s6
	// stage 5
	s0 = x0 + x3
	s1 = x1
	s2 = x2 - x3
	s3 = x2 - x0
	// stage 6
	s3 = s3 + x3
	output[0] = refRoundShift(int64(s0), int(bit))
	output[1] = refRoundShift(int64(s1), int(bit))
	output[2] = refRoundShift(int64(s2), int(bit))
	output[3] = refRoundShift(int64(s3), int(bit))
}

func refFidentity4(input, output []int32, _ int8) {
	for i := range 4 {
		output[i] = refRoundShift(int64(input[i])*newSqrt2, newSqrt2Bits)
	}
}

func refFidentity8(input, output []int32, _ int8) {
	for i := range 8 {
		output[i] = input[i] * 2
	}
}

func refFidentity16(input, output []int32, _ int8) {
	for i := range 16 {
		output[i] = refRoundShift(int64(input[i])*2*newSqrt2, newSqrt2Bits)
	}
}

func refFidentity32(input, output []int32, _ int8) {
	for i := range 32 {
		output[i] = input[i] * 4
	}
}

type refTxfmFunc func(input, output []int32, cosBit int8)

// refTxfmTypeLs is av1_txfm_type_ls mapped to functions: [log2n-2][kind].
var refTxfmTypeLs = [5][3]refTxfmFunc{
	{refFdct4, refFadst4, refFidentity4},
	{refFdct8, refFadst8, refFidentity8},
	{refFdct16, refFadst16, refFidentity16},
	{refFdct32, nil, refFidentity32},
	{refFdct64, nil, nil},
}

// refFwdTxfm2d is av1_fwd_txfm2d_<size>_c: fwd_txfm2d_c followed by the
// 64-point zeroing and repacking. output must hold w*h values and ends in
// libaom's layout (column-major over the kept region).
func refFwdTxfm2d(input []int16, output []int32, stride, txSize, txType int) {
	txfmSizeCol := int(spec.Tx_Width[txSize])
	txfmSizeRow := int(spec.Tx_Height[txSize])
	txwIdx := int(spec.Tx_Width_Log2[txSize]) - 2
	txhIdx := int(spec.Tx_Height_Log2[txSize]) - 2
	shift := fwdShift[txSize]
	rectType := 0
	switch {
	case txfmSizeCol == txfmSizeRow*2:
		rectType = 1
	case txfmSizeCol == txfmSizeRow*4:
		rectType = 2
	case txfmSizeRow == txfmSizeCol*2:
		rectType = -1
	case txfmSizeRow == txfmSizeCol*4:
		rectType = -2
	}
	cosBitCol := fwdCosBitCol[txwIdx][txhIdx]
	cosBitRow := fwdCosBitRow[txwIdx][txhIdx]
	txfmFuncCol := refTxfmTypeLs[txhIdx][colKind(txType)]
	txfmFuncRow := refTxfmTypeLs[txwIdx][rowKind(txType)]
	udFlip, lrFlip := flips(txType)
	buf := make([]int32, txfmSizeCol*txfmSizeRow)

	tempIn := output
	tempOut := output[txfmSizeRow:]

	for c := range txfmSizeCol {
		if !udFlip {
			for r := range txfmSizeRow {
				tempIn[r] = int32(input[r*stride+c])
			}
		} else {
			for r := range txfmSizeRow {
				tempIn[r] = int32(input[(txfmSizeRow-r-1)*stride+c])
			}
		}
		refRoundShiftArray(tempIn, txfmSizeRow, -int(shift[0]))
		txfmFuncCol(tempIn, tempOut, cosBitCol)
		refRoundShiftArray(tempOut, txfmSizeRow, -int(shift[1]))
		if !lrFlip {
			for r := range txfmSizeRow {
				buf[r*txfmSizeCol+c] = tempOut[r]
			}
		} else {
			for r := range txfmSizeRow {
				buf[r*txfmSizeCol+(txfmSizeCol-c-1)] = tempOut[r]
			}
		}
	}

	var rowBuffer [64]int32
	for r := range txfmSizeRow {
		txfmFuncRow(buf[r*txfmSizeCol:], rowBuffer[:], cosBitRow)
		refRoundShiftArray(rowBuffer[:], txfmSizeCol, -int(shift[2]))
		if rectType == 1 || rectType == -1 {
			for c := range txfmSizeCol {
				rowBuffer[c] = refRoundShift(int64(rowBuffer[c])*newSqrt2, newSqrt2Bits)
			}
		}
		for c := range txfmSizeCol {
			output[c*txfmSizeRow+r] = rowBuffer[c]
		}
	}

	switch txSize {
	case spec.TX_64X64:
		for col := range 32 {
			clear(output[col*64+32 : col*64+64])
		}
		clear(output[32*64:])
		for col := 1; col < 32; col++ {
			copy(output[col*32:col*32+32], output[col*64:col*64+32])
		}
	case spec.TX_32X64:
		for col := range 32 {
			clear(output[col*64+32 : col*64+64])
		}
		for col := 1; col < 32; col++ {
			copy(output[col*32:col*32+32], output[col*64:col*64+32])
		}
	case spec.TX_64X32:
		clear(output[32*32:])
	case spec.TX_16X64:
		for row := range 16 {
			clear(output[row*64+32 : row*64+64])
		}
		for row := 1; row < 16; row++ {
			copy(output[row*32:row*32+32], output[row*64:row*64+32])
		}
	case spec.TX_64X16:
		clear(output[16*32:])
	}
}

// refForward runs refFwdTxfm2d and transposes its packed column-major
// output into the Forward layout.
func refForward(coeffs []int32, residual []int16, stride, txSz, txType int) {
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	tw, th := min(w, 32), min(h, 32)
	out := make([]int32, w*h)
	refFwdTxfm2d(residual, out, stride, txSz, txType)
	for r := range th {
		for c := range tw {
			coeffs[r*tw+c] = out[c*th+r]
		}
	}
}

// refFwht4x4 is av1_fwht4x4_c; output in libaom layout.
func refFwht4x4(input []int16, output []int32, stride int) {
	var a1, b1, c1, d1, e1 int64
	for i := range 4 {
		ip := input[i:]
		op := output[i*4:]
		a1 = int64(ip[0*stride])
		b1 = int64(ip[1*stride])
		c1 = int64(ip[2*stride])
		d1 = int64(ip[3*stride])
		a1 += b1
		d1 = d1 - c1
		e1 = (a1 - d1) >> 1
		b1 = e1 - b1
		c1 = e1 - c1
		a1 -= c1
		d1 += b1
		op[0] = int32(a1)
		op[1] = int32(c1)
		op[2] = int32(d1)
		op[3] = int32(b1)
	}
	for i := range 4 {
		ip := output[i:]
		op := output[i:]
		a1 = int64(ip[4*0])
		b1 = int64(ip[4*1])
		c1 = int64(ip[4*2])
		d1 = int64(ip[4*3])
		a1 += b1
		d1 -= c1
		e1 = (a1 - d1) >> 1
		b1 = e1 - b1
		c1 = e1 - c1
		a1 -= c1
		d1 += b1
		op[4*0] = int32(a1 * unitQuantFactor)
		op[4*1] = int32(c1 * unitQuantFactor)
		op[4*2] = int32(d1 * unitQuantFactor)
		op[4*3] = int32(b1 * unitQuantFactor)
	}
}
