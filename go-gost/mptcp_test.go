package main

import (
	"net"
	"testing"
)

func TestMultipathTCPDefault(t *testing.T) {
	var lc net.ListenConfig
	t.Setenv("GODEBUG", "")
	if lc.MultipathTCP() {
		t.Fatal("listeners must disable MPTCP by default")
	}
	t.Setenv("GODEBUG", "multipathtcp=1")
	if !lc.MultipathTCP() {
		t.Fatal("explicit MPTCP opt-in was ignored")
	}
}
