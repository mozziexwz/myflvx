package proxykit

import (
	"encoding/base64"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	testSudokuServer = "SERVERPUBKEY_1234567890_abcdefghijklmnopqrs"
	testSudokuUser   = "USERPRIVKEY__1234567890_abcdefghijklmnopqrs"
	testSudokuPrefix = "sudoku://" + testSudokuServer + ":" + testSudokuUser + "@"
)

func TestParseMihomoScriptLinks(t *testing.T) {
	// Links in the exact format printed by mihomo_script (ss2022, mierus, sudoku).
	ss := "ss://2022-blake3-aes-128-gcm:" + pctEncode("AAECAwQFBgcICQoLDA0ODw==") + "@1.2.3.4:20001#node-ss"
	p, err := ParseShareLink(ss)
	if err != nil {
		t.Fatalf("parse ss: %v", err)
	}
	if Type(p) != "ss" || Port(p) != 20001 || GetString(p, "cipher") != "2022-blake3-aes-128-gcm" || GetString(p, "password") != "AAECAwQFBgcICQoLDA0ODw==" {
		t.Fatalf("unexpected ss proxy: %#v", p)
	}

	mieru := "mierus://u0a1b2c:pass1234@1.2.3.4:20002?handshake-mode=HANDSHAKE_STANDARD&mtu=1400&multiplexing=MULTIPLEXING_LOW&port=20002&port=20002&profile=node-mieru&protocol=TCP&protocol=UDP&traffic-pattern=IgIQATICCAM%3D"
	p, err = ParseShareLink(mieru)
	if err != nil {
		t.Fatalf("parse mieru: %v", err)
	}
	if Type(p) != "mieru" || Server(p) != "1.2.3.4" || GetString(p, "username") != "u0a1b2c" || GetString(p, "password") != "pass1234" {
		t.Fatalf("unexpected mieru proxy: %#v", p)
	}
	if Port(p) != 20002 && GetString(p, "port-range") == "" {
		t.Fatalf("mieru port missing: %#v", p)
	}
	if GetString(p, "transport") != "TCP" || !GetBool(p, "udp") {
		t.Fatalf("TCP+UDP mieru links should use TCP transport with UDP relay: %#v", p)
	}

	sudoku := testSudokuPrefix + "[2001:db8::1]:20003?low-entropy=true&padding-rate=0.15#v6%20node"
	p, err = ParseShareLink(sudoku)
	if err != nil {
		t.Fatalf("parse sudoku: %v", err)
	}
	if Type(p) != "sudoku" || Name(p) != "v6 node" || Server(p) != "2001:db8::1" || Port(p) != 20003 || GetString(p, "table-type") != "prefer_entropy" {
		t.Fatalf("unexpected sudoku proxy: %#v", p)
	}
	if p["server-key"] != testSudokuServer || p["key"] != testSudokuUser || p["udp-mode"] != "on" || p["padding-rate"] != 0.15 {
		t.Fatalf("invalid v2 fields: %#v", p)
	}
	if got, err := ShareLink(p); err != nil || got != sudoku {
		t.Fatalf("export: %s %v", got, err)
	}
}

func TestSudokuLinksAndYAML(t *testing.T) {
	base := testSudokuPrefix + "host:443"
	for _, query := range []string{"", "?low-entropy=true", "?padding-rate=1", "?udp=off&conns=4", "?udp=force"} {
		link := base + query + "#%E9%A6%99%E6%B8%AF"
		p, err := ParseShareLink(link)
		if err != nil || Name(p) != "香港" {
			t.Fatalf("parse %s: %v %v", query, p, err)
		}
		if got, err := ShareLink(p); err != nil || got != link {
			t.Fatalf("round trip: %q %v", got, err)
		}
		if query == "" && (p["padding-rate"] != 0 || p["table-type"] != "prefer_ascii" || p["udp-mode"] != "on") {
			t.Fatalf("link defaults: %v", p)
		}
	}
	for _, invalid := range []string{
		"sudoku://" + b64url(`{"h":"host","p":443,"k":"legacy"}`),
		"sudoku://:key@host:443", testSudokuPrefix + ":443", testSudokuPrefix + "host:65536",
		base + "/path", base + "?udp=invalid", base + "?udp=on&udp=invalid",
		base + "?padding-rate=", base + "?padding-rate=1.01", base + "?padding-rate=0.00001",
	} {
		if _, err := ParseShareLink(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
	if _, err := ShareLink(Proxy{"type": "sudoku", "key": testSudokuUser, "server": "host", "port": 443}); err == nil {
		t.Fatal("missing server-key accepted")
	}
	p, err := ParseShareLink(base + "/?low-entropy=true#name")
	if err != nil || p["table-type"] != "prefer_entropy" || Name(p) != "name" {
		t.Fatalf("trailing slash: %v %v", p, err)
	}
	p["udp-mode"] = "invalid"
	if _, err := ShareLink(p); err == nil {
		t.Error("invalid Sudoku udp-mode accepted")
	}
	params := DeployParams{Protocols: []string{"sudoku"}, Host: "host", SudokuPort: 443, SudokuTable: "prefer_entropy", IPVersion: "ipv4"}
	for _, rate := range []string{"0", "0.0001", "0.15", "1.0000", "1"} {
		params.SudokuPaddingRate = rate
		if err := ValidateDeployParams(params); err != nil {
			t.Fatal(err)
		}
	}
	for _, rate := range []string{"1-15", ".1", "0.00001", "-1", "1.0001", "NaN", ""} {
		params.SudokuPaddingRate = rate
		if ValidateDeployParams(params) == nil {
			t.Errorf("accepted %q", rate)
		}
	}
	params.SudokuPaddingRate = "0.15"
	if len(ClientProxies(params, "example")) != 0 {
		t.Fatal("generated node before reading keys")
	}
	params.SudokuServerKey, params.SudokuKey = testSudokuServer, testSudokuUser
	rendered, err := Render(GeneratorConfig{Template: "standard"}, []Proxy{ClientProxies(params, "example")["sudoku"]})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := ParseClashProxies([]byte(rendered.Content))
	if err != nil || len(nodes) != 1 || nodes[0]["udp-mode"] != "on" || nodes[0]["padding-rate"] != 0.15 || nodes[0]["server-key"] != testSudokuServer {
		t.Fatalf("bad rendered Sudoku node: %v %v", nodes, err)
	}
}

func TestSudokuVersionPins(t *testing.T) {
	for _, pin := range []string{"", "latest", "v1.19.33", "v1.19.36", "v1.20.0", "v2.0.0"} {
		p := DeployParams{Protocols: []string{"sudoku"}, Host: "host", MihomoVersion: pin}
		if err := FillDeployDefaults(&p); err != nil {
			t.Fatal(err)
		}
		if err := ValidateDeployParams(p); (err != nil) != (pin == "v1.19.33") {
			t.Errorf("validation for %q: %v", pin, err)
		}
		if pin == "v1.19.33" {
			p.Protocols = []string{"ss", "mieru"}
		}
		p.SudokuPaddingRate = ""
		NormalizeLegacyDeployParams(&p)
		if p.MihomoVersion != pin {
			t.Errorf("changed compatible or unrelated pin %q", pin)
		}
	}
}

func TestNaiveLinkRoundTrip(t *testing.T) {
	p, err := ParseShareLink("naive://u:p@n.example.com:443/#example")
	if err != nil || Type(p) != "naive" {
		t.Fatalf("parse: %v %v", p, err)
	}
	link, err := ShareLink(p)
	if err != nil || !strings.HasPrefix(link, "naive://") {
		t.Fatalf("export: %s %v", link, err)
	}
	back, err := ParseShareLink(link)
	if err != nil || Type(back) != "naive" || Server(back) != "n.example.com" || Port(back) != 443 || back["username"] != "u" || back["password"] != "p" || Name(back) != "example" {
		t.Fatalf("round trip: %v %v", back, err)
	}
}

func TestShareLinkRoundTrip(t *testing.T) {
	params := DeployParams{Protocols: []string{"ss", "mieru", "sudoku"}, Host: "203.0.113.7", IPVersion: "ipv4-prefer", BlockPrivate: true}
	if err := FillDeployDefaults(&params); err != nil {
		t.Fatal(err)
	}
	params.SudokuServerKey, params.SudokuKey = testSudokuServer, testSudokuUser
	for proto, proxy := range ClientProxies(params, "测试节点") {
		link, err := ShareLink(proxy)
		if err != nil {
			t.Fatalf("%s share link: %v", proto, err)
		}
		back, err := ParseShareLink(link)
		if err != nil {
			t.Fatalf("%s parse back %q: %v", proto, link, err)
		}
		if Type(back) != Type(proxy) || Server(back) != Server(proxy) {
			t.Fatalf("%s round trip mismatch: %#v vs %#v", proto, back, proxy)
		}
		if Name(back) != Name(proxy) {
			t.Fatalf("%s name mismatch: %q vs %q", proto, Name(back), Name(proxy))
		}
		switch proto {
		case "ss":
			if GetString(back, "password") != params.SSPassword || Port(back) != params.SSPort {
				t.Fatalf("ss credentials lost: %#v", back)
			}
		case "mieru":
			if GetString(back, "password") != params.MieruPassword || GetString(back, "traffic-pattern") != MieruTrafficPattern("48") {
				t.Fatalf("mieru settings lost: %#v (%s)", back, link)
			}
			if !strings.Contains(link, "protocol=TCP&protocol=UDP") {
				t.Fatalf("mieru link should advertise TCP and UDP: %s", link)
			}
		case "sudoku":
			if GetString(back, "key") != params.SudokuKey || Port(back) != params.SudokuPort {
				t.Fatalf("sudoku key lost: %#v", back)
			}
		}
	}
}

func TestDeployParamsMatchScriptValidators(t *testing.T) {
	for i := 0; i < 20; i++ {
		params := DeployParams{Protocols: []string{"sudoku", "ss", "mieru"}, Host: "example.com"}
		if err := FillDeployDefaults(&params); err != nil {
			t.Fatal(err)
		}
		if err := ValidateDeployParams(params); err != nil {
			t.Fatalf("generated params rejected: %v (%#v)", err, params)
		}
		if strings.Join(params.Protocols, ",") != "ss,mieru,sudoku" {
			t.Fatalf("protocols not normalised: %v", params.Protocols)
		}
		if params.SSPort == params.MieruPort || params.SSPort == params.SudokuPort || params.MieruPort == params.SudokuPort {
			t.Fatalf("ports must be distinct: %#v", params)
		}
		raw, err := base64.StdEncoding.DecodeString(params.SSPassword)
		if err != nil || len(raw) != 16 {
			t.Fatalf("ss2022 password must be base64 of 16 bytes: %q", params.SSPassword)
		}
		if params.SudokuKey != "" || params.SudokuServerKey != "" || params.SudokuTable != "prefer_entropy" || params.SudokuPaddingRate != "0.15" {
			t.Fatalf("unexpected Sudoku defaults: %+v", params)
		}
	}
}

func TestBuildInstallCommand(t *testing.T) {
	params := DeployParams{Protocols: []string{"ss", "sudoku"}, Host: "203.0.113.7", IPVersion: "ipv4-prefer", BlockPrivate: true,
		SSPort: 8388, SSCipher: "2022-blake3-aes-128-gcm", SSPassword: "AAECAwQFBgcICQoLDA0ODw==",
		SudokuPort: 9000, SudokuRekey: true, SudokuTable: "prefer_entropy", SudokuPaddingRate: "0.15"}
	cmd := BuildInstallCommand(params, "")
	for _, want := range []string{
		"bash <(curl -fsSL '" + DefaultMihomoScriptURL + "') install -y",
		"--protocols ss,sudoku",
		"--ss-port 8388",
		"--ss-password AAECAwQFBgcICQoLDA0ODw==",
		"--sudoku-port 9000 --sudoku-table prefer_entropy --sudoku-padding-rate 0.15 --sudoku-key new",
		"--block-private 1",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("command missing %q:\n%s", want, cmd)
		}
	}
	if strings.Contains(cmd, "--mieru") {
		t.Fatalf("mieru options must be omitted: %s", cmd)
	}
	quoted := BuildInstallCommand(DeployParams{Protocols: []string{"ss"}, Host: "h", IPVersion: "ipv4", SSPort: 1, SSCipher: "aes-128-gcm", SSPassword: "it's+bad"}, "")
	if !strings.Contains(quoted, `--ss-password 'it'"'"'s+bad'`) {
		t.Fatalf("special characters must be single-quoted: %s", quoted)
	}
	args := ScriptOpArgs(ScriptOpInstall, params)
	if len(args) == 0 || args[0] != "-y" || strings.Join(args, " ") != strings.Join(InstallArgs(params)[1:], " ") {
		t.Fatalf("agent install args must be the install options without the op: %v", args)
	}
	if got := strings.Join(ScriptOpArgs(ScriptOpUninstall, params), " "); got != "-y" {
		t.Fatalf("uninstall args: %q", got)
	}
	if got := ScriptOpArgs(ScriptOpInfo, params); len(got) != 0 {
		t.Fatalf("info takes no args: %v", got)
	}
}

func TestExtractAndApplyShareLinks(t *testing.T) {
	params := DeployParams{Protocols: []string{"sudoku"}, Host: "1.2.3.4", SudokuTable: "prefer_entropy", SudokuPaddingRate: "0.15", SudokuPort: 1}
	output := "==> 安装完成\n" + testSudokuPrefix + "1.2.3.4:20003#x\n"
	links := ExtractShareLinks(output)
	if len(links) != 1 {
		t.Fatalf("expected 1 link, got %v", links)
	}
	found := ApplyShareLinks(&params, links)
	if len(found) != 1 || params.SudokuKey != testSudokuUser || params.SudokuServerKey != testSudokuServer || params.SudokuPaddingRate != "0" || params.SudokuTable != "prefer_ascii" || params.SudokuPort != 20003 {
		t.Fatalf("share links not applied: %v %#v", found, params)
	}
}

func TestParseContentFormats(t *testing.T) {
	yamlDoc := "proxies:\n  - {name: a, type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: pw123456}\n  - name: b\n    type: trojan\n    server: example.com\n    port: 443\n    password: x\n"
	res := ParseContent([]byte(yamlDoc))
	if res.Format != "clash" || len(res.Proxies) != 2 {
		t.Fatalf("clash yaml: %#v", res)
	}
	lines := "trojan://pw@example.com:443?sni=example.com#t1\nss://YWVzLTEyOC1nY206cHcxMjM0NTY@1.1.1.1:8388#s1\nnot-a-link\n"
	res = ParseContent([]byte(base64.StdEncoding.EncodeToString([]byte(lines))))
	if res.Format != "uri" || len(res.Proxies) != 2 || len(res.Failed) != 1 {
		t.Fatalf("base64 uri list: %#v", res)
	}
}

func TestRenderGeneratesLoadableConfig(t *testing.T) {
	nodes := []Proxy{
		{"name": "香港 01", "type": "ss", "server": "1.1.1.1", "port": 443, "cipher": "aes-128-gcm", "password": "pw123456"},
		{"name": "香港 01", "type": "trojan", "server": "2.2.2.2", "port": 443, "password": "x"},
		{"name": "日本 01", "type": "trojan", "server": "3.3.3.3", "port": 443, "password": "x"},
	}
	cfg := GeneratorConfig{Template: "standard"}
	cfg.Rules = append([]string{"DOMAIN-SUFFIX,example.org,不存在的组", "AND,((DOMAIN,a.com),(NETWORK,UDP)),REJECT"}, TemplateByID("standard").Rules...)
	res, err := Render(cfg, nodes)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MixedPort   int              `yaml:"mixed-port"`
		Proxies     []map[string]any `yaml:"proxies"`
		ProxyGroups []map[string]any `yaml:"proxy-groups"`
		Rules       []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(res.Content), &doc); err != nil {
		t.Fatalf("rendered yaml invalid: %v\n%s", err, res.Content)
	}
	if doc.MixedPort != 7890 || len(doc.Proxies) != 3 {
		t.Fatalf("unexpected document: %+v", doc)
	}
	if doc.Proxies[1]["name"] != "香港 01 2" {
		t.Fatalf("duplicate names must be made unique: %v", doc.Proxies[1]["name"])
	}
	if !strings.HasPrefix(doc.Rules[len(doc.Rules)-1], "MATCH,") {
		t.Fatalf("rules must end with MATCH: %v", doc.Rules)
	}
	if doc.Rules[0] != "DOMAIN-SUFFIX,example.org,🚀 节点选择" {
		t.Fatalf("unknown rule target should fall back to first group, got %q", doc.Rules[0])
	}
	if doc.Rules[1] != "AND,((DOMAIN,a.com),(NETWORK,UDP)),REJECT" {
		t.Fatalf("logical rule mangled: %q", doc.Rules[1])
	}
	groupNames := map[string]bool{}
	for _, g := range doc.ProxyGroups {
		groupNames[g["name"].(string)] = true
	}
	for _, g := range doc.ProxyGroups {
		for _, m := range g["proxies"].([]any) {
			name := m.(string)
			if !groupNames[name] && !builtinPolicies[name] && name != "香港 01" && name != "香港 01 2" && name != "日本 01" {
				t.Fatalf("group %v references unknown member %q", g["name"], name)
			}
		}
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected a warning for the unknown rule target")
	}
}

func TestRenderCustomBaseConfigKeepsOrder(t *testing.T) {
	cfg := GeneratorConfig{
		BaseConfig: "port: 7891\nproxies: []\nmode: rule\n",
		Groups:     []ProxyGroupSpec{{Name: "PROXY", Type: "select", IncludeAllNodes: true, Filter: "^JP"}},
		Rules:      []string{"MATCH,PROXY"},
	}
	res, err := Render(cfg, []Proxy{{"name": "JP-1", "type": "socks5", "server": "1.1.1.1", "port": 1080}, {"name": "US-1", "type": "socks5", "server": "1.1.1.2", "port": 1080}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Content, "port: 7891\nmode: rule\nproxies:") {
		t.Fatalf("base config order not kept:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "- US-1\n") {
		t.Fatalf("regex filter not applied:\n%s", res.Content)
	}
}

func TestSubscriptionUserInfo(t *testing.T) {
	info := ParseSubscriptionUserInfo("upload=1024; download=2048; total=1073741824; expire=1767196800")
	if info == nil || info.Total != 1073741824 || info.Expire != 1767196800 {
		t.Fatalf("unexpected info: %#v", info)
	}
	if ParseSubscriptionUserInfo("") != nil {
		t.Fatal("empty header should return nil")
	}
}

func TestBlockedIP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fe80::1", "0.0.0.0"} {
		if !blockedIP(parseIP(t, ip)) {
			t.Fatalf("%s should be blocked", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if blockedIP(parseIP(t, ip)) {
			t.Fatalf("%s should be allowed", ip)
		}
	}
}

func parseIP(t *testing.T, s string) []byte {
	t.Helper()
	ip := netParseIP(s)
	if ip == nil {
		t.Fatalf("bad ip %q", s)
	}
	return ip
}
