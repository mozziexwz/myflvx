package http

import (
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"net/http"
	"testing"
)

func TestApplyTarget(t *testing.T) {
	encode := func(host string) string {
		raw := []byte(host)
		data := binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(raw))
		return base64.RawURLEncoding.EncodeToString(base64.RawURLEncoding.AppendEncode(data, raw))
	}
	for _, tc := range []struct{ primary, alternate, want string }{
		{encode("one.test:80"), "", "one.test:80"},
		{"", encode("two.test"), "two.test"},
		{encode("one.test"), encode("two.test"), "two.test"},
		{encode("one.test"), "invalid", "one.test"},
		{"invalid", "", "original.test"},
	} {
		req, err := http.NewRequest("GET", "http://original.test/path?q=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Gost-Target", tc.primary)
		req.Header.Set("X-Gost-Target", tc.alternate)
		new(httpHandler).applyTarget(req)
		if req.Host != tc.want || req.URL.Host != tc.want || req.URL.RequestURI() != "/path?q=1" {
			t.Errorf("Host=%q URL=%v, want destination %q", req.Host, req.URL, tc.want)
		}
	}
}
