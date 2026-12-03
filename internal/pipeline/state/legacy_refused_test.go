package state

import (
	"errors"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func submitted(id string, flow model.Flow) model.Requirement {
	return model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Spec: testSpec(), Branch: "foreman/" + id, Hold: model.HoldNone,
		Status: model.StatusSubmitted, Size: model.SizeS, Flow: flow}
}

// TestLegacyRequirementCreationRefused: asking for the legacy flow, by the
// requirement or by the configured default, is an explicit error and writes
// nothing (D-260).
func TestLegacyRequirementCreationRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		cfg  string
		flow model.Flow
		call func(e *env, eng *Engine, r model.Requirement) error
	}{
		{"submit names legacy", "blueprint", model.FlowLegacy, func(e *env, eng *Engine, r model.Requirement) error {
			return eng.SubmitRequirement(e.ctx, e.db, r, nil)
		}},
		{"submit takes legacy default", "legacy", "", func(e *env, eng *Engine, r model.Requirement) error {
			return eng.SubmitRequirement(e.ctx, e.db, r, nil)
		}},
		{"draft names legacy", "blueprint", model.FlowLegacy, func(e *env, eng *Engine, r model.Requirement) error {
			return eng.InsertDraft(e.ctx, e.db, r)
		}},
		{"draft takes legacy default", "legacy", "", func(e *env, eng *Engine, r model.Requirement) error {
			return eng.InsertDraft(e.ctx, e.db, r)
		}},
	} {
		e := newEnv(t)
		eng := NewEngine(e.clk, Config{DefaultFlow: c.cfg})
		err := c.call(e, eng, submitted("R-x-1", c.flow))
		if !errors.Is(err, ErrLegacyFlow) {
			t.Errorf("%s: err = %v, want ErrLegacyFlow", c.name, err)
		}
		var n int
		e.read(`SELECT COUNT(*) FROM requirements`, nil, &n)
		if n != 0 {
			t.Errorf("%s: %d rows written", c.name, n)
		}
	}
	// the blueprint default still creates a blueprint requirement.
	e := newEnv(t)
	eng := NewEngine(e.clk, Config{DefaultFlow: "blueprint"})
	if err := eng.SubmitRequirement(e.ctx, e.db, submitted("R-x-2", ""), nil); err != nil {
		t.Fatal(err)
	}
	var flow string
	e.read(`SELECT flow FROM requirements WHERE id = 'R-x-2'`, nil, &flow)
	if flow != "blueprint" {
		t.Errorf("flow = %q", flow)
	}
}

// TestUnknownFlowIsAnError: a flow other than blueprint (and legacy, refused
// above) is an error, never silently stored as the legacy or blueprint flow;
// an engine with no default flow configured creates blueprint requirements, not
// legacy ones (D-262).
func TestUnknownFlowIsAnError(t *testing.T) {
	t.Parallel()
	for _, call := range []func(e *env, eng *Engine, r model.Requirement) error{
		func(e *env, eng *Engine, r model.Requirement) error {
			return eng.SubmitRequirement(e.ctx, e.db, r, nil)
		},
		func(e *env, eng *Engine, r model.Requirement) error { return eng.InsertDraft(e.ctx, e.db, r) },
	} {
		e := newEnv(t)
		eng := NewEngine(e.clk, Config{DefaultFlow: "blueprint"})
		if err := call(e, eng, submitted("R-x-3", "waterfall")); err == nil {
			t.Error("an unknown flow was accepted")
		}
		var n int
		e.read(`SELECT COUNT(*) FROM requirements`, nil, &n)
		if n != 0 {
			t.Errorf("%d rows written for an unknown flow", n)
		}
	}
	e := newEnv(t)
	eng := NewEngine(e.clk, Config{}) // no default flow configured
	if err := eng.SubmitRequirement(e.ctx, e.db, submitted("R-x-4", ""), nil); err != nil {
		t.Fatalf("empty default flow: %v", err)
	}
	var flow string
	e.read(`SELECT flow FROM requirements WHERE id = 'R-x-4'`, nil, &flow)
	if flow != "blueprint" {
		t.Errorf("flow = %q with no default configured, want blueprint", flow)
	}
}
