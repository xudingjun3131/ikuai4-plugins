package main

import "testing"

func TestPortExcluded(t *testing.T) {
	c := DefaultConfig()
	c.ExcludePorts = []int{443, 8443}
	if err := c.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !c.PortExcluded(50000, 443) {
		t.Fatal("dport 443 should be excluded")
	}
	if !c.PortExcluded(443, 50000) {
		t.Fatal("sport 443 should be excluded")
	}
	if c.PortExcluded(50000, 3478) {
		t.Fatal("non-excluded port must pass")
	}
	bad := DefaultConfig()
	bad.ExcludePorts = []int{0}
	if err := bad.Validate(); err == nil {
		t.Fatal("port 0 should fail validation")
	}
	bad.ExcludePorts = []int{70000}
	if err := bad.Validate(); err == nil {
		t.Fatal("port 70000 should fail validation")
	}
}
