// Asks macOS.
package machine

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// screenLimit is for the program that asks for the display: on a Mac too busy to answer the display stays unknown.
const screenLimit = 5 * time.Second

// Read reads the Mac now. The load comes first: it is about this moment. Once ctx has ended nothing is waited for.
func Read(ctx context.Context) Reading {
	reading := Reading{Load: loadOf(sysctl("vm.loadavg", 24)), Memory: Unknown, Swap: swapOf(sysctl("vm.swapusage", 32))}
	if cores, err := syscall.SysctlUint32("hw.ncpu"); err == nil {
		reading.Cores = int(cores)
	}
	if level, err := syscall.SysctlUint32("kern.memorystatus_vm_pressure_level"); err == nil {
		reading.Memory = memoryOf(level)
	}
	ctx, cancel := context.WithTimeout(ctx, screenLimit)
	defer cancel()
	asked := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", screenScript)
	asked.WaitDelay = time.Second
	printed, _ := asked.Output() // without an answer both are unknown
	reading.Display, reading.Screen = screenOf(string(printed))
	return reading
}

// sysctl gives the bytes of a struct of this size, nil when it cannot be read. syscall.Sysctl takes it for a C string and
// drops one zero byte at its end.
func sysctl(name string, size int) []byte {
	value, err := syscall.Sysctl(name)
	if err != nil {
		return nil
	}
	raw := []byte(value)
	if len(raw) == size-1 {
		raw = append(raw, 0)
	}
	return raw
}
