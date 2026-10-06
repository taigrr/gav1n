//go:build !gav1ntrace

package entropy

const traceEnabled = false

// Trace is unused without the gav1ntrace build tag.
var Trace func(v int, rng uint32, c0 int)
