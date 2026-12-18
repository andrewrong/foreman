package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// D-503 limits of one screenshot.
const (
	shotTimeout      = 20 * time.Second // the page work: load, settle, screenshot
	shotStartTimeout = 60 * time.Second // the browser start, a race for CPU, apart from the page work (D-508)
	shotPNGMax       = 8 << 20
	shotDefaultWidth = 1280
	shotMinWidth     = 200
	shotMaxWidth     = 3840
	shotListMax      = 50  // console and failed-request lines each
	shotLineMax      = 300 // bytes of one such line
)

// ShotSpec is what the browser is asked to load: one URL on a loopback
// registered target, at one viewport width.
type ShotSpec struct {
	URL   string
	Width int
}

// ShotResult is what the page produced: its status, the PNG, and what it
// logged to the console or failed to load.
type ShotResult struct {
	Status  int
	PNG     []byte
	Console []string
	Failed  []string
}

// ShotReply is the answer to a shot call as it crosses the API: masked text
// for the caller to print, and the image (not touched by masking).
type ShotReply struct {
	Text string `json:"text"`
	PNG  []byte `json:"png"`
}

// FormatShotReply renders r for the API reply message.
func FormatShotReply(r ShotReply) string {
	b, _ := json.Marshal(r)
	return string(b)
}

// ParseShotReply reads what FormatShotReply wrote.
func ParseShotReply(s string) (ShotReply, error) {
	var r ShotReply
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return ShotReply{}, errors.New("malformed shot reply")
	}
	return r, nil
}

// shot loads one registered loopback page in a headless browser outside the
// caller's sandbox and returns the PNG. The page is only read: the target
// and path rules are those of http (D-444), the browser may fetch only GETs
// from the same host and port, and nothing is clicked or submitted.
func (b *Broker) shot(ctx context.Context, p *schema.Project, r Request) (outcome, error) {
	raw, ok := b.httpTarget(p, r)
	if !ok {
		return outcome{}, &Denied{"unknown-http", "not a known http name: " + r.Target}
	}
	u, err := url.Parse(raw)
	if err != nil || !loopback(u) {
		return outcome{}, &Denied{"non-loopback", "the target is not a loopback address"}
	}
	digest := "SHOT " + r.Target
	if r.Path != "" {
		digest += " " + r.Path
		if u, err = underBase(u, r.Path); err != nil {
			return outcome{digest: digest}, &Denied{"bad-path", err.Error()}
		}
	}
	width := r.Width
	if width == 0 {
		width = shotDefaultWidth
	}
	digest += fmt.Sprintf(" width=%d", width)
	if width < shotMinWidth || width > shotMaxWidth {
		return outcome{digest: digest}, &Denied{"bad-width", fmt.Sprintf("--width must be %d..%d", shotMinWidth, shotMaxWidth)}
	}

	ctx, cancel := context.WithDeadline(ctx, b.Clock.Now().Add(shotStartTimeout+shotTimeout)) // real-clock: bounds a real browser; the deadline value comes from Deps.Clock
	defer cancel()
	run := b.Shot
	if run == nil {
		run = b.runBrowser
	}
	res, err := run(ctx, ShotSpec{URL: u.String(), Width: width})
	if err != nil {
		return outcome{digest: digest}, err
	}
	digest += fmt.Sprintf(" png=%dB", len(res.PNG))
	if len(res.PNG) > shotPNGMax {
		return outcome{digest: digest}, &Denied{"too-large", fmt.Sprintf("the screenshot is %d bytes, over the %d MiB cap; use a smaller --width or a shorter page", len(res.PNG), shotPNGMax>>20)}
	}
	lines := []string{fmt.Sprintf("HTTP %d shot of %s%s (width %d, %d bytes)", res.Status, r.Target, r.Path, width, len(res.PNG))}
	con, cut1 := capLines("console", res.Console)
	bad, cut2 := capLines("failed", res.Failed)
	lines = append(append(lines, con...), bad...)
	return outcome{
		text: strings.Join(lines, "\n"), png: res.PNG, digest: digest, access: "-",
		rows: len(res.Console) + len(res.Failed), trunc: cut1 || cut2,
	}, nil
}

// capLines turns entries into "<kind>: <entry>" lines: at most shotListMax,
// each at most shotLineMax bytes, one line saying how many were left out.
func capLines(kind string, entries []string) ([]string, bool) {
	var out []string
	cut := false
	for i, e := range entries {
		if i == shotListMax {
			out = append(out, fmt.Sprintf("... %d more %s lines", len(entries)-i, kind))
			cut = true
			break
		}
		e = strings.NewReplacer("\r", " ", "\n", " ").Replace(e)
		if len(e) > shotLineMax {
			e, cut = strings.ToValidUTF8(e[:shotLineMax], "")+"...", true
		}
		out = append(out, kind+": "+e)
	}
	return out, cut
}
