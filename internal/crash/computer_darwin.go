package crash

import "golang.org/x/sys/unix"

// computerSysctls are the kernel's names for the system's version and
// build and the Mac's model and chip, such as 15.1.1, 24B91, Mac14,2 and
// Apple M2, under the keys of Sentry's os and device contexts.
var computerSysctls = []struct{ key, name string }{
	{"os.version", "kern.osproductversion"},
	{"os.build", "kern.osversion"},
	{"device.model", "hw.model"},
	{"device.cpu_description", "machdep.cpu.brand_string"},
}

// Computer is the macOS version and build and the Mac's model and chip,
// read from the kernel: what one the kernel does not give is left out.
// Apple's own code, such as its OpenGL in the window app, changes with
// them, and the model tells its built-in display and its graphics.
func Computer() map[string]string {
	facts := map[string]string{}
	for _, s := range computerSysctls {
		if v, err := unix.Sysctl(s.name); err == nil && v != "" {
			facts[s.key] = v
		}
	}
	return facts
}
