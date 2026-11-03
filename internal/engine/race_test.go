//go:build race

package engine

// raceEnabled skips timing assertions under the race detector, which slows
// the engine down several times.
const raceEnabled = true
