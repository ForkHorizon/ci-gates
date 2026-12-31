// The parts of a reading that are more than one value.
package machine

// Load has the load averages of the last 1, 5 and 15 minutes.
type Load [3]float64

// Swap is in bytes.
type Swap struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}
