// Package lr implements the AV1 super-resolution upscaling process (spec
// 7.16) and the loop restoration filters (spec 7.17): the Wiener filter and
// the self-guided (SGRPROJ) filter.
//
// # Upscaling
//
// [UpscaleParams] derives stepX and initialSubpelX for one plane and
// [UpscaleRow] produces one upscaled row. The source row must contain valid
// samples for every column in [0, maxX], where maxX = (MiCols>>subX)*MI_SIZE-1
// as in the spec (this may exceed the downscaled plane width).
//
// # Loop restoration stripe buffer layout
//
// The restoration filters do not access frames directly. Instead the caller
// supplies a padded source buffer src (with stride srcStride) holding the
// values of the spec's "get source sample process" (7.17.6) for a block
// whose top-left sample is at plane position (x, y) and whose size is w x h:
//
//	src[r*srcStride + c] = get_source_sample(plane, x + c - 3, y + r - 3)
//	for r in [0, h+6), c in [0, w+6)
//
// i.e. 3 rows/columns of border on every side (Pad). The sample at
// src[(i+3)*srcStride + j+3] is therefore UpscaledCdefFrame[y+i][x+j]. This
// requires that all block rows y..y+h-1 lie within a single stripe
// [StripeStartY, StripeEndY] and that the whole block belongs to a single
// restoration unit (which holds for the spec's 4x4 iteration and for any
// larger stripe-aligned region of one unit). [BuildSource] fills such a
// buffer from UpscaledCdefFrame / UpscaledCurrFrame planes with exactly the
// spec semantics (edge clamping to PlaneEndX/PlaneEndY and the +-2 line limit
// outside the stripe).
//
// [Wiener] and [SelfGuided] write the w x h filtered block to dst.
// Scratch memory is held in a caller-owned [Scratch] which grows on demand
// and can be reused across calls without further allocation.
package lr
