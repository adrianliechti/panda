//go:build linux || darwin || windows

package wasm

import "testing"

// TestNativeFarBranches compiles random functions with every conditional
// branch in the form that reaches far, which only large functions need.
func TestNativeFarBranches(t *testing.T) {
	alwaysFar = true
	defer func() { alwaysFar = false }()
	checkRandom(t, 100)
}
