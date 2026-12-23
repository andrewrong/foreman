package schema

import (
	"strings"
	"testing"
)

// test:model-map-config (D-582): [models] in runtime.toml maps the opus,
// sonnet and haiku aliases to full model ids; an absent or empty key is not
// set (the CLI default stays), a value with whitespace and an unknown key are
// refused naming the key.
func TestModelMapConfig(t *testing.T) {
	load := func(body string) (*Effective, error) {
		e := Defaults()
		return e, applyFile(e, "runtime.toml", []byte(body))
	}
	if got := Defaults().Runtime.Models.Env(); len(got) != 0 {
		t.Fatalf("unset [models] gave env %v, want none", got)
	}
	e, err := load("[models]\nopus = \"claude-opus-5-6\"\nsonnet = \"claude-sonnet-5-6\"\nhaiku = \"\"\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-5-6", "ANTHROPIC_DEFAULT_SONNET_MODEL": "claude-sonnet-5-6"}
	got := e.Runtime.Models.Env()
	if len(got) != len(want) || got["ANTHROPIC_DEFAULT_OPUS_MODEL"] != want["ANTHROPIC_DEFAULT_OPUS_MODEL"] || got["ANTHROPIC_DEFAULT_SONNET_MODEL"] != want["ANTHROPIC_DEFAULT_SONNET_MODEL"] {
		t.Fatalf("env %v, want %v (an empty haiku must stay unset)", got, want)
	}
	for body, key := range map[string]string{
		"[models]\nopus = \"claude opus\"\n": "models.opus",
		"[models]\nhaiku = \" \"\n":          "models.haiku",
		"[models]\nfable = \"x\"\n":          "models.fable",
	} {
		if _, err := load(body); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%q: err %v, want a refusal naming %s", body, err, key)
		}
	}
}
