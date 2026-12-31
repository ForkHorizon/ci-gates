// What the system's raw answers mean. Anything unexpected is unknown.
package machine

import (
	"encoding/binary"
	"strings"
)

// loadOf reads struct loadavg of vm.loadavg: three uint32, four bytes of padding and the int64 they are scaled by.
func loadOf(raw []byte) *Load {
	const size = 24
	if len(raw) != size {
		return nil
	}
	scale := binary.LittleEndian.Uint64(raw[16:])
	if scale == 0 {
		return nil
	}
	var load Load
	for at := range load {
		load[at] = float64(binary.LittleEndian.Uint32(raw[4*at:])) / float64(scale)
	}
	return &load
}

// swapOf reads struct xsw_usage of vm.swapusage: total, available and used bytes as uint64, then two more fields.
func swapOf(raw []byte) *Swap {
	const size = 32
	if len(raw) != size {
		return nil
	}
	return &Swap{Total: binary.LittleEndian.Uint64(raw), Used: binary.LittleEndian.Uint64(raw[16:])}
}

// memoryOf names a level of kern.memorystatus_vm_pressure_level.
func memoryOf(level uint32) string {
	switch level {
	case 1:
		return Normal
	case 2:
		return Warning
	case 4:
		return Critical
	}
	return Unknown
}

// screenScript prints whether the main display sleeps and whether the screen is locked, each 0, 1 or ?. Both need the
// window server, which a program without cgo reaches only this way.
const screenScript = `ObjC.import("CoreGraphics");
const id = $.CGMainDisplayID(), session = ObjC.deepUnwrap(ObjC.castRefToObject($.CGSessionCopyCurrentDictionary()));
[id ? Number($.CGDisplayIsAsleep(id)) : "?", session ? Number(Boolean(session.CGSSessionScreenIsLocked)) : "?"].join(" ")`

// screenOf reads what screenScript printed.
func screenOf(printed string) (display, screen string) {
	display, screen = Unknown, Unknown
	asleep, locked, _ := strings.Cut(strings.TrimSpace(printed), " ")
	switch asleep {
	case "0":
		display = On
	case "1":
		display = Off
	}
	switch locked {
	case "0":
		screen = Unlocked
	case "1":
		screen = Locked
	}
	return display, screen
}
