//go:build !race

package rx

// RaceSlowdown scales time limits (Timeout here, the parser's time budget)
// so that race-detector builds, which run the patterns about 25 times
// slower, don't time out on real names. It is 1 in normal builds.
const RaceSlowdown = 1
