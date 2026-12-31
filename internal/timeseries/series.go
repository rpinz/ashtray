package timeseries

// Series holds regularly spaced time-series values; NaN means missing data.
type Series struct {
	From, Until, Step int64
	Values            []float64
}
