// Package machine reads how busy the Mac is and decides whether that can be why a test failed.
package machine

import "fmt"

// A test that failed on an overloaded Mac may be one that had too little time. Both limits are about the moment of the
// failure. The failures that led to this rule had a load of 32 to 198 on 10 cores, 3 to 20 per core, and the same commits
// had passed on a quieter Mac; a test runner alone, with one process per core, stays near 1 per core.
const (
	overloadedPerCore = 2.0     // 1-minute load average per core, from here on
	overloadedMemory  = Warning // memory pressure, from here on: the Mac then compresses and swaps
)

// The levels of the kernel's memory pressure, and what the display and the screen can be.
const (
	Normal   = "normal"
	Warning  = "warning"
	Critical = "critical"
	On       = "on"
	Off      = "off"
	Locked   = "locked"
	Unlocked = "unlocked"
	Unknown  = "unknown" // for all of them: it could not be read
)

// Reading is the state of the Mac at one moment. What could not be read is Unknown, nil or 0, never a guess.
type Reading struct {
	Load    *Load  `json:"load"`
	Cores   int    `json:"cores"`
	Memory  string `json:"memoryPressure"`
	Swap    *Swap  `json:"swap"`
	Display string `json:"display"`
	Screen  string `json:"screen"`
}

// Overloaded says whether the Mac was so busy that a test could fail for that alone. An unknown value is no reason.
func (r Reading) Overloaded() bool {
	if r.Load != nil && r.Cores > 0 && r.Load[0]/float64(r.Cores) >= overloadedPerCore {
		return true
	}
	return r.Memory == overloadedMemory || r.Memory == Critical
}

// String has every value on one line, without parentheses: the verdict line puts it into some.
func (r Reading) String() string {
	swap := "swap unknown"
	if r.Swap != nil {
		const gigabyte = 1 << 30
		swap = fmt.Sprintf("swap %.1f/%.1f GB", float64(r.Swap.Used)/gigabyte, float64(r.Swap.Total)/gigabyte)
	}
	screen := r.Screen
	if screen == Unknown {
		screen = "lock unknown"
	}
	return fmt.Sprintf("%s, memory %s, %s, display %s, %s", r.load(), r.Memory, swap, r.Display, screen)
}

// short is what Overloaded judges by, but for the cores.
func (r Reading) short() string {
	load := "unknown"
	if r.Load != nil {
		load = fmt.Sprintf("%.1f", r.Load[0])
	}
	return "load " + load + ", memory " + r.Memory
}

func (r Reading) load() string {
	if r.Load == nil {
		return "load unknown"
	}
	return "load " + r.averages() + r.cores()
}

func (r Reading) averages() string {
	return fmt.Sprintf("%.1f/%.1f/%.1f", r.Load[0], r.Load[1], r.Load[2])
}

func (r Reading) cores() string {
	if r.Cores == 0 {
		return " on unknown cores"
	}
	return fmt.Sprintf(" on %d cores", r.Cores)
}
