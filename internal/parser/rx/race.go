//go:build race

package rx

// RaceSlowdown scales the time limits in race-detector builds, which run
// these patterns about 25 times slower; see the non-race definition.
const RaceSlowdown = 3
