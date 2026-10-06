package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/entropy"
)

// Rates are expressed in 1/512 bit units (like libaom's av1_cost).
const (
	costShift = 9
	costOne   = 1 << costShift
)

// probCost[p] is the cost of an event of probability p/32768 for
// p in 1..32768, indexed by p>>3 (4096 entries).
var probCost [4097]int32

func init() {
	for i := 1; i <= 4096; i++ {
		p := float64(i<<3) / 32768
		probCost[i] = int32(math.Round(-math.Log2(p) * costOne))
	}
	probCost[0] = probCost[1]
}

func costProb(p int) int {
	return int(probCost[max(p>>3, 1)])
}

// symCost returns the rate of coding v from an inverted cdf with n symbols.
func symCost(cdf []uint16, v, n int) int {
	hi := 32768
	if v > 0 {
		hi = int(cdf[v-1])
	}
	lo := 0
	if v < n-1 {
		lo = int(cdf[v])
	}
	return costProb(hi - lo)
}

// sink is either an entropy encoder or a rate accumulator. In counting mode
// CDFs are not adapted.
type sink struct {
	enc      *entropy.Encoder // nil in adapt mode
	counting bool
	cost     int
	noUpdate bool // adapt mode: CDF updates disabled
}

func (s *sink) symbol(v int, cdf []uint16) {
	n := len(cdf) - 1
	if s.counting {
		s.cost += symCost(cdf, v, n)
		return
	}
	if s.enc == nil {
		if !s.noUpdate {
			entropy.Update(cdf, v, n)
		}
		return
	}
	s.enc.Symbol(v, cdf, n)
}

func (s *sink) boolInv(bit int, f uint32) {
	if s.counting {
		if bit != 0 {
			s.cost += costProb(32768 - int(f))
		} else {
			s.cost += costProb(int(f))
		}
		return
	}
	if s.enc != nil {
		s.enc.BoolInv(bit, f)
	}
}

func (s *sink) literal(v, n int) {
	if s.counting {
		s.cost += n * costOne
		return
	}
	if s.enc != nil {
		s.enc.Literal(v, n)
	}
}
