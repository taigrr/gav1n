package decoder

import (
	"github.com/taigrr/gav1n/internal/entropy"
	"github.com/taigrr/gav1n/internal/spec"
)

// blockState holds the syntax-level variables of the block currently being
// decoded (spec names in comments).
type blockState struct {
	miRow, miCol   int
	miSize         int
	bw4, bh4       int
	hasChroma      bool
	availU, availL bool
	availUChroma   bool
	availLChroma   bool

	skip, skipMode  bool
	segmentID       int
	lossless        bool
	isInter         bool
	useIntrabc      bool
	yMode, uvMode   int
	angleDeltaY     int
	angleDeltaUV    int
	cflAlphaU       int
	cflAlphaV       int
	useFilterIntra  bool
	filterIntraMode int
	paletteSizeY    int
	paletteSizeUV   int
	paletteColorsY  [8]uint16
	paletteColorsU  [8]uint16
	paletteColorsV  [8]uint16
	refFrame        [2]int
	mv              [2]Mv
	predMv          [2]Mv
	refMvIdx        int
	motionMode      int
	interintra      bool
	interintraMode  int
	wedgeInterintra bool
	wedgeIndex      int
	wedgeSign       int
	maskType        int
	compGroupIdx    int
	compoundIdx     int
	compoundType    int
	interpFilter    [2]int
	txSize          int
	maxLumaW        int
	maxLumaH        int

	// neighbour info for inter frames
	leftRefFrame, aboveRefFrame [2]int
	leftIntra, aboveIntra       bool
	leftSingle, aboveSingle     bool

	// MV prediction outputs (find_mv_stack)
	numMvFound    int
	newMvCount    int
	refStackMv    [spec.MAX_REF_MV_STACK_SIZE + 1][2]Mv
	weightStack   [spec.MAX_REF_MV_STACK_SIZE + 1]int
	globalMvs     [2]Mv
	newMvContext  int
	refMvContext  int
	zeroMvContext int
	drlCtxStack   [spec.MAX_REF_MV_STACK_SIZE + 1]int

	// warp samples (find_warp_samples)
	numSamples        int
	numSamplesScanned int
	candList          [spec.LEAST_SQUARES_SAMPLES_MAX][4]int
	localValid        bool
	localWarpParams   [6]int
	warpPrecomputed   bool
}

// tileState is the per-tile decoding context.
type tileState struct {
	badSegment bool // segment_id above LastActiveSegId in the current block
	d          *Decoder
	fh         *FrameHeader
	seq        *SequenceHeader
	sd         entropy.Decoder
	cdf        *CDFContext
	fmi        *FrameMI

	tileNum              int
	miRowStart, miRowEnd int
	miColStart, miColEnd int
	currentQIndex        int
	deltaLF              [spec.FRAME_LF_COUNT]int
	readDeltas           bool

	// contexts (indexed in 4x4 units of the plane; above by column, left by
	// row within the frame)
	aboveLevelCtx [3][]uint8
	aboveDcCtx    [3][]uint8
	leftLevelCtx  [3][]uint8
	leftDcCtx     [3][]uint8
	aboveSegPred  []uint8
	leftSegPred   []uint8
	// palette colors of the row above / column to the left (per 4x4)
	abovePalette [2][][8]uint16
	leftPalette  [2][][8]uint16

	refSgrXqd   [3][2]int
	refLrWiener [3][2][3]int

	b   blockState
	pal paletteState

	recon    reconstructor
	rec      *tileRecord // non-nil in parse-only (two-pass) mode
	rsnap    tileRecord  // recon-side snapshot of a record
	sbCursor int

	// coefficient scratch
	levels  [(32 + 4) * (32 + 4)]uint8
	nzList  [1024]uint16
	nzLevel [1024]uint8
	dequant [32 * 32]int32
}

func (t *tileState) isInside(r, c int) bool {
	return c >= t.miColStart && c < t.miColEnd && r >= t.miRowStart && r < t.miRowEnd
}

func (t *tileState) sym(cdf []uint16) int { return t.sd.Symbol(cdf, len(cdf)-1) }

func (t *tileState) lit(n int) int { return t.sd.Literal(n) }

// ns reads a non-symmetric value via bools (NS(n)).
func (t *tileState) ns(n int) int {
	w := 0
	for x := n; x != 0; x >>= 1 {
		w++
	}
	m := (1 << uint(w)) - n
	v := t.lit(w - 1)
	if v < m {
		return v
	}
	return (v << 1) - m + t.lit(1)
}

func blockWidth(bs int) int  { return 4 * int(spec.Num_4x4_Blocks_Wide[bs]) }
func blockHeight(bs int) int { return 4 * int(spec.Num_4x4_Blocks_High[bs]) }
