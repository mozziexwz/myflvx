package udp

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func TestReadDeadlineIsLocalToPeer(t *testing.T) {
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := NewListener(socket, &ListenConfig{Backlog: 2, ReadQueueSize: 2, ReadBufferSize: 64, TTL: time.Minute, Keepalive: true})
	defer ln.Close()
	timer := time.AfterFunc(5*time.Second, func() { ln.Close() })
	defer timer.Stop()
	connect := func() (net.Conn, net.Conn) {
		t.Helper()
		client, err := net.Dial("udp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return client, peer
	}
	_, a := connect()
	buf := make([]byte, 16)
	if _, err := a.Read(buf); err != nil {
		t.Fatal(err)
	}
	checkOtherPeer := func() {
		t.Helper()
		client, b := connect()
		if n, err := b.Read(buf); err != nil || string(buf[:n]) != "ping" {
			t.Fatalf("second peer read: %v", err)
		}
		if _, err := b.Write([]byte("pong")); err != nil {
			t.Fatal(err)
		}
		if n, err := client.Read(buf); err != nil || string(buf[:n]) != "pong" {
			t.Fatalf("second peer reply: %v", err)
		}
	}
	for _, set := range []func(time.Time) error{a.SetReadDeadline, a.SetDeadline} {
		if err := set(time.Now().Add(10 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected timeout: %v", err)
		}
		checkOtherPeer()
	}
	if err := a.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	checkOtherPeer()
}
