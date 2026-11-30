// Package turns finds waste in the kept session streams (D-166): it labels
// every turn of a Run as work, context-hunting, foreman housekeeping or
// environment, with a fixed rule table and no model, and attributes the
// cache-write tokens of the stream to those labels. The rules are in
// rules.go; this file reads the stream-json events of Claude Code.
package turns

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Class is what a turn was spent on.
type Class string

const (
	Work    Class = "work"    // reading or editing the files of the step, running its tests
	Context Class = "context" // hunting for context the program could have given
	Meta    Class = "meta"    // foreman's own bookkeeping: PR body, CI files, result check
	Env     Class = "env"     // toolchain lookups, installs, network
)

// Classes lists the classes in display order.
func Classes() []Class { return []Class{Work, Context, Meta, Env} }

// Name is the owner-facing name of the class.
func (c Class) Name() string {
	switch c {
	case Work:
		return "工作"
	case Context:
		return "找上下文"
	case Meta:
		return "foreman 杂事"
	case Env:
		return "环境"
	}
	return string(c)
}

// call is one tool call with its result.
type call struct {
	name   string
	input  map[string]any
	failed bool
	result string
	class  Class
}

// turn is one model response (all events of one message id).
type turn struct {
	cacheWrite int64
	calls      []*call
}

// parsed is what the stream holds.
type parsed struct {
	turns []*turn
	cost  float64
}

type streamEvent struct {
	Type    string  `json:"type"`
	Cost    float64 `json:"total_cost_usd"`
	Message struct {
		ID      string `json:"id"`
		Content []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     map[string]any  `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		} `json:"content"`
		Usage struct {
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// parse reads the stream; lines that are not JSON events are skipped. A
// message is split over several events with the same id: its tool calls are
// merged and its usage taken once.
func parse(r io.Reader) (*parsed, error) {
	p := &parsed{}
	byMsg := map[string]*turn{}
	byCall := map[string]*call{}
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var ev streamEvent
			if json.Unmarshal(line, &ev) == nil {
				p.add(&ev, byMsg, byCall)
			}
		}
		if err == io.EOF {
			return p, nil
		}
		if err != nil {
			return p, fmt.Errorf("turns: reading the stream: %w", err)
		}
	}
}

func (p *parsed) add(ev *streamEvent, byMsg map[string]*turn, byCall map[string]*call) {
	switch ev.Type {
	case "result":
		p.cost = ev.Cost
	case "assistant":
		id := ev.Message.ID
		t := byMsg[id]
		if t == nil || id == "" {
			t = &turn{cacheWrite: ev.Message.Usage.CacheCreation}
			p.turns = append(p.turns, t)
			if id != "" {
				byMsg[id] = t
			}
		}
		for _, c := range ev.Message.Content {
			if c.Type == "tool_use" {
				cl := &call{name: c.Name, input: c.Input}
				t.calls = append(t.calls, cl)
				byCall[c.ID] = cl
			}
		}
	case "user":
		for _, c := range ev.Message.Content {
			if cl := byCall[c.ToolUseID]; c.Type == "tool_result" && cl != nil {
				cl.failed, cl.result = c.IsError, resultText(c.Content)
			}
		}
	}
}

// resultText is the text of a tool result, which is a string or a list of
// blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, x := range blocks {
		b.WriteString(x.Text)
	}
	return b.String()
}
