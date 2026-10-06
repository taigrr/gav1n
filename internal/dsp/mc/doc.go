// Package mc implements the AV1 inter prediction DSP kernels (spec section
// 7.11.3): sub-pixel interpolation (scaled and unscaled), warped motion,
// overlapped block motion compensation, wedge / difference-weighted /
// inter-intra masks and the compound blending stages.
//
// # Data model
//
// Reference planes are passed as a flat sample slice ref []P with a stride
// refStride (in samples) together with lastX and lastY, the coordinates of the
// bottom-right valid sample of the reference plane (spec: lastX =
// ((RefUpscaledWidth + subX) >> subX) - 1, lastY = ((RefFrameHeight + subY) >>
// subY) - 1; for intra block copy use MiCols*MI_SIZE / MiRows*MI_SIZE as the
// spec describes). Every reference read is clamped into [0,lastX]x[0,lastY],
// so ref only has to cover that rectangle; index 0 of ref is sample (0,0).
//
// Predictions (the spec's preds[refList] arrays) are []int32 with a caller
// chosen stride. They hold the values after InterRound1, i.e. exactly the
// spec values; they are only turned into pixels by the output stages.
//
// Block dimensions are at most 128x128. All kernels are allocation free.
//
// # Decoding flow (predict_inter)
//
//  1. rnd := RoundingVars(bitDepth, isCompound)                    (7.11.3.2)
//  2. LOCALWARP: params, ok := WarpEstimation(...) then
//     _, ok = SetupShear(&params)                                   (7.11.3.8 / 7.11.3.6)
//     Global warp validity: _, globalValid := SetupShear(&gmParams).
//  3. Per reference:
//     - warp: BlockWarp(pred, ..., &params, x, y, w, h, subX, subY, rnd)
//     (x, y = plane position of the block; the 8x8 sub-block loop is internal)
//     - otherwise: startX, startY, stepX, stepY := ScaleMV(...) (7.11.3.3) and
//     BlockInterPred(pred, ..., startX, startY, stepX, stepY, w, h,
//     InterpFilters[1] (horizontal), InterpFilters[0] (vertical), rnd).
//     The w<=4 / h<=4 4-tap filter substitution is done internally.
//  4. Masks: WedgeMask(MiSize, wedge_sign, wedge_index) (luma-size, stride =
//     block width), DiffWeightMask (luma), InterIntraMask (current plane).
//     DistanceWeights(dist0, dist1) gives FwdWeight/BckWeight from
//     dist[i] = Abs(get_relative_dist(OrderHints[RefFrame[i]], OrderHint)).
//  5. Output into CurrFrame:
//     - single, no inter-intra: Put
//     - COMPOUND_AVERAGE: Avg; COMPOUND_DISTANCE: DistAvg
//     - COMPOUND_WEDGE / COMPOUND_DIFFWTD: MaskBlend (mask is luma-sized,
//     subX/subY of the current plane select mask subsampling)
//     - inter-intra: the intra prediction must already be in dst; call
//     InterIntraBlend. Pass subX=subY=0 unless wedge_interintra is set (spec:
//     "interintra && !wedge_interintra" uses the mask unsubsampled).
//  6. OBMC: for each neighbour predict with BlockInterPred (single rounding),
//     clip with Put into a pixel buffer, then OverlapBlend with
//     ObmcMask(predH) (pass 0, above) or ObmcMask(predW) (pass 1, left).
//
// SIMD fast paths (simd/archsimd, GOEXPERIMENT=simd on amd64 with AVX2 and
// arm64) accelerate the unscaled 8-tap filters and the compound averages; all
// paths are bit-exact with the spec reference in ref_test.go.
package mc
