//go:build race

package msgfile

// raceOn: the race detector keeps shadow memory, about four times the resident set.
const raceOn = true
