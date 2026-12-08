package privguard

import "strings"

// Masker masks only secrets inside a text (D-335, PR-12): the P1 secret rules
// (known token formats, private keys, URL credentials) and the exact values
// foreman holds. Paths, addresses, emails and business data are left alone,
// unlike the P2 identity rules. The matched text is replaced in place, so the
// rest of a line survives.
type Masker struct{ sc *Scanner }

// NewMasker builds a Masker; own are exact secret values to mask wherever they
// appear (values shorter than 8 bytes are ignored, as for Config.OwnSecrets).
func NewMasker(own []string) (*Masker, error) {
	sc, err := New(Config{SecretsOnly: true, OwnSecrets: own})
	if err != nil {
		return nil, err
	}
	return &Masker{sc: sc}, nil
}

// Mask replaces each secret with [REDACTED:<rule>] and returns the rule name
// of every replacement in order. It never returns a matched value.
func (m *Masker) Mask(text string) (string, []string) {
	var kinds []string
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		hs := m.sc.hits(line)
		if len(hs) == 0 {
			continue
		}
		var b strings.Builder
		pos := 0
		for _, h := range hs {
			b.WriteString(line[pos:h.s])
			b.WriteString("[REDACTED:" + h.kind + "]")
			kinds = append(kinds, h.kind)
			pos = h.e
		}
		b.WriteString(line[pos:])
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n"), kinds
}
