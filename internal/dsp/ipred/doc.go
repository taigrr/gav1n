// Package ipred implements the AV1 intra prediction kernels (spec 7.11.2),
// palette prediction (7.11.4) and chroma-from-luma prediction (7.11.5).
//
// # Caller responsibilities
//
// The decoder gathers the edge samples exactly as the first part of the spec
// "Intra prediction process" (7.11.2.1) describes and passes them in:
//
//   - above[i] = AboveRow[i] for i = 0..w+h-1 (len(above) >= w+h).
//   - left[i]  = LeftCol[i]  for i = 0..w+h-1 (len(left)  >= w+h).
//   - topLeft  = AboveRow[-1] (= LeftCol[-1]).
//
// This includes the substitution rules for unavailable edges
// ((1<<(BitDepth-1))-1 above, (1<<(BitDepth-1))+1 left, 1<<(BitDepth-1)
// corner, replication beyond aboveLimit/leftLimit). The edge arrays are
// never modified; edge filtering/upsampling operates on internal copies.
//
// Params carries the remaining spec variables:
//
//   - HaveLeft, HaveAbove: haveLeft / haveAbove of the transform block.
//   - AngleDelta: AngleDeltaY for plane 0, AngleDeltaUV otherwise
//     (range -3..3, multiplied by ANGLE_STEP internally).
//   - UseFilterIntra, FilterIntraMode: use_filter_intra and
//     filter_intra_mode. The caller must only set UseFilterIntra for plane 0.
//   - EnableEdgeFilter: enable_intra_edge_filter from the sequence header.
//   - SmoothNeighbor: filterType, the output of get_filter_type(plane)
//     (7.11.2.8): true if the above or left block uses a smooth mode.
//   - AboveInFrame: maxX - x + 1, LeftInFrame: maxY - y + 1 (number of
//     samples from the block origin to the right/bottom frame edge, used for
//     numPx in the edge filter).
//
// mode is the intra mode 0..12 (DC_PRED..PAETH_PRED). For UV_CFL_PRED the
// caller predicts with DC_PRED and then calls CflAC + CflPredict.
//
// Bit depth is passed explicitly (8, 10, 12). P is uint8 for 8-bit and
// uint16 otherwise.
package ipred
