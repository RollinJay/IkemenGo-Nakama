package main

import (
	"fmt"
	"strings"
	"testing"
)

// A small var map is dumped var by var, as fmt writes it.
func TestDebugVarMapSmall(t *testing.T) {
	m := map[int32]int32{3: 30, 1: 10, 2: -20}
	if got, want := debugVarMap(m), fmt.Sprint(m); got != want {
		t.Errorf("debugVarMap = %q, want %q", got, want)
	}
	f := map[int32]float32{1: 1.5, 0: -2}
	if got, want := debugFvarMap(f), fmt.Sprint(f); got != want {
		t.Errorf("debugFvarMap = %q, want %q", got, want)
	}
}

// A large var map is dumped as its size and a digest that does not depend on
// the map's order but changes when a var does.
func TestDebugVarMapLarge(t *testing.T) {
	const n = 42000
	a := make(map[int32]int32, n)
	b := make(map[int32]int32)
	for i := int32(0); i < n; i++ {
		a[i] = i % 7
	}
	for i := int32(n - 1); i >= 0; i-- {
		b[i] = i % 7
	}
	da, db := debugVarMap(a), debugVarMap(b)
	if da != db {
		t.Fatalf("same vars, different dumps: %q, %q", da, db)
	}
	if !strings.HasPrefix(da, "42000 vars, digest ") {
		t.Errorf("dump = %q, want the count and a digest", da)
	}
	b[123] = 5
	if debugVarMap(b) == da {
		t.Errorf("a changed var left the dump the same: %q", da)
	}
	b[123] = 123 % 7
	delete(b, 9)
	if debugVarMap(b) == da {
		t.Errorf("a removed var left the dump the same: %q", da)
	}

	f := make(map[int32]float32, n)
	for i := int32(0); i < n; i++ {
		f[i] = float32(i) / 3
	}
	df := debugFvarMap(f)
	f[7] += 1
	if debugFvarMap(f) == df {
		t.Errorf("a changed fvar left the dump the same: %q", df)
	}
}

// Swapping the values of two vars changes the digest.
func TestDebugVarMapSwap(t *testing.T) {
	a := make(map[int32]int32, debugVarMapFull+1)
	for i := int32(0); i <= debugVarMapFull; i++ {
		a[i] = i
	}
	d := debugVarMap(a)
	a[0], a[1] = a[1], a[0]
	if debugVarMap(a) == d {
		t.Errorf("swapped vars left the dump the same: %q", d)
	}
}
