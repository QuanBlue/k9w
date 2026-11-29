//go:build race

package ai

// raceEnabled slows regexp matching by an order of magnitude; timing tests allow for it.
const raceEnabled = true
