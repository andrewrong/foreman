//go:build race

package sched

// The race detector slows the property test about 20x; CI runs with -race and
// the test budget (TestTestBudget) is per package.
const smRaceBuild = true
