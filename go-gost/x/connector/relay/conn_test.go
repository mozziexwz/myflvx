package relay

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/go-gost/relay"
)

func TestUDPReadFlushesHeader(t *testing.T) {
	for _, tc := range []struct {
		name  string
		retry bool
	}{{"first read", false}, {"retry after timeout", true}} {
		t.Run(tc.name, func(t *testing.T) {
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			c := &udpConn{Conn: client, wbuf: bytes.NewBufferString("header")}
			ready := make(chan struct{}, 1)
			defer close(ready)
			go func() {
				header := make([]byte, 6)
				if _, err := io.ReadFull(peer, header); err != nil || string(header) != "header" {
					return
				}
				<-ready
				resp := relay.Response{Version: relay.Version1, Status: relay.StatusOK}
				if _, err := resp.WriteTo(peer); err == nil {
					_, _ = peer.Write([]byte("\x00\x03one\x00\x03two"))
				}
			}()
			buf := make([]byte, 8)
			if tc.retry {
				if err := c.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("expected timeout, got %v", err)
				}
				if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			ready <- struct{}{}
			for _, want := range []string{"one", "two"} {
				n, err := c.Read(buf)
				if err != nil || string(buf[:n]) != want {
					t.Fatalf("want %q, got %q, %v", want, buf[:n], err)
				}
			}
		})
	}
}
