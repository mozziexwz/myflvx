package contract_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httpserver "go-backend/internal/http"
	"go-backend/internal/http/handler"
	"go-backend/internal/store/repo"
)

type ingressFixture struct {
	t          *testing.T
	router     http.Handler
	r          *repo.Repository
	token, url string
}

func newIngressFixture(t *testing.T) *ingressFixture {
	t.Helper()
	secret := "ingress-contract"
	router, r := setupContractRouter(t, secret)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &ingressFixture{t, router, r, tokenFor(t, 1, "admin_user", 0, secret), server.URL}
}

func (f *ingressFixture) exec(query string, args ...any) {
	f.t.Helper()
	if err := f.r.DB().Exec(query, args...).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *ingressFixture) node(name, v6 string) int64 {
	id := insertMyflvxNode(f.t, f.r, name, name+"-secret", "198.51.100.20")
	f.exec("UPDATE node SET server_ip_v6=? WHERE id=?", v6, id)
	return id
}

func (f *ingressFixture) connect(name, caps string, fn func(string, json.RawMessage) (bool, string, interface{})) func() {
	f.t.Helper()
	if fn == nil {
		fn = func(string, json.RawMessage) (bool, string, interface{}) { return true, "OK", nil }
	}
	f.exec("UPDATE node SET version='pending' WHERE name=?", name)
	stop := startMockAgentWithData(f.t, f.url+"?caps="+caps, name+"-secret", fn)
	f.t.Cleanup(stop)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if mustQueryString(f.t, f.r, "SELECT version FROM node WHERE name=?", name) == "2.2.2" {
			if got := mustQueryString(f.t, f.r, "SELECT capabilities FROM node WHERE name=?", name); got != caps {
				f.t.Fatalf("capabilities = %q want %q", got, caps)
			}
			return stop
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatal("agent did not register")
	return nil
}

func (f *ingressFixture) api(path string, body, out any) {
	f.t.Helper()
	mustAPI(f.t, f.router, f.token, "/api/v1/"+path, body, out)
}

func (f *ingressFixture) reject(path string, body any, reason string) apiResult {
	f.t.Helper()
	res := callAPI(f.t, f.router, f.token, "/api/v1/"+path, body)
	if res.Code == 0 || !strings.Contains(res.Msg, reason) {
		f.t.Fatalf("%s expected error %q, got %+v", path, reason, res)
	}
	return res
}

func ingressRequest(name string, ids ...int64) map[string]any {
	nodes := []map[string]any{}
	for _, id := range ids {
		nodes = append(nodes, map[string]any{"nodeId": id})
	}
	return map[string]any{"name": name, "inNodeId": nodes, "type": 1, "ipPreference": "v6"}
}

func (f *ingressFixture) create(req map[string]any) int64 {
	f.t.Helper()
	f.api("tunnel/create", req, nil)
	id := int64(mustQueryInt(f.t, f.r, "SELECT id FROM tunnel WHERE name=?", req["name"]))
	req["id"] = id
	return id
}

func TestIngressPolicyCombinations(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("dual", "2001:db8::1")
	f.connect("dual", "ipv6only", nil)
	for _, tc := range []struct{ mode, family, raw, want string }{
		{"auto", "auto", "", "198.51.100.20,2001:db8::1"},
		{"auto", "v4", "", "198.51.100.20"},
		{"auto", "v6", "", "2001:db8::1"},
		{"custom", "v4", "entry.example.com", "entry.example.com"},
		{"custom", "v6", "entry.example.com", "entry.example.com"},
		{"custom", "auto", "[2001:db8::2]\n2001:db8::2", "2001:db8::2"},
	} {
		req := ingressRequest(tc.mode+"-"+tc.family, id)
		req["inIpMode"], req["listenFamily"], req["inIp"] = tc.mode, tc.family, tc.raw
		tid := f.create(req)
		for i := 0; i < 2; i++ {
			got, err := f.r.GetTunnelRecord(tid)
			if err != nil || got == nil || got.InIP != tc.want || got.InIPMode != tc.mode || got.ListenFamily != tc.family {
				t.Fatalf("%+v: got %+v %v", tc, got, err)
			}
			if i == 0 {
				delete(req, "inIp")
				delete(req, "inIpMode")
				delete(req, "listenFamily")
				req["name"] = req["name"].(string) + "-renamed"
				f.api("tunnel/update", req, nil)
			}
		}
	}
	req := ingressRequest("bad", id)
	req["inIpMode"], req["listenFamily"], req["inIp"] = "custom", "v6", "198.51.100.8"
	f.reject("tunnel/create", req, "入口地址")
	req["listenFamily"] = "other"
	f.reject("tunnel/create", req, "协议栈")
	req["listenFamily"] = "v4"
	req["inIpMode"] = "other"
	f.reject("tunnel/create", req, "地址来源")
	req = ingressRequest("legacy", id)
	req["inIp"] = "legacy.example.com"
	if got, _ := f.r.GetTunnelRecord(f.create(req)); got.InIPMode != "custom" {
		t.Fatalf("legacy mode %+v", got)
	}
}

func TestIngressAgentAndMultiEntryGuards(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("old", "2001:db8::1")
	req := ingressRequest("offline", id)
	req["listenFamily"] = "v6"
	f.reject("tunnel/create", req, "离线")
	f.connect("old", "ipv6only", nil)
	f.connect("old", "", nil)
	f.reject("tunnel/create", req, "升级")
	req["listenFamily"] = "v4"
	f.create(req)
	f.connect("old", "ipv6only", nil)
	v4 := f.node("v4", "")
	req = ingressRequest("both", id, v4)
	req["listenFamily"] = "v6"
	f.reject("tunnel/create", req, "IPv6")
	req["listenFamily"] = "auto"
	f.create(req)
	req["listenFamily"] = "v6"
	f.reject("tunnel/update", req, "IPv6")
	f.exec("UPDATE node SET tcp_listen_addr='10.0.0.1' WHERE id=?", id)
	req = ingressRequest("conflict", id)
	req["listenFamily"] = "v6"
	f.reject("tunnel/create", req, "监听地址")
}

func TestIngressConflictConfirmationNodeUpdateAndBackup(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("bind", "2001:db8::1")
	updates := make(chan string, 16)
	f.connect("bind", "ipv6only", func(cmd string, b json.RawMessage) (bool, string, any) {
		if cmd == "UpdateService" && strings.Contains(string(b), "ipv6Only") {
			updates <- string(b)
		}
		return true, "OK", nil
	})
	req := ingressRequest("binding", id)
	tid := f.create(req)
	for i, ip := range []string{"198.51.100.20", "2001:db8::1"} {
		f.api("forward/create", map[string]any{"name": "forward-" + ip, "tunnelId": tid, "inPort": 32001 + i, "inIp": ip, "remoteAddr": "203.0.113.1:443"}, nil)
	}
	req["listenFamily"] = "v6"
	res := f.reject("tunnel/update", req, "冲突")
	if !strings.Contains(string(res.Data), `"conflictCount":1`) || !strings.Contains(string(res.Data), "198.51.100.20") {
		t.Fatal(string(res.Data))
	}
	if got, _ := f.r.GetTunnelRecord(tid); got.ListenFamily != "auto" {
		t.Fatal("unconfirmed policy committed")
	}
	req["clearConflictingForwardBindIps"] = true
	f.exec("CREATE TRIGGER reject_clear BEFORE UPDATE OF in_ip ON forward_port BEGIN SELECT RAISE(ABORT, 'reject clear'); END")
	f.reject("tunnel/update", req, "reject clear")
	f.exec("DROP TRIGGER reject_clear")
	if got, _ := f.r.GetTunnelRecord(tid); got.ListenFamily != "auto" {
		t.Fatal("failed transaction committed")
	}
	var result struct {
		Partial      bool
		AppliedCount int
	}
	f.api("tunnel/update", req, &result)
	if result.Partial || result.AppliedCount != 1 || len(updates) != 2 {
		t.Fatalf("unexpected sync %+v (%d)", result, len(updates))
	}
	for i := 0; i < 2; i++ {
		data := <-updates
		if strings.Count(data, `"ipv6Only":true`) != 2 || !strings.Contains(data, `"keepAlive":true`) || !strings.Contains(data, `"ttl":"30s"`) {
			t.Fatal(data)
		}
	}
	if mustQueryString(t, f.r, "SELECT in_ip FROM forward_port WHERE port=32001") != "" || mustQueryString(t, f.r, "SELECT in_ip FROM forward_port WHERE port=32002") != "2001:db8::1" {
		t.Fatal("incorrect bind cleanup")
	}
	bad := map[string]any{"tunnelId": tid, "name": "bad", "remoteAddr": "203.0.113.1:443", "inPort": 32003, "inIp": "198.51.100.20"}
	f.reject("forward/create", bad, "监听 IP")
	bad["id"] = mustQueryInt(t, f.r, "SELECT forward_id FROM forward_port WHERE port=32001")
	f.reject("forward/update", bad, "监听 IP")
	node := map[string]any{"id": id, "name": "bind", "serverIp": "198.51.100.20", "serverIpV4": "198.51.100.20", "port": "32000-32010"}
	f.reject("node/update", node, "binding")
	node["serverIpV6"] = "2001:db8::9"
	node["udpListenAddr"] = "0.0.0.0"
	f.reject("node/update", node, "监听地址")
	node["udpListenAddr"] = "[::]"
	f.exec("CREATE TRIGGER reject_refresh BEFORE UPDATE OF in_ip ON tunnel BEGIN SELECT RAISE(ABORT, 'reject refresh'); END")
	f.reject("node/update", node, "reject refresh")
	f.exec("DROP TRIGGER reject_refresh")
	if got := mustQueryString(t, f.r, "SELECT server_ip_v6 FROM node WHERE id=?", id); got != "2001:db8::1" {
		t.Fatalf("node change not rolled back: %s", got)
	}
	f.api("node/update", node, nil)
	if got, _ := f.r.GetTunnelRecord(tid); got.InIP != "2001:db8::9" {
		t.Fatalf("not refreshed %+v", got)
	}
	req["inIpMode"], req["inIp"] = "custom", "entry.example.com"
	f.api("tunnel/update", req, nil)
	// Both rules advertise the custom hostname. Only the surviving IPv6
	// binding should be returned as a listener, even after the node IP changed.
	var rows []map[string]any
	f.api("forward/list", nil, &rows)
	expected := map[string]string{"entry.example.com:32001": "", "entry.example.com:32002": "2001:db8::1"}
	for _, row := range rows {
		display, _ := row["inIp"].(string)
		if bind, ok := expected[display]; !ok || row["bindIp"] != bind {
			t.Fatalf("unexpected display or listener: %v", row)
		}
		delete(expected, display)
	}
	if len(expected) != 0 {
		t.Fatalf("missing advertised endpoints: %v", expected)
	}
	backup, err := f.r.ExportAll()
	if err != nil {
		t.Fatal(err)
	}
	_, dest := setupContractRouter(t, "restore")
	if _, err := dest.Import(backup, []string{"nodes", "tunnels", "forwards"}); err != nil {
		t.Fatal(err)
	}
	got, err := dest.GetTunnelRecord(tid)
	if err != nil || got.ListenFamily != "v6" || got.InIPMode != "custom" || got.InIP != "entry.example.com" || mustQueryString(t, dest, "SELECT in_ip FROM forward_port WHERE port=32002") != "2001:db8::1" {
		t.Fatalf("bad backup %+v %v", got, err)
	}
	for i := range backup.Tunnels {
		backup.Tunnels[i].InIPMode, backup.Tunnels[i].ListenFamily = "", ""
	}
	if _, err := dest.Import(backup, []string{"tunnels"}); err != nil {
		t.Fatal(err)
	}
	got, err = dest.GetTunnelRecord(tid)
	if err != nil || got.ListenFamily != "auto" || got.InIPMode != "custom" || got.InIP != "entry.example.com" {
		t.Fatalf("legacy backup lost manual domain %+v %v", got, err)
	}
}

func TestIngressOfflineIPv4Update(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("offline-v4", "2001:db8::1")
	stop := f.connect("offline-v4", "", nil)
	req := ingressRequest("offline-v4", id)
	tid := f.create(req)
	f.api("forward/create", map[string]any{"name": "offline-fwd", "inPort": 32002, "tunnelId": tid, "remoteAddr": "203.0.113.1:80"}, nil)
	stop()
	for deadline := time.Now().Add(3 * time.Second); mustQueryInt(t, f.r, "SELECT status FROM node WHERE id=?", id) != 0; {
		if time.Now().After(deadline) {
			t.Fatal("agent did not disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
	req["listenFamily"] = "v4"
	var result struct {
		Partial      bool
		Warnings     []string
		FailedNodes  []struct{ NodeID int64 }
		AppliedCount int
	}
	f.api("tunnel/update", req, &result)
	if !result.Partial || result.AppliedCount != 0 || len(result.FailedNodes) != 1 || result.FailedNodes[0].NodeID != id || len(result.Warnings) == 0 {
		t.Fatalf("offline node not reported %+v", result)
	}
}

func TestIngressPartialAndReconnect(t *testing.T) {
	f := newIngressFixture(t)
	a, b := f.node("failed", "2001:db8::1"), f.node("working", "2001:db8::2")
	stop := f.connect("failed", "ipv6only", func(cmd string, data json.RawMessage) (bool, string, any) {
		if strings.Contains(string(data), "ipv6Only") {
			return false, "simulated rejection", nil
		}
		return true, "OK", nil
	})
	good := make(chan string, 8)
	record := func(cmd string, data json.RawMessage) (bool, string, any) {
		if cmd == "UpdateService" && strings.Contains(string(data), `"ipv6Only":true`) {
			good <- string(data)
		}
		return true, "OK", nil
	}
	f.connect("working", "ipv6only", record)
	req := ingressRequest("partial", a, b)
	tid := f.create(req)
	f.api("forward/create", map[string]any{"name": "partial-fwd", "inPort": 32001, "tunnelId": tid, "remoteAddr": "203.0.113.1:80"}, nil)
	req["listenFamily"] = "v6"
	var result struct {
		Partial     bool
		FailedNodes []struct {
			NodeID int64
			Reason string
		}
		Warnings     []string
		AppliedCount int
	}
	f.api("tunnel/update", req, &result)
	if !result.Partial || len(result.FailedNodes) != 1 || result.FailedNodes[0].NodeID != a || !strings.Contains(result.FailedNodes[0].Reason, "simulated rejection") || result.AppliedCount != 1 || len(result.Warnings) == 0 || len(good) == 0 {
		t.Fatalf("missing partial result %+v", result)
	}
	stop()
	// A fresh panel has no cooldown or in-memory retry state. The real online hook
	// must reconstruct the listener from persisted policy alone.
	const secret = "ingress-contract"
	server := httptest.NewServer(httpserver.NewRouter(handler.New(f.r, secret), secret))
	t.Cleanup(server.Close)
	f.url = server.URL
	recovered := make(chan string, 4)
	f.connect("failed", "ipv6only", func(cmd string, data json.RawMessage) (bool, string, any) {
		if cmd == "UpdateService" {
			recovered <- string(data)
		}
		return true, "OK", nil
	})
	select {
	case raw := <-recovered:
		if strings.Count(raw, `"ipv6Only":true`) != 2 || !strings.Contains(raw, "[::]:32001") {
			t.Fatal(raw)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("missing reconnect replay")
	}
}

func TestIngressRelaySubscriptionAndDashboard(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("relay", "2001:db8::10")
	f.connect("relay", "ipv6only", nil)
	req := ingressRequest("relay-policy", id)
	tid := f.create(req)
	var source struct{ ID int64 }
	f.api("proxy-node/create", map[string]any{"link": "ss://YWVzLTEyOC1nY206cHcxMjM0NTY@203.0.113.10:8388#origin"}, &source)
	var relay struct {
		ForwardID int64
		Nodes     []struct {
			ID     int64
			Server string
		}
	}
	payload := map[string]any{"nodeId": source.ID, "tunnelId": tid, "inPort": 32005, "allEntries": true}
	f.api("proxy-node/relay/create", payload, &relay)
	if len(relay.Nodes) != 2 {
		t.Fatalf("dual entries %+v", relay)
	}
	var list proxyNodeListData
	f.api("proxy-node/list", map[string]any{}, &list)
	addresses := map[int64]string{}
	for _, n := range list.Nodes {
		addresses[n.ID] = n.Server
	}
	first, second := relay.Nodes[0].ID, relay.Nodes[1].ID
	if addresses[first] != "198.51.100.20" || addresses[second] != "2001:db8::10" {
		t.Fatalf("collided: %+v", addresses)
	}
	f.api("proxy-node/update", map[string]any{"id": first, "relayHost": "192.0.2.50"}, nil)
	cfg := map[string]any{"nodeIds": []int64{first, second}, "template": "minimal"}
	var sub struct{ ID int64 }
	f.api("subscription/create", map[string]any{"type": "generate", "name": "policy", "genConfig": cfg}, &sub)
	req["listenFamily"] = "v6"
	f.api("tunnel/update", req, nil)
	payload["relayHost"] = "198.51.100.20"
	f.reject("proxy-node/relay/create", payload, "中转地址")
	payload["forwardId"] = relay.ForwardID
	f.reject("proxy-node/relay/bind", payload, "中转地址")
	f.reject("proxy-node/update", map[string]any{"id": first, "relayHost": "198.51.100.20"}, "中转地址")
	// A stale bind must never win over a single-stack policy.
	f.exec("UPDATE forward_port SET in_ip='198.51.100.20' WHERE forward_id=?", relay.ForwardID)
	entries, err := f.r.ListForwardEntryEndpoints(relay.ForwardID)
	if err != nil || len(entries) != 1 || entries[0].Host != "2001:db8::10" {
		t.Fatalf("%+v %v", entries, err)
	}
	for _, path := range []string{"forward/list", "user/package", "subscription/get", "subscription/preview", "subscription/my/download"} {
		res := callAPI(t, f.router, f.token, "/api/v1/"+path, map[string]any{"id": sub.ID, "format": "clash", "genConfig": cfg})
		text := string(res.Data)
		if res.Code != 0 || !strings.Contains(text, "2001:db8::10") || strings.Contains(text, "198.51.100.20") || strings.Contains(text, "192.0.2.50") {
			t.Fatalf("%s failed: %s %s", path, res.Msg, text)
		}
	}
	if host := mustQueryString(t, f.r, "SELECT relay_host FROM proxy_node WHERE id=?", first); host != "" {
		t.Fatalf("override not cleared: %q", host)
	}
	f.exec("UPDATE node SET server_ip_v6='' WHERE id=?", id)
	preview := f.reject("subscription/preview", map[string]any{"genConfig": cfg}, "跳过")
	if !strings.Contains(string(preview.Data), "warnings") {
		t.Fatal("no warnings")
	}
	f.reject("subscription/my/download", map[string]any{"id": sub.ID}, "没有可用")
	cfg["nodeIds"] = []int64{source.ID, first}
	var mixed struct {
		Content   string
		Warnings  []string
		NodeCount int
	}
	f.api("subscription/preview", map[string]any{"genConfig": cfg}, &mixed)
	if len(mixed.Warnings) == 0 || mixed.NodeCount != 1 || strings.Contains(mixed.Content, "2001:db8::10") {
		t.Fatalf("stale relay %+v", mixed)
	}
}

func TestIngressExpandSingleEntryRequiresConfirmation(t *testing.T) {
	f := newIngressFixture(t)
	a, b := f.node("first", "2001:db8::1"), f.node("second", "2001:db8::2")
	f.connect("first", "ipv6only", nil)
	f.connect("second", "ipv6only", nil)
	req := ingressRequest("expand", a)
	tid := f.create(req)
	for i, ip := range []string{"198.51.100.20", "2001:db8::1", ""} {
		f.api("forward/create", map[string]any{"name": []string{"active", "paused", "default"}[i], "tunnelId": tid, "inPort": 32001 + i, "inIp": ip, "remoteAddr": "203.0.113.1:443"}, nil)
	}
	f.exec("UPDATE forward SET status=0 WHERE name='paused' AND tunnel_id=?", tid)
	// Keeping the same single entry must not invalidate a compatible bind.
	f.api("tunnel/update", req, nil)
	req["inNodeId"] = ingressRequest("expand", a, b)["inNodeId"]
	checkUnchanged := func() {
		t.Helper()
		if mustQueryInt(t, f.r, "SELECT count(*) FROM chain_tunnel WHERE tunnel_id=? AND chain_type='1'", tid) != 1 ||
			mustQueryString(t, f.r, "SELECT in_ip FROM forward_port WHERE port=32001") != "198.51.100.20" ||
			mustQueryString(t, f.r, "SELECT in_ip FROM forward_port WHERE port=32002") != "2001:db8::1" {
			t.Fatal("entry or binding changed without a committed confirmation")
		}
	}
	for _, family := range []string{"auto", "v6"} {
		req["listenFamily"] = family
		res := f.reject("tunnel/update", req, "冲突")
		var data struct {
			ConflictCount int
			Conflicts     []struct{ Name, InIP string }
		}
		if err := json.Unmarshal(res.Data, &data); err != nil || data.ConflictCount != 2 || len(data.Conflicts) != 2 ||
			data.Conflicts[0].Name != "active" || data.Conflicts[0].InIP != "198.51.100.20" ||
			data.Conflicts[1].Name != "paused" || data.Conflicts[1].InIP != "2001:db8::1" {
			t.Fatalf("unexpected %s conflicts %s: %v", family, res.Data, err)
		}
		checkUnchanged()
	}
	req["clearConflictingForwardBindIps"] = true
	// Fail only after the binds were cleared, not in the validation transaction.
	f.exec(`CREATE TRIGGER reject_expansion BEFORE INSERT ON chain_tunnel
		WHEN NEW.chain_type='1' AND NOT EXISTS (SELECT 1 FROM forward_port WHERE in_ip <> '')
		BEGIN SELECT RAISE(ABORT, 'reject expansion'); END`)
	f.reject("tunnel/update", req, "reject expansion")
	f.exec("DROP TRIGGER reject_expansion")
	checkUnchanged()
	var result struct {
		Partial      bool
		AppliedCount int
	}
	f.api("tunnel/update", req, &result)
	if result.Partial || result.AppliedCount != 2 || mustQueryInt(t, f.r, "SELECT count(*) FROM forward_port WHERE port BETWEEN 32001 AND 32003 AND COALESCE(in_ip,'')=''") != 6 ||
		mustQueryInt(t, f.r, "SELECT status FROM forward WHERE name='paused' AND tunnel_id=?", tid) != 0 {
		t.Fatalf("expansion left a binding or changed paused state: %+v", result)
	}
	fid := mustQueryInt(t, f.r, "SELECT id FROM forward WHERE name='active' AND tunnel_id=?", tid)
	f.api("forward/update", map[string]any{"id": fid, "name": "edited", "tunnelId": tid, "inPort": 32001, "remoteAddr": "203.0.113.2:443"}, nil)
	if mustQueryInt(t, f.r, "SELECT count(*) FROM forward_port WHERE forward_id=? AND COALESCE(in_ip,'')=''", fid) != 2 {
		t.Fatal("editing restored an old binding")
	}
}

func TestIngressCustomDDNSWithoutStaticIP(t *testing.T) {
	f := newIngressFixture(t)
	id := f.node("dynamic", "")
	f.exec("UPDATE node SET server_ip='dynamic.example.org',server_ip_v4='',server_ip_v6='' WHERE id=?", id)
	req := ingressRequest("ddns", id)
	req["inIpMode"], req["listenFamily"], req["inIp"] = "custom", "v6", "entry.example.org"
	f.connect("dynamic", "", nil)
	f.reject("tunnel/create", req, "升级")
	services := make(chan string, 8)
	f.connect("dynamic", "ipv6only", func(cmd string, data json.RawMessage) (bool, string, any) {
		if cmd == "AddService" || cmd == "UpdateService" {
			services <- string(data)
		}
		return true, "OK", nil
	})
	tid := f.create(req)
	f.api("forward/create", map[string]any{"name": "ddns-test", "tunnelId": tid, "inPort": 32001, "remoteAddr": "203.0.113.1:80"}, nil)
	select {
	case data := <-services:
		if strings.Count(data, `"ipv6Only":true`) != 2 || !strings.Contains(data, "[::]:32001") {
			t.Fatal(data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no service configuration for DDNS node")
	}
	node := map[string]any{"id": id, "name": "dynamic", "serverIp": "new.example.org", "port": "32000-32010", "udpListenAddr": "0.0.0.0"}
	f.reject("node/update", node, "监听地址")
	node["udpListenAddr"] = "[::]"
	f.api("node/update", node, nil)
	f.api("tunnel/update", req, nil)
	if got, err := f.r.GetTunnelRecord(tid); err != nil || got == nil || got.InIP != "entry.example.org" {
		t.Fatalf("custom host lost %+v %v", got, err)
	}
	req["inIpMode"] = "auto"
	f.reject("tunnel/update", req, "IPv6")
	req["listenFamily"] = "v4"
	f.reject("tunnel/update", req, "IPv4")
	req["inIpMode"] = "custom"
	var result struct {
		Partial      bool
		AppliedCount int
	}
	f.api("tunnel/update", req, &result)
	if result.Partial || result.AppliedCount != 1 {
		t.Fatalf("custom IPv4 not applied: %+v", result)
	}
}
