package perfmetrics

import (
	"math"
	"slices"
)

const analysisExactSamples = 64

// Keep small samples exact. Larger distributions use 32 fixed relative-width
// bins per power of two, so their counts can be merged across arbitrary windows.
type analysisDistribution struct {
	Values []float64   `json:"v,omitempty"`
	Bins   map[int]int `json:"b,omitempty"`
}

func analysisBin(value float64) int {
	if value == 0 {
		return math.MinInt32
	}
	fraction, exponent := math.Frexp(value)
	return exponent*32 + int(fraction*64) - 32
}

func analysisBinValue(bin int) float64 {
	if bin == math.MinInt32 {
		return 0
	}
	offset := (bin%32 + 32) % 32
	return math.Ldexp(0.5+(float64(offset)+0.5)/64, (bin-offset)/32)
}

func (d *analysisDistribution) add(value float64) {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	if d.Bins == nil && len(d.Values) < analysisExactSamples {
		d.Values = append(d.Values, value)
		return
	}
	d.toBins()
	d.Bins[analysisBin(value)]++
}

func (d *analysisDistribution) toBins() {
	if d.Bins != nil {
		return
	}
	d.Bins = make(map[int]int)
	for _, value := range d.Values {
		d.Bins[analysisBin(value)]++
	}
	d.Values = nil
}

func (d *analysisDistribution) merge(other *analysisDistribution) {
	if other.Bins == nil {
		for _, value := range other.Values {
			d.add(value)
		}
		return
	}
	d.toBins()
	for bin, count := range other.Bins {
		d.Bins[bin] += count
	}
}

func (d *analysisDistribution) percentiles() *[3]float64 {
	if d.Bins == nil {
		return percentiles(d.Values)
	}
	keys := make([]int, 0, len(d.Bins))
	total := 0
	for bin, count := range d.Bins {
		keys = append(keys, bin)
		total += count
	}
	if total == 0 {
		return nil
	}
	slices.Sort(keys)
	valueAt := func(rank int) float64 {
		for _, bin := range keys {
			rank -= d.Bins[bin]
			if rank < 0 {
				return analysisBinValue(bin)
			}
		}
		return analysisBinValue(keys[len(keys)-1])
	}
	var result [3]float64
	for i, quantile := range [...]float64{0.5, 0.95, 0.99} {
		pos := quantile * float64(total-1)
		lo, hi := int(pos), int(math.Ceil(pos))
		lower, upper := valueAt(lo), valueAt(hi)
		result[i] = lower + (upper-lower)*(pos-float64(lo))
	}
	return &result
}
