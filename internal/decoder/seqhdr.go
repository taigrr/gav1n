package decoder

import (
	"errors"
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// Errors returned by the decoder.
var (
	ErrInvalid     = errors.New("av1: invalid bitstream")
	ErrUnsupported = errors.New("av1: unsupported feature")
)

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

// OBU types.
const (
	obuSequenceHeader       = 1
	obuTemporalDelimiter    = 2
	obuFrameHeader          = 3
	obuTileGroup            = 4
	obuMetadata             = 5
	obuFrame                = 6
	obuRedundantFrameHeader = 7
	obuTileList             = 8
	obuPadding              = 15
)

// OperatingPoint describes one operating point of the sequence header.
type OperatingPoint struct {
	Idc                     int
	SeqLevelIdx             int
	SeqTier                 int
	DecoderModelPresent     bool
	DecoderBufferDelay      int
	EncoderBufferDelay      int
	LowDelayModeFlag        bool
	InitialDisplayDelayPres bool
	InitialDisplayDelay     int
}

// SequenceHeader is the parsed sequence_header_obu.
type SequenceHeader struct {
	Profile                        int
	StillPicture                   bool
	ReducedStillPictureHeader      bool
	TimingInfoPresent              bool
	NumUnitsInDisplayTick          uint32
	TimeScale                      uint32
	EqualPictureInterval           bool
	NumTicksPerPictureMinus1       uint32
	DecoderModelInfoPresent        bool
	BufferDelayLengthMinus1        int
	NumUnitsInDecodingTick         uint32
	BufferRemovalTimeLenMinus1     int
	FramePresentationTimeLenMinus1 int
	InitialDisplayDelayPresent     bool
	OperatingPoints                []OperatingPoint
	OperatingPointIdc              int

	FrameWidthBits, FrameHeightBits int
	MaxFrameWidth, MaxFrameHeight   int
	FrameIDNumbersPresent           bool
	DeltaFrameIDLengthMinus2        int
	AdditionalFrameIDLengthMinus1   int
	Use128x128                      bool
	EnableFilterIntra               bool
	EnableIntraEdgeFilter           bool
	EnableInterintraCompound        bool
	EnableMaskedCompound            bool
	EnableWarpedMotion              bool
	EnableDualFilter                bool
	EnableOrderHint                 bool
	EnableJntComp                   bool
	EnableRefFrameMvs               bool
	SeqForceScreenContentTools      int
	SeqForceIntegerMv               int
	OrderHintBits                   int
	EnableSuperres                  bool
	EnableCdef                      bool
	EnableRestoration               bool
	FilmGrainParamsPresent          bool

	// color_config
	BitDepth                int
	MonoChrome              bool
	NumPlanes               int
	ColorPrimaries          int
	TransferCharacteristics int
	MatrixCoefficients      int
	ColorRange              int
	SubsamplingX            int
	SubsamplingY            int
	ChromaSamplePosition    int
	SeparateUVDeltaQ        bool
}

func parseSequenceHeader(r *bitio.Reader, operatingPoint int) (*SequenceHeader, error) {
	s := &SequenceHeader{}
	s.Profile = r.F(3)
	if s.Profile > 2 {
		return nil, invalidf("seq_profile %d", s.Profile)
	}
	s.StillPicture = r.Bool()
	s.ReducedStillPictureHeader = r.Bool()
	if s.ReducedStillPictureHeader {
		s.OperatingPoints = []OperatingPoint{{SeqLevelIdx: r.F(5)}}
	} else {
		s.TimingInfoPresent = r.Bool()
		if s.TimingInfoPresent {
			s.NumUnitsInDisplayTick = uint32(r.F(32))
			s.TimeScale = uint32(r.F(32))
			s.EqualPictureInterval = r.Bool()
			if s.EqualPictureInterval {
				s.NumTicksPerPictureMinus1 = r.UVLC()
			}
			s.DecoderModelInfoPresent = r.Bool()
			if s.DecoderModelInfoPresent {
				s.BufferDelayLengthMinus1 = r.F(5)
				s.NumUnitsInDecodingTick = uint32(r.F(32))
				s.BufferRemovalTimeLenMinus1 = r.F(5)
				s.FramePresentationTimeLenMinus1 = r.F(5)
			}
		}
		s.InitialDisplayDelayPresent = r.Bool()
		cnt := r.F(5) + 1
		s.OperatingPoints = make([]OperatingPoint, cnt)
		for i := range s.OperatingPoints {
			op := &s.OperatingPoints[i]
			op.Idc = r.F(12)
			op.SeqLevelIdx = r.F(5)
			if op.SeqLevelIdx > 7 {
				op.SeqTier = r.F(1)
			}
			if s.DecoderModelInfoPresent {
				op.DecoderModelPresent = r.Bool()
				if op.DecoderModelPresent {
					n := s.BufferDelayLengthMinus1 + 1
					op.DecoderBufferDelay = r.F(n)
					op.EncoderBufferDelay = r.F(n)
					op.LowDelayModeFlag = r.Bool()
				}
			}
			if s.InitialDisplayDelayPresent {
				op.InitialDisplayDelayPres = r.Bool()
				if op.InitialDisplayDelayPres {
					op.InitialDisplayDelay = r.F(4) + 1
				}
			}
		}
	}
	if operatingPoint < 0 || operatingPoint >= len(s.OperatingPoints) {
		operatingPoint = 0
	}
	s.OperatingPointIdc = s.OperatingPoints[operatingPoint].Idc
	s.FrameWidthBits = r.F(4) + 1
	s.FrameHeightBits = r.F(4) + 1
	s.MaxFrameWidth = r.F(s.FrameWidthBits) + 1
	s.MaxFrameHeight = r.F(s.FrameHeightBits) + 1
	if !s.ReducedStillPictureHeader {
		s.FrameIDNumbersPresent = r.Bool()
	}
	if s.FrameIDNumbersPresent {
		s.DeltaFrameIDLengthMinus2 = r.F(4)
		s.AdditionalFrameIDLengthMinus1 = r.F(3)
	}
	s.Use128x128 = r.Bool()
	s.EnableFilterIntra = r.Bool()
	s.EnableIntraEdgeFilter = r.Bool()
	if s.ReducedStillPictureHeader {
		s.SeqForceScreenContentTools = spec.SELECT_SCREEN_CONTENT_TOOLS
		s.SeqForceIntegerMv = spec.SELECT_INTEGER_MV
	} else {
		s.EnableInterintraCompound = r.Bool()
		s.EnableMaskedCompound = r.Bool()
		s.EnableWarpedMotion = r.Bool()
		s.EnableDualFilter = r.Bool()
		s.EnableOrderHint = r.Bool()
		if s.EnableOrderHint {
			s.EnableJntComp = r.Bool()
			s.EnableRefFrameMvs = r.Bool()
		}
		if r.Bool() {
			s.SeqForceScreenContentTools = spec.SELECT_SCREEN_CONTENT_TOOLS
		} else {
			s.SeqForceScreenContentTools = r.F(1)
		}
		if s.SeqForceScreenContentTools > 0 {
			if r.Bool() {
				s.SeqForceIntegerMv = spec.SELECT_INTEGER_MV
			} else {
				s.SeqForceIntegerMv = r.F(1)
			}
		} else {
			s.SeqForceIntegerMv = spec.SELECT_INTEGER_MV
		}
		if s.EnableOrderHint {
			s.OrderHintBits = r.F(3) + 1
		}
	}
	s.EnableSuperres = r.Bool()
	s.EnableCdef = r.Bool()
	s.EnableRestoration = r.Bool()
	parseColorConfig(r, s)
	s.FilmGrainParamsPresent = r.Bool()
	if r.Err != nil {
		return nil, invalidf("truncated sequence header")
	}
	return s, nil
}

func parseColorConfig(r *bitio.Reader, s *SequenceHeader) {
	highBitdepth := r.Bool()
	s.BitDepth = 8
	if s.Profile == 2 && highBitdepth {
		if r.Bool() {
			s.BitDepth = 12
		} else {
			s.BitDepth = 10
		}
	} else if highBitdepth {
		s.BitDepth = 10
	}
	if s.Profile != 1 {
		s.MonoChrome = r.Bool()
	}
	s.NumPlanes = 3
	if s.MonoChrome {
		s.NumPlanes = 1
	}
	if r.Bool() {
		s.ColorPrimaries = r.F(8)
		s.TransferCharacteristics = r.F(8)
		s.MatrixCoefficients = r.F(8)
	} else {
		s.ColorPrimaries = spec.CP_UNSPECIFIED
		s.TransferCharacteristics = spec.TC_UNSPECIFIED
		s.MatrixCoefficients = spec.MC_UNSPECIFIED
	}
	switch {
	case s.MonoChrome:
		s.ColorRange = r.F(1)
		s.SubsamplingX, s.SubsamplingY = 1, 1
		s.ChromaSamplePosition = spec.CSP_UNKNOWN
		return
	case s.ColorPrimaries == spec.CP_BT_709 && s.TransferCharacteristics == spec.TC_SRGB &&
		s.MatrixCoefficients == spec.MC_IDENTITY:
		s.ColorRange = 1
	default:
		s.ColorRange = r.F(1)
		switch s.Profile {
		case 0:
			s.SubsamplingX, s.SubsamplingY = 1, 1
		case 1:
		default:
			if s.BitDepth == 12 {
				s.SubsamplingX = r.F(1)
				if s.SubsamplingX != 0 {
					s.SubsamplingY = r.F(1)
				}
			} else {
				s.SubsamplingX = 1
			}
		}
		if s.SubsamplingX != 0 && s.SubsamplingY != 0 {
			s.ChromaSamplePosition = r.F(2)
		}
	}
	s.SeparateUVDeltaQ = r.Bool()
}
