package encoder

import (
	"reflect"
	"unsafe"

	"github.com/taigrr/gav1n/internal/spec"
)

// CDFContext holds every adaptive CDF (spec init_non_coeff_cdfs and
// init_coeff_cdfs). All entries are inverted (32768 - spec value) so the
// whole context can be copied by value, and the layout is pure uint16.
type CDFContext struct {
	IntraFrameYMode     [5][5][14]uint16
	YMode               [4][14]uint16
	UVModeCflNotAllowed [13][14]uint16
	UVModeCflAllowed    [13][15]uint16
	AngleDelta          [8][8]uint16
	Intrabc             [3]uint16
	PartitionW8         [4][5]uint16
	PartitionW16        [4][11]uint16
	PartitionW32        [4][11]uint16
	PartitionW64        [4][11]uint16
	PartitionW128       [4][9]uint16
	SegmentID           [3][9]uint16
	SegmentIDPredicted  [3][3]uint16
	Tx8x8               [3][3]uint16
	Tx16x16             [3][4]uint16
	Tx32x32             [3][4]uint16
	Tx64x64             [3][4]uint16
	TxfmSplit           [21][3]uint16
	FilterIntraMode     [6]uint16
	FilterIntra         [22][3]uint16
	InterpFilter        [16][4]uint16
	MotionMode          [22][4]uint16
	NewMv               [6][3]uint16
	ZeroMv              [2][3]uint16
	RefMv               [6][3]uint16
	CompoundMode        [8][9]uint16
	DrlMode             [3][3]uint16
	IsInter             [4][3]uint16
	CompMode            [5][3]uint16
	SkipMode            [3][3]uint16
	Skip                [3][3]uint16
	CompRef             [3][3][3]uint16
	CompBwdRef          [3][2][3]uint16
	SingleRef           [3][6][3]uint16
	MvJoint             [spec.MV_CONTEXTS][5]uint16
	MvClass             [spec.MV_CONTEXTS][2][12]uint16
	MvClass0Bit         [spec.MV_CONTEXTS][2][3]uint16
	MvFr                [spec.MV_CONTEXTS][2][5]uint16
	MvClass0Fr          [spec.MV_CONTEXTS][2][2][5]uint16
	MvClass0Hp          [spec.MV_CONTEXTS][2][3]uint16
	MvSign              [spec.MV_CONTEXTS][2][3]uint16
	MvBit               [spec.MV_CONTEXTS][2][10][3]uint16
	MvHp                [spec.MV_CONTEXTS][2][3]uint16
	PaletteYMode        [7][3][3]uint16
	PaletteUVMode       [2][3]uint16
	PaletteYSize        [7][8]uint16
	PaletteUVSize       [7][8]uint16
	PaletteSize2YColor  [5][3]uint16
	PaletteSize3YColor  [5][4]uint16
	PaletteSize4YColor  [5][5]uint16
	PaletteSize5YColor  [5][6]uint16
	PaletteSize6YColor  [5][7]uint16
	PaletteSize7YColor  [5][8]uint16
	PaletteSize8YColor  [5][9]uint16
	PaletteSize2UVColor [5][3]uint16
	PaletteSize3UVColor [5][4]uint16
	PaletteSize4UVColor [5][5]uint16
	PaletteSize5UVColor [5][6]uint16
	PaletteSize6UVColor [5][7]uint16
	PaletteSize7UVColor [5][8]uint16
	PaletteSize8UVColor [5][9]uint16
	DeltaQ              [5]uint16
	DeltaLF             [5]uint16
	DeltaLFMulti        [spec.FRAME_LF_COUNT][5]uint16
	IntraTxTypeSet1     [2][13][8]uint16
	IntraTxTypeSet2     [3][13][6]uint16
	InterTxTypeSet1     [2][17]uint16
	InterTxTypeSet2     [13]uint16
	InterTxTypeSet3     [4][3]uint16
	UseObmc             [22][3]uint16
	InterIntra          [3][3]uint16
	CompRefType         [5][3]uint16
	CflSign             [9]uint16
	UniCompRef          [3][3][3]uint16
	WedgeInterIntra     [22][3]uint16
	CompGroupIdx        [6][3]uint16
	CompoundIdx         [6][3]uint16
	CompoundType        [22][3]uint16
	InterIntraMode      [3][5]uint16
	WedgeIndex          [22][17]uint16
	CflAlpha            [6][17]uint16
	UseWiener           [3]uint16
	UseSgrproj          [3]uint16
	RestorationType     [4]uint16

	coeffStart struct{}

	TxbSkip      [5][13][3]uint16
	EobPt16      [2][2][6]uint16
	EobPt32      [2][2][7]uint16
	EobPt64      [2][2][8]uint16
	EobPt128     [2][2][9]uint16
	EobPt256     [2][2][10]uint16
	EobPt512     [2][11]uint16
	EobPt1024    [2][12]uint16
	EobExtra     [5][2][9][3]uint16
	DcSign       [2][3][3]uint16
	CoeffBaseEob [5][2][4][4]uint16
	CoeffBase    [5][2][42][5]uint16
	CoeffBr      [5][2][21][5]uint16
}

var (
	defaultNonCoeff CDFContext
	defaultCoeff    [4]CDFContext
	// countOffsets lists the flat uint16 indices of every adaptation counter.
	countOffsets []int32
)

func cdfFlat(c *CDFContext) []uint16 {
	return unsafe.Slice((*uint16)(unsafe.Pointer(c)), unsafe.Sizeof(*c)/2)
}

// invertRows copies src (spec layout) into dst (inverted layout). Both are
// arrays with identical shapes whose innermost dimension is a CDF row.
func invertRows(dst, src reflect.Value) {
	if dst.Type().Elem().Kind() == reflect.Array {
		for i := 0; i < dst.Len(); i++ {
			invertRows(dst.Index(i), src.Index(i))
		}
		return
	}
	n := dst.Len()
	for i := 0; i < n-1; i++ {
		dst.Index(i).SetUint(32768 - src.Index(i).Uint())
	}
	dst.Index(n - 1).SetUint(0)
}

func setInverted(dst any, src any) {
	invertRows(reflect.ValueOf(dst).Elem(), reflect.ValueOf(src))
}

func setInvertedBroadcast(dst any, src any) {
	d := reflect.ValueOf(dst).Elem()
	s := reflect.ValueOf(src)
	var rec func(v reflect.Value)
	rec = func(v reflect.Value) {
		if v.Type() == s.Type() {
			invertRows(v, s)
			return
		}
		for i := 0; i < v.Len(); i++ {
			rec(v.Index(i))
		}
	}
	rec(d)
}

func init() {
	c := &defaultNonCoeff
	setInverted(&c.IntraFrameYMode, spec.Default_Intra_Frame_Y_Mode_Cdf)
	setInverted(&c.YMode, spec.Default_Y_Mode_Cdf)
	setInverted(&c.UVModeCflNotAllowed, spec.Default_Uv_Mode_Cfl_Not_Allowed_Cdf)
	setInverted(&c.UVModeCflAllowed, spec.Default_Uv_Mode_Cfl_Allowed_Cdf)
	setInverted(&c.AngleDelta, spec.Default_Angle_Delta_Cdf)
	setInverted(&c.Intrabc, spec.Default_Intrabc_Cdf)
	setInverted(&c.PartitionW8, spec.Default_Partition_W8_Cdf)
	setInverted(&c.PartitionW16, spec.Default_Partition_W16_Cdf)
	setInverted(&c.PartitionW32, spec.Default_Partition_W32_Cdf)
	setInverted(&c.PartitionW64, spec.Default_Partition_W64_Cdf)
	setInverted(&c.PartitionW128, spec.Default_Partition_W128_Cdf)
	setInverted(&c.SegmentID, spec.Default_Segment_Id_Cdf)
	setInverted(&c.SegmentIDPredicted, spec.Default_Segment_Id_Predicted_Cdf)
	setInverted(&c.Tx8x8, spec.Default_Tx_8x8_Cdf)
	setInverted(&c.Tx16x16, spec.Default_Tx_16x16_Cdf)
	setInverted(&c.Tx32x32, spec.Default_Tx_32x32_Cdf)
	setInverted(&c.Tx64x64, spec.Default_Tx_64x64_Cdf)
	setInverted(&c.TxfmSplit, spec.Default_Txfm_Split_Cdf)
	setInverted(&c.FilterIntraMode, spec.Default_Filter_Intra_Mode_Cdf)
	setInverted(&c.FilterIntra, spec.Default_Filter_Intra_Cdf)
	setInverted(&c.InterpFilter, spec.Default_Interp_Filter_Cdf)
	setInverted(&c.MotionMode, spec.Default_Motion_Mode_Cdf)
	setInverted(&c.NewMv, spec.Default_New_Mv_Cdf)
	setInverted(&c.ZeroMv, spec.Default_Zero_Mv_Cdf)
	setInverted(&c.RefMv, spec.Default_Ref_Mv_Cdf)
	setInverted(&c.CompoundMode, spec.Default_Compound_Mode_Cdf)
	setInverted(&c.DrlMode, spec.Default_Drl_Mode_Cdf)
	setInverted(&c.IsInter, spec.Default_Is_Inter_Cdf)
	setInverted(&c.CompMode, spec.Default_Comp_Mode_Cdf)
	setInverted(&c.SkipMode, spec.Default_Skip_Mode_Cdf)
	setInverted(&c.Skip, spec.Default_Skip_Cdf)
	setInverted(&c.CompRef, spec.Default_Comp_Ref_Cdf)
	setInverted(&c.CompBwdRef, spec.Default_Comp_Bwd_Ref_Cdf)
	setInverted(&c.SingleRef, spec.Default_Single_Ref_Cdf)
	setInvertedBroadcast(&c.MvJoint, spec.Default_Mv_Joint_Cdf)
	setInvertedBroadcast(&c.MvClass, spec.Default_Mv_Class_Cdf)
	setInvertedBroadcast(&c.MvClass0Bit, spec.Default_Mv_Class0_Bit_Cdf)
	setInvertedBroadcast(&c.MvFr, spec.Default_Mv_Fr_Cdf)
	setInvertedBroadcast(&c.MvClass0Fr, spec.Default_Mv_Class0_Fr_Cdf)
	setInvertedBroadcast(&c.MvClass0Hp, spec.Default_Mv_Class0_Hp_Cdf)
	setInvertedBroadcast(&c.MvSign, spec.Default_Mv_Sign_Cdf)
	setInvertedBroadcast(&c.MvBit, spec.Default_Mv_Bit_Cdf)
	setInvertedBroadcast(&c.MvHp, spec.Default_Mv_Hp_Cdf)
	setInverted(&c.PaletteYMode, spec.Default_Palette_Y_Mode_Cdf)
	setInverted(&c.PaletteUVMode, spec.Default_Palette_Uv_Mode_Cdf)
	setInverted(&c.PaletteYSize, spec.Default_Palette_Y_Size_Cdf)
	setInverted(&c.PaletteUVSize, spec.Default_Palette_Uv_Size_Cdf)
	setInverted(&c.PaletteSize2YColor, spec.Default_Palette_Size_2_Y_Color_Cdf)
	setInverted(&c.PaletteSize3YColor, spec.Default_Palette_Size_3_Y_Color_Cdf)
	setInverted(&c.PaletteSize4YColor, spec.Default_Palette_Size_4_Y_Color_Cdf)
	setInverted(&c.PaletteSize5YColor, spec.Default_Palette_Size_5_Y_Color_Cdf)
	setInverted(&c.PaletteSize6YColor, spec.Default_Palette_Size_6_Y_Color_Cdf)
	setInverted(&c.PaletteSize7YColor, spec.Default_Palette_Size_7_Y_Color_Cdf)
	setInverted(&c.PaletteSize8YColor, spec.Default_Palette_Size_8_Y_Color_Cdf)
	setInverted(&c.PaletteSize2UVColor, spec.Default_Palette_Size_2_Uv_Color_Cdf)
	setInverted(&c.PaletteSize3UVColor, spec.Default_Palette_Size_3_Uv_Color_Cdf)
	setInverted(&c.PaletteSize4UVColor, spec.Default_Palette_Size_4_Uv_Color_Cdf)
	setInverted(&c.PaletteSize5UVColor, spec.Default_Palette_Size_5_Uv_Color_Cdf)
	setInverted(&c.PaletteSize6UVColor, spec.Default_Palette_Size_6_Uv_Color_Cdf)
	setInverted(&c.PaletteSize7UVColor, spec.Default_Palette_Size_7_Uv_Color_Cdf)
	setInverted(&c.PaletteSize8UVColor, spec.Default_Palette_Size_8_Uv_Color_Cdf)
	setInverted(&c.DeltaQ, spec.Default_Delta_Q_Cdf)
	setInverted(&c.DeltaLF, spec.Default_Delta_Lf_Cdf)
	setInvertedBroadcast(&c.DeltaLFMulti, spec.Default_Delta_Lf_Cdf)
	setInverted(&c.IntraTxTypeSet1, spec.Default_Intra_Tx_Type_Set1_Cdf)
	setInverted(&c.IntraTxTypeSet2, spec.Default_Intra_Tx_Type_Set2_Cdf)
	setInverted(&c.InterTxTypeSet1, spec.Default_Inter_Tx_Type_Set1_Cdf)
	setInverted(&c.InterTxTypeSet2, spec.Default_Inter_Tx_Type_Set2_Cdf)
	setInverted(&c.InterTxTypeSet3, spec.Default_Inter_Tx_Type_Set3_Cdf)
	setInverted(&c.UseObmc, spec.Default_Use_Obmc_Cdf)
	setInverted(&c.InterIntra, spec.Default_Inter_Intra_Cdf)
	setInverted(&c.CompRefType, spec.Default_Comp_Ref_Type_Cdf)
	setInverted(&c.CflSign, spec.Default_Cfl_Sign_Cdf)
	setInverted(&c.UniCompRef, spec.Default_Uni_Comp_Ref_Cdf)
	setInverted(&c.WedgeInterIntra, spec.Default_Wedge_Inter_Intra_Cdf)
	setInverted(&c.CompGroupIdx, spec.Default_Comp_Group_Idx_Cdf)
	setInverted(&c.CompoundIdx, spec.Default_Compound_Idx_Cdf)
	setInverted(&c.CompoundType, spec.Default_Compound_Type_Cdf)
	setInverted(&c.InterIntraMode, spec.Default_Inter_Intra_Mode_Cdf)
	setInverted(&c.WedgeIndex, spec.Default_Wedge_Index_Cdf)
	setInverted(&c.CflAlpha, spec.Default_Cfl_Alpha_Cdf)
	setInverted(&c.UseWiener, spec.Default_Use_Wiener_Cdf)
	setInverted(&c.UseSgrproj, spec.Default_Use_Sgrproj_Cdf)
	setInverted(&c.RestorationType, spec.Default_Restoration_Type_Cdf)

	for q := 0; q < 4; q++ {
		c := &defaultCoeff[q]
		setInverted(&c.TxbSkip, spec.Default_Txb_Skip_Cdf[q])
		setInverted(&c.EobPt16, spec.Default_Eob_Pt_16_Cdf[q])
		setInverted(&c.EobPt32, spec.Default_Eob_Pt_32_Cdf[q])
		setInverted(&c.EobPt64, spec.Default_Eob_Pt_64_Cdf[q])
		setInverted(&c.EobPt128, spec.Default_Eob_Pt_128_Cdf[q])
		setInverted(&c.EobPt256, spec.Default_Eob_Pt_256_Cdf[q])
		setInverted(&c.EobPt512, spec.Default_Eob_Pt_512_Cdf[q])
		setInverted(&c.EobPt1024, spec.Default_Eob_Pt_1024_Cdf[q])
		setInverted(&c.EobExtra, spec.Default_Eob_Extra_Cdf[q])
		setInverted(&c.DcSign, spec.Default_Dc_Sign_Cdf[q])
		setInverted(&c.CoeffBaseEob, spec.Default_Coeff_Base_Eob_Cdf[q])
		setInverted(&c.CoeffBase, spec.Default_Coeff_Base_Cdf[q])
		setInverted(&c.CoeffBr, spec.Default_Coeff_Br_Cdf[q])
	}

	// Locate every counter slot: the last element of each innermost row.
	var probe CDFContext
	base := uintptr(unsafe.Pointer(&probe))
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i))
			}
		case reflect.Array:
			if v.Type().Elem().Kind() == reflect.Array {
				for i := 0; i < v.Len(); i++ {
					walk(v.Index(i))
				}
				return
			}
			last := v.Index(v.Len() - 1)
			countOffsets = append(countOffsets, int32((last.Addr().Pointer()-base)/2))
		}
	}
	walk(reflect.ValueOf(&probe).Elem())
}

const coeffOffset = unsafe.Offsetof(CDFContext{}.coeffStart)

// InitNonCoeff resets the non-coefficient CDFs to defaults.
func (c *CDFContext) InitNonCoeff() {
	dst := unsafe.Slice((*byte)(unsafe.Pointer(c)), coeffOffset)
	src := unsafe.Slice((*byte)(unsafe.Pointer(&defaultNonCoeff)), coeffOffset)
	copy(dst, src)
}

// InitCoeff resets coefficient CDFs for base_q_idx.
func (c *CDFContext) InitCoeff(baseQIdx int) {
	idx := 3
	switch {
	case baseQIdx <= 20:
		idx = 0
	case baseQIdx <= 60:
		idx = 1
	case baseQIdx <= 120:
		idx = 2
	}
	n := unsafe.Sizeof(*c)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(c)), n)[coeffOffset:]
	src := unsafe.Slice((*byte)(unsafe.Pointer(&defaultCoeff[idx])), n)[coeffOffset:]
	copy(dst, src)
}

// ResetCounts zeroes all adaptation counters (load_cdfs).
func (c *CDFContext) ResetCounts() {
	f := cdfFlat(c)
	for _, o := range countOffsets {
		f[o] = 0
	}
}
