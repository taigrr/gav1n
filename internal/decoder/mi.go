package decoder

import "github.com/taigrr/gav1n/internal/spec"

// Mv is a motion vector in 1/8 pel units: [0]=row, [1]=col.
type Mv [2]int32

// MIInfo is the per-4x4 (mode info unit) state that the spec stores in
// per-position arrays (MiSizes, YModes, RefFrames, Mvs, ...). One MIInfo is
// stored for every 4x4 luma unit covered by a block.
type MIInfo struct {
	Mv           [2]Mv
	RefFrame     [2]int8
	MiSize       uint8
	YMode        uint8
	UVMode       uint8
	SegmentID    uint8
	TxSize       uint8 // TxSizes[][] (luma tx size used for loop filter of intra / skipped blocks)
	InterpFilter [2]uint8
	PaletteSize  [2]uint8
	IsInter      bool
	Skip         bool
	SkipMode     bool
	CompGroupIdx uint8
	CompoundIdx  uint8
	MotionMode   uint8
	IsInterIntra bool
	// MiRowStart/MiColStart of the block this unit belongs to, used by
	// processes that need the block origin.
	BlockRow, BlockCol int32
	// Gen equals FrameMI.Gen when this unit was written in the current frame.
	Gen uint8
}

// FrameMI holds the mode info grid for a frame plus motion field arrays.
//
// Mode info is stored once per block: Blocks[k] is the record of the block
// whose top-left 4x4 unit is at position k (row*Stride+col), and Idx maps
// every 4x4 unit to its block's record. Writing a block therefore costs one
// record plus one int32 per 4x4 instead of a full record per 4x4.
type FrameMI struct {
	Rows, Cols int
	Stride     int
	Blocks     []MIInfo
	Idx        []int32
	// InterTxSizes per 4x4 (luma), used by the loop filter.
	InterTxSize []uint8
	// SegmentIDs per 4x4, saved with references.
	SegmentIDs []uint8
	// Saved motion field (references only): one entry per 8x8, see finishMI.
	MfRefFrames []int8
	MfMvs       []Mv
	// Per-4x4 delta LF values when delta_lf_present.
	DeltaLF [][4]int8
	// Gen is bumped per frame so the grid need not be cleared ("has
	// RefFrames[r][c] been written for this frame" is MI.Gen == Gen).
	Gen uint8
}

func (f *FrameMI) alloc(rows, cols int) {
	f.Rows, f.Cols, f.Stride = rows, cols, cols
	n := rows * cols
	fresh := cap(f.Blocks) < n
	if fresh {
		f.Blocks = make([]MIInfo, n)
		f.Idx = make([]int32, n)
		f.InterTxSize = make([]uint8, n)
		f.SegmentIDs = make([]uint8, n)
		f.DeltaLF = make([][4]int8, n)
	} else {
		f.Blocks = f.Blocks[:n]
		f.Idx = f.Idx[:n]
		f.InterTxSize = f.InterTxSize[:n]
		f.SegmentIDs = f.SegmentIDs[:n]
		f.DeltaLF = f.DeltaLF[:n]
	}
	f.Gen++
	if fresh || f.Gen == 0 {
		clear(f.Blocks)
		clear(f.Idx)
		f.Gen = 1
	}
}

// At returns the MIInfo at (row, col).
func (f *FrameMI) At(row, col int) *MIInfo { return &f.Blocks[f.Idx[row*f.Stride+col]] }

// AtPos returns the MIInfo of 4x4 unit pos (row*Stride+col).
func (f *FrameMI) AtPos(pos int) *MIInfo { return &f.Blocks[f.Idx[pos]] }

// Written reports whether unit (row, col) has been decoded in the current
// frame (the unit's record is current and actually covers it).
func (f *FrameMI) Written(row, col int) bool {
	m := f.At(row, col)
	if m.Gen != f.Gen {
		return false
	}
	r, c := int(m.BlockRow), int(m.BlockCol)
	return row >= r && col >= c && row < r+int(spec.Num_4x4_Blocks_High[m.MiSize]) &&
		col < c+int(spec.Num_4x4_Blocks_Wide[m.MiSize])
}
