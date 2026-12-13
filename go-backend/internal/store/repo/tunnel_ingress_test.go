package repo

import (
	"path/filepath"
	"testing"

	"go-backend/internal/store/model"
)

func TestIngressLegacySchemaAndAddressMapping(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	exec := func(sql string) {
		t.Helper()
		if err := r.db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE schema_version SET version=6")
	exec("ALTER TABLE tunnel DROP COLUMN in_ip_mode")
	exec("ALTER TABLE tunnel DROP COLUMN listen_family")
	exec("ALTER TABLE node DROP COLUMN capabilities")
	exec(`INSERT INTO node(id,name,secret,server_ip,server_ip_v6,port,http,tls,socks,created_time,status,inx) VALUES
 (1,'first','s1','192.0.2.1','2001:db8::1','1000-65535',1,1,1,1,1,1),
 (2,'second','s2','192.0.2.2','2001:db8::2','1000-65535',1,1,1,1,1,2)`)
	exec(`INSERT INTO tunnel(id,name,traffic_ratio,type,protocol,flow,created_time,updated_time,status,in_ip,inx) VALUES
 (1,'manual',1,1,'tls',1,1,1,1,'a.example.com,b.example.com',1),
 (2,'automatic',1,1,'tls',1,1,1,1,'192.0.2.1,[2001:db8::1]',2)`)
	exec(`INSERT INTO chain_tunnel(tunnel_id,node_id,chain_type,inx) VALUES(1,1,'1',1),(1,2,'1',2),(2,1,'1',1)`)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.db.Migrator().HasColumn(&model.Node{}, "Capabilities") {
		t.Fatal("missing node capabilities")
	}
	manual, err := r.GetTunnelRecord(1)
	if err != nil || manual.InIPMode != "custom" || manual.ListenFamily != "auto" {
		t.Fatalf("%+v %v", manual, err)
	}
	auto, err := r.GetTunnelRecord(2)
	if err != nil || auto.InIPMode != "auto" {
		t.Fatalf("%+v %v", auto, err)
	}
	exec("UPDATE tunnel SET listen_family='v6',in_ip='192.0.2.1' WHERE id=2")
	list, err := r.ListTunnels()
	if err != nil || len(list) != 2 || list[1]["inIp"] != "2001:db8::1" {
		t.Fatalf("stale auto ingress %v: %v", list, err)
	}
	exec(`INSERT INTO forward(id,user_id,user_name,name,tunnel_id,remote_addr,strategy,in_flow,out_flow,created_time,updated_time,status,inx)
 VALUES(1,1,'admin','test',1,'203.0.113.1:80','fifo',0,0,1,1,1,1)`)
	exec(`INSERT INTO forward_port(forward_id,node_id,port) VALUES(1,2,30002),(1,1,30001)`)
	check := func(want string) {
		t.Helper()
		got, port, err := resolveForwardIngress(r.db, 1)
		if err != nil || got != want || port.Int64 != 30001 {
			t.Fatalf("got %q port %v want %q err %v", got, port, want, err)
		}
	}
	check("a.example.com:30001,b.example.com:30002")
	exec("UPDATE tunnel SET in_ip='only.example.com' WHERE id=1")
	check("only.example.com:30001")
	exec("UPDATE tunnel SET in_ip='a.example.com,b.example.com,c.example.com' WHERE id=1")
	exec("UPDATE forward_port SET port=30001")
	check("a.example.com:30001,b.example.com:30001,c.example.com:30001")
}

func TestIngressLiteralFamilyAndCapabilities(t *testing.T) {
	for _, bad := range []string{"::ffff:192.0.2.2", "::ffff:c000:202", "::", "0.0.0.0", "a.example:443", "http://example.com", "a..com", "[::1]:80", "256.1.2.3"} {
		if _, err := ParseCustomTunnelInIPs(bad, "v6"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if ExtractNodeIPv6("", "192.0.2.1") != "" || ExtractNodeIPv4("", "[2001:db8::1]") != "" {
		t.Fatal("wrong legacy fallback")
	}
	if !NodeSupportsCapability("udp, IPv6Only", "ipv6only") || NodeSupportsCapability("noipv6only", "ipv6only") {
		t.Fatal("capability mismatch")
	}
}
