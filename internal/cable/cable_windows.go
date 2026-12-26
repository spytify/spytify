package cable

import (
	"golang.org/x/sys/windows/registry"
)

const (
	outputs = `SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render`
	// driverName is the name of the driver behind an output.
	driverName = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"
	driver     = "VB-Audio Virtual Cable"
	active     = 1
)

// Missing says whether Windows shows no active VB-CABLE output, the one the
// recorder looks for. It only reads.
func Missing() bool { return !installed() }

func installed() bool {
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, outputs, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer root.Close()
	ids, _ := root.ReadSubKeyNames(-1)
	for _, id := range ids {
		if isCable(root, id) {
			return true
		}
	}
	return false
}

func isCable(root registry.Key, id string) bool {
	out, err := registry.OpenKey(root, id, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer out.Close()
	if state, _, err := out.GetIntegerValue("DeviceState"); err != nil || state != active {
		return false
	}
	props, err := registry.OpenKey(out, "Properties", registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer props.Close()
	name, _, err := props.GetStringValue(driverName)
	return err == nil && name == driver
}
