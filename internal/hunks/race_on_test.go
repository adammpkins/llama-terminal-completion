//go:build race

package hunks

const slowdown = 10 // the race detector makes the comparison many times slower
