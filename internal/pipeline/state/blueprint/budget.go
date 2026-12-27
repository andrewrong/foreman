package blueprint

// Budget is the turn ceiling and cost cap a requirement, or one part of a
// bundle, starts with.
type Budget struct {
	Turns   int
	CostUSD float64
}

// BudgetOf is the tier of an estimate in changed lines (D-642); 0 means the
// spec carries no estimate.
func BudgetOf(estLines int) Budget {
	switch {
	case estLines >= 400:
		return Budget{Turns: 250, CostUSD: 15}
	case estLines >= 200:
		return Budget{Turns: 150, CostUSD: 8}
	}
	return Budget{Turns: 100, CostUSD: 5}
}

// baseCap is the cap the current budget started with; a machine stored before
// D-642 started with the smallest one.
func (m Machine) baseCap() float64 {
	if m.BaseCap > 0 {
		return m.BaseCap
	}
	return BudgetOf(0).CostUSD
}

// opusCapFactor widens the cost cap where the coder runs on Opus: Opus reaches
// the same dollar cap sooner (D-651).
const opusCapFactor = 1.5

// widenForOpus raises the current budget's cap once when a dispatch runs the
// coder on Opus. A cap already raised stays as it is, and so does one the raise
// would still leave at or below the spend (inv8).
func (m *Machine) widenForOpus() {
	bonus := (opusCapFactor - 1) * m.baseCap()
	if m.OpusCap || m.Raised() || m.CostCap+bonus <= m.CostTotal() {
		return
	}
	m.CostCap, m.BaseCap, m.OpusCap = m.CostCap+bonus, opusCapFactor*m.baseCap(), true
}
