// Package cdef implements the AV1 constrained directional enhancement
// filter kernels: the CDEF direction process (spec 7.15.2) and the CDEF
// filter process (7.15.3).
//
// # Padded source layout
//
// Filter reads its input from a caller-prepared []uint16 buffer (for all
// bit depths) rather than from the frame, so that the decoder resolves
// availability (is_inside_filter_region, frame/tile/64x64 skip edges) once:
//
//   - src[srcOff + y*srcStride + x] is CurrFrame[plane][y0+y][x0+x] for the
//     block's top-left (x0, y0), y in [0,h), x in [0,w).
//   - A border of Border (2) samples on every side must be addressable:
//     y in [-2, h+2), x in [-2, w+2). So srcOff >= 2*srcStride+2 and
//     srcStride >= w+4.
//   - Samples for which CdefAvailable would be 0 must hold VeryLarge.
//     Inside the block every sample must be a real pixel value.
//
// Output goes to dst (the CdefFrame) as P samples. w and h are 8 or 4.
//
// damping must be the spec value (CdefDamping + coeffShift for luma, minus
// one for chroma), i.e. at most 10; this keeps the VeryLarge sentinel's
// constrain() contribution at zero in the vector path.
package cdef
