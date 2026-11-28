//go:build race

package decide

// raceSample keeps one of every raceSample step combinations under the race
// detector, where the pure exhaustive decision sweep takes over a minute; a
// run without -race checks them all.
const raceSample = 17
