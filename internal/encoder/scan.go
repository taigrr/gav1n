package encoder

import "github.com/taigrr/gav1n/internal/spec"

// scanFor returns the scan order for txSz/txType (get_scan).
func scanFor(txSz, txType int) []uint16 {
	switch {
	case txSz == spec.TX_16X64:
		return scanTables.def[spec.TX_16X32]
	case txSz == spec.TX_64X16:
		return scanTables.def[spec.TX_32X16]
	case spec.Tx_Size_Sqr_Up[txSz] == spec.TX_64X64:
		return scanTables.def[spec.TX_32X32]
	}
	if txType == spec.IDTX {
		return scanTables.def[txSz]
	}
	switch txType {
	case spec.V_DCT, spec.V_ADST, spec.V_FLIPADST:
		return scanTables.mrow[txSz]
	case spec.H_DCT, spec.H_ADST, spec.H_FLIPADST:
		return scanTables.mcol[txSz]
	}
	return scanTables.def[txSz]
}

var scanTables struct {
	def, mrow, mcol [spec.TX_SIZES_ALL][]uint16
}

func u8to16(s []uint8) []uint16 {
	o := make([]uint16, len(s))
	for i, v := range s {
		o[i] = uint16(v)
	}
	return o
}

func init() {
	d := &scanTables.def
	d[spec.TX_4X4] = u8to16(spec.Default_Scan_4x4[:])
	d[spec.TX_4X8] = u8to16(spec.Default_Scan_4x8[:])
	d[spec.TX_8X4] = u8to16(spec.Default_Scan_8x4[:])
	d[spec.TX_8X8] = u8to16(spec.Default_Scan_8x8[:])
	d[spec.TX_8X16] = u8to16(spec.Default_Scan_8x16[:])
	d[spec.TX_16X8] = u8to16(spec.Default_Scan_16x8[:])
	d[spec.TX_16X16] = u8to16(spec.Default_Scan_16x16[:])
	d[spec.TX_16X32] = spec.Default_Scan_16x32[:]
	d[spec.TX_32X16] = spec.Default_Scan_32x16[:]
	d[spec.TX_4X16] = u8to16(spec.Default_Scan_4x16[:])
	d[spec.TX_16X4] = u8to16(spec.Default_Scan_16x4[:])
	d[spec.TX_8X32] = u8to16(spec.Default_Scan_8x32[:])
	d[spec.TX_32X8] = u8to16(spec.Default_Scan_32x8[:])
	d[spec.TX_32X32] = spec.Default_Scan_32x32[:]
	m := &scanTables.mrow
	m[spec.TX_4X4] = u8to16(spec.Mrow_Scan_4x4[:])
	m[spec.TX_4X8] = u8to16(spec.Mrow_Scan_4x8[:])
	m[spec.TX_8X4] = u8to16(spec.Mrow_Scan_8x4[:])
	m[spec.TX_8X8] = u8to16(spec.Mrow_Scan_8x8[:])
	m[spec.TX_8X16] = u8to16(spec.Mrow_Scan_8x16[:])
	m[spec.TX_16X8] = u8to16(spec.Mrow_Scan_16x8[:])
	m[spec.TX_16X16] = u8to16(spec.Mrow_Scan_16x16[:])
	m[spec.TX_4X16] = u8to16(spec.Mrow_Scan_4x16[:])
	m[spec.TX_16X4] = u8to16(spec.Mrow_Scan_16x4[:])
	c := &scanTables.mcol
	c[spec.TX_4X4] = u8to16(spec.Mcol_Scan_4x4[:])
	c[spec.TX_4X8] = u8to16(spec.Mcol_Scan_4x8[:])
	c[spec.TX_8X4] = u8to16(spec.Mcol_Scan_8x4[:])
	c[spec.TX_8X8] = u8to16(spec.Mcol_Scan_8x8[:])
	c[spec.TX_8X16] = u8to16(spec.Mcol_Scan_8x16[:])
	c[spec.TX_16X8] = u8to16(spec.Mcol_Scan_16x8[:])
	c[spec.TX_16X16] = u8to16(spec.Mcol_Scan_16x16[:])
	c[spec.TX_4X16] = u8to16(spec.Mcol_Scan_4x16[:])
	c[spec.TX_16X4] = u8to16(spec.Mcol_Scan_16x4[:])
	for _, tabs := range []*[spec.TX_SIZES_ALL][]uint16{d, m, c} {
		for i, t := range tabs {
			if t != nil {
				tabs[i] = withInverse(t)
			}
		}
	}
}

// withInverse returns a copy of scan whose backing array continues with
// the inverse scan, so inverseScan is a reslice.
func withInverse(scan []uint16) []uint16 {
	n := len(scan)
	buf := make([]uint16, 2*n)
	copy(buf, scan)
	for i, p := range scan {
		buf[n+int(p)] = uint16(i)
	}
	return buf[:n]
}
