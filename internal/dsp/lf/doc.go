// Package lf implements the AV1 deblocking loop filter sample kernels
// (spec 7.14.6) plus small pure helpers for the edge-level decisions
// (7.14.3 filter size, 7.14.4/7.14.5 strength and limits).
//
// The decoder walks the edges (7.14.2) and calls FilterEdge for a run of
// samples lying along one edge. Sample addressing:
//
//   - off is the index of q0 (the first sample on the "current" side of the
//     boundary, i.e. CurrFrame[y][x] in the spec) for the first sample of
//     the run.
//   - pitch is the index distance between taps across the edge (the spec's
//     (dx, dy) direction): 1 for vertical edges (pass 0), the plane stride
//     for horizontal edges (pass 1). p0 is at off-pitch, q1 at off+pitch.
//   - step is the index distance between consecutive samples along the edge
//     (the spec's (dy, dx)): the plane stride for vertical edges, 1 for
//     horizontal edges.
//
// filterLen is the spec's filterLen variable (4, 6, 8 or 16), see FilterLen.
// Only taps that the spec reads for that filterLen are accessed: 2 on each
// side for 4, 3 for 6, 4 for 8 and 7 (p6..q6) for 16.
package lf
