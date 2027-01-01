package capture

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spytify/spytify/internal/proc"
)

// The virtual output the player plays into for player.protect_output, and
// the streams that play it on the default output.
const (
	cableSink = "spytify-cable"
	cableIn   = "spytify-cable-input"
	cableOut  = "spytify-cable-output"
)

// cableSetup is what pw-cli is told. The output has a clock of its own, above
// any sound card's (priority.driver): the card follows it, so one that is
// unplugged, asleep or missing, as on a server, does not stop the recording.
// The streams to the default output are passive: they let the
// output rest once the player stops, and PipeWire then change its rate.
const cableSetup = `create-node adapter { factory.name=support.null-audio-sink node.name=` + cableSink + ` node.description=Spytify media.class=Audio/Sink audio.position=[ FL FR ] priority.session=1 priority.driver=30000 }
load-module libpipewire-module-loopback { audio.position=[ FL FR ] capture.props={ node.name=` + cableIn + ` stream.capture.sink=true target.object=` + cableSink + ` node.passive=true node.dont-reconnect=true } playback.props={ node.name=` + cableOut + ` node.description=Spytify node.passive=true } }
`

// pwCable is that output, made by a pw-cli of its own. It is there as long
// as pw-cli is, which Linux ends with spytifyd, crashed or killed included:
// PipeWire then puts the player back on the default output by itself.
type pwCable struct {
	cmd  *exec.Cmd
	done <-chan struct{} // closed once it ended
	// stream is the object id of the stream sent there, and own the output
	// its user had chosen for it, "" for none.
	stream int
	own    string
	stop   sync.Once
}

func openCable() (*pwCable, error) {
	if !have("pw-cli") || !have("pw-metadata") {
		return nil, errors.New("it needs PipeWire's pw-cli and pw-metadata")
	}
	c := &pwCable{cmd: proc.Command("pw-cli")}
	in, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if c.done, err = proc.StartTied(c.cmd); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(in, cableSetup); err != nil {
		c.close()
		return nil, err
	}
	// The policy routes to an output once it is in the graph, and the player
	// would not be heard without the way to the default one.
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && c.alive(); time.Sleep(50 * time.Millisecond) {
		_, sink := pipewireNodeID(cableSink)
		_, out := pipewireNodeID(cableOut)
		if sink && out {
			return c, nil
		}
	}
	c.close()
	return nil, errors.New("the virtual output did not appear")
}

func (c *pwCable) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// take sends a stream to the cable.
func (c *pwCable) take(id int) error {
	own := streamTarget(id)
	if own == cableSink {
		own = ""
	}
	if out, err := proc.Command("pw-metadata", strconv.Itoa(id), "target.object", cableSink).CombinedOutput(); err != nil {
		return fmt.Errorf("pw-metadata: %w %s", err, out)
	}
	c.stream, c.own = id, own
	return nil
}

// close gives the stream the output it had, then ends the cable.
func (c *pwCable) close() {
	c.stop.Do(func() {
		if c.stream != 0 && c.own != "" {
			_ = proc.Command("pw-metadata", strconv.Itoa(c.stream), "target.object", c.own).Run()
		} else if c.stream != 0 {
			_ = proc.Command("pw-metadata", "-d", strconv.Itoa(c.stream), "target.object").Run()
		}
		_ = c.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			_ = c.cmd.Process.Kill()
			<-c.done
		}
	})
}

// streamTarget is the output chosen for a stream, "" for the default one.
func streamTarget(id int) string {
	out, err := proc.Command("pw-metadata", strconv.Itoa(id), "target.object").Output()
	if err != nil {
		return ""
	}
	return metadataValue(string(out))
}

// metadataValue reads pw-metadata's
//
//	update: id:45 key:'target.object' value:'name' type:''
func metadataValue(out string) string {
	for line := range strings.Lines(out) {
		if _, rest, ok := strings.Cut(line, "key:'target.object' value:'"); ok {
			v, _, _ := strings.Cut(rest, "'")
			if v == "-1" {
				return ""
			}
			return v
		}
	}
	return ""
}
