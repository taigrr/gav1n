package decoder

import (
	"github.com/taigrr/gav1n/internal/spec"
)

// FilmGrainParams mirrors film_grain_params().
type FilmGrainParams struct {
	ApplyGrain            bool
	GrainSeed             int
	UpdateGrain           bool
	NumYPoints            int
	PointYValue           [16]int
	PointYScaling         [16]int
	ChromaScalingFromLuma bool
	NumCbPoints           int
	PointCbValue          [16]int
	PointCbScaling        [16]int
	NumCrPoints           int
	PointCrValue          [16]int
	PointCrScaling        [16]int
	GrainScalingMinus8    int
	ArCoeffLag            int
	ArCoeffsYPlus128      [24]int
	ArCoeffsCbPlus128     [25]int
	ArCoeffsCrPlus128     [25]int
	ArCoeffShiftMinus6    int
	GrainScaleShift       int
	CbMult, CbLumaMult    int
	CbOffset              int
	CrMult, CrLumaMult    int
	CrOffset              int
	OverlapFlag           bool
	ClipToRestrictedRange bool
}

// FrameHeader holds the uncompressed header plus derived frame variables.
type FrameHeader struct {
	ShowExistingFrame        bool
	FrameToShowMapIdx        int
	FrameType                int
	FrameIsIntra             bool
	ShowFrame                bool
	ShowableFrame            bool
	ErrorResilientMode       bool
	DisableCdfUpdate         bool
	AllowScreenContentTools  int
	ForceIntegerMv           int
	CurrentFrameID           int
	grainRefBad              bool // film_grain_params_ref_idx not in ref_frame_idx
	FrameSizeOverride        bool
	OrderHint                int
	PrimaryRefFrame          int
	RefreshFrameFlags        int
	RefOrderHint             [spec.NUM_REF_FRAMES]int
	AllowIntrabc             bool
	FrameRefsShortSignaling  bool
	RefFrameIdx              [spec.REFS_PER_FRAME]int
	AllowHighPrecisionMv     bool
	InterpolationFilter      int
	IsMotionModeSwitchable   bool
	UseRefFrameMvs           bool
	DisableFrameEndUpdateCdf bool
	OrderHints               [spec.TOTAL_REFS_PER_FRAME]int
	RefFrameSignBias         [spec.TOTAL_REFS_PER_FRAME]int

	FrameWidth, FrameHeight   int
	UpscaledWidth             int
	RenderWidth, RenderHeight int
	UseSuperres               bool
	SuperresDenom             int
	MiCols, MiRows            int

	// tile info
	TileColsLog2, TileRowsLog2 int
	TileCols, TileRows         int
	MiColStarts                [spec.MAX_TILE_COLS + 1]int
	MiRowStarts                [spec.MAX_TILE_ROWS + 1]int
	ContextUpdateTileID        int
	TileSizeBytes              int

	// quantization
	BaseQIdx             int
	DeltaQYDc            int
	DeltaQUDc, DeltaQUAc int
	DeltaQVDc, DeltaQVAc int
	UsingQmatrix         bool
	QmY, QmU, QmV        int

	// segmentation
	SegmentationEnabled        bool
	SegmentationUpdateMap      bool
	SegmentationTemporalUpdate bool
	SegmentationUpdateData     bool
	FeatureEnabled             [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool
	FeatureData                [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int
	SegIDPreSkip               bool
	LastActiveSegID            int

	DeltaQPresent  bool
	DeltaQRes      int
	DeltaLfPresent bool
	DeltaLfRes     int
	DeltaLfMulti   bool

	CodedLossless bool
	AllLossless   bool
	LosslessArray [spec.MAX_SEGMENTS]bool
	SegQMLevel    [3][spec.MAX_SEGMENTS]int

	// loop filter
	LoopFilterLevel        [4]int
	LoopFilterSharpness    int
	LoopFilterDeltaEnabled bool
	LoopFilterRefDeltas    [spec.TOTAL_REFS_PER_FRAME]int
	LoopFilterModeDeltas   [2]int

	// cdef
	CdefDamping       int
	CdefBits          int
	CdefYPriStrength  [8]int
	CdefYSecStrength  [8]int
	CdefUVPriStrength [8]int
	CdefUVSecStrength [8]int

	// loop restoration
	FrameRestorationType [3]int
	LoopRestorationSize  [3]int
	UsesLr               bool

	TxMode            int
	ReferenceSelect   bool
	SkipModePresent   bool
	SkipModeFrame     [2]int
	AllowWarpedMotion bool
	ReducedTxSet      bool

	GmType   [spec.TOTAL_REFS_PER_FRAME]int
	GmParams [spec.TOTAL_REFS_PER_FRAME][6]int

	FilmGrain FilmGrainParams

	// temporal/spatial ids of the containing OBU
	TemporalID, SpatialID int
}
