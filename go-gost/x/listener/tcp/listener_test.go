package tcp

import (
	corelistener "github.com/go-gost/core/listener"
	xlogger "github.com/go-gost/x/logger"
	xmd "github.com/go-gost/x/metadata"
	"io"
	"net"
	"testing"
	"time"
)

func TestIPv6OnlyLoopback(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	}
	probe.Close()
	ln := NewListener(corelistener.AddrOption("[::]:0"), corelistener.LoggerOption(xlogger.NewLogger(xlogger.OutputOption(io.Discard))))
	if err := ln.Init(xmd.NewMetadata(map[string]any{"ipv6Only": true})); err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client, err := net.DialTimeout("tcp6", "[::1]:"+port, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = client.Write([]byte("in")); err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	accept := func() { conn, _ := ln.Accept(); accepted <- conn }
	go accept()
	var peer net.Conn
	select {
	case peer = <-accepted:
		if peer == nil {
			t.Fatal("accept failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no IPv6 connection")
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	if n, err := peer.Read(buf); err != nil || string(buf[:n]) != "in" {
		t.Fatalf("read %q: %v", buf[:n], err)
	}
	if _, err = peer.Write([]byte("out")); err != nil {
		t.Fatal(err)
	}
	if n, err := client.Read(buf); err != nil || string(buf[:n]) != "out" {
		t.Fatalf("reply %q: %v", buf[:n], err)
	}
	v4, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, time.Second)
	if err == nil {
		v4.Close()
		t.Fatal("IPv4 reached IPv6-only listener")
	}
}
