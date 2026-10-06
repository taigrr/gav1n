//go:build gav1ntrace

package entropy

const traceEnabled = true

// Trace, when set, is called after every decoded symbol (debug builds only).
var Trace func(v int, rng uint32, c0 int)
