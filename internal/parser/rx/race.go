//go:build race

package rx

// RaceSlowdown scales the time limits in race-detector builds, which run
// these patterns about 25 times slower; see the non-race definition.
// A 75 ms match budget can expire in a single CPU quota pause on CI.
// Allow several scheduler periods while keeping each match bounded.
const RaceSlowdown = 25
