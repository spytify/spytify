package capture

import "testing"

func TestMetadataValue(t *testing.T) {
	for out, want := range map[string]string{
		"Found \"default\" metadata 31\n": "",
		"Found \"default\" metadata 31\nupdate: id:45 key:'target.object' value:'headset' type:''\n": "headset",
		"update: id:45 key:'target.object' value:'-1' type:'Spa:Id'\n":                               "",
	} {
		if got := metadataValue(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}
