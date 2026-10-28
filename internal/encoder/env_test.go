package encoder

import "os"

// GAV1N_SP adjusts every speed preset in tests and experiments run through
// go test (production code reads no environment).
func init() { testSpeedOverrides = os.Getenv("GAV1N_SP") }
