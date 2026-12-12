package proxykit

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const dnsTestOverseasPolicy = "geosite:category-ai-!cn,youtube,netflix,disney,spotify,telegram,github,google"

type renderedGroup struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	Proxies []string `yaml:"proxies"`
	Lazy    bool     `yaml:"lazy"`
	Hidden  bool     `yaml:"hidden"`
}

type renderedSubscription struct {
	IPv6    *bool           `yaml:"ipv6"`
	Proxies []Proxy         `yaml:"proxies"`
	Groups  []renderedGroup `yaml:"proxy-groups"`
	Rules   []string        `yaml:"rules"`
	DNS     struct {
		IPv6               *bool          `yaml:"ipv6"`
		Listen             string         `yaml:"listen"`
		RespectRules       *bool          `yaml:"respect-rules"`
		FakeIPFilter       []string       `yaml:"fake-ip-filter"`
		DefaultNameservers []string       `yaml:"default-nameserver"`
		Nameservers        []string       `yaml:"nameserver"`
		DirectNameservers  []string       `yaml:"direct-nameserver"`
		Fallback           []string       `yaml:"fallback"`
		Policy             map[string]any `yaml:"nameserver-policy"`
	} `yaml:"dns"`
	Sniffer struct {
		Enable              bool     `yaml:"enable"`
		OverrideDestination *bool    `yaml:"override-destination"`
		SkipDestinations    []string `yaml:"skip-dst-address"`
	} `yaml:"sniffer"`
}

func renderSubscriptionForTest(t *testing.T, cfg GeneratorConfig, nodes ...Proxy) (renderedSubscription, RenderResult) {
	t.Helper()
	result, err := Render(cfg, nodes)
	if err != nil {
		t.Fatal(err)
	}
	var doc renderedSubscription
	if err := yaml.Unmarshal([]byte(result.Content), &doc); err != nil {
		t.Fatal(err)
	}
	return doc, result
}

func (doc renderedSubscription) group(t *testing.T, name string) renderedGroup {
	t.Helper()
	for _, group := range doc.Groups {
		if group.Name == name {
			return group
		}
	}
	t.Fatalf("missing group %q", name)
	return renderedGroup{}
}

func TestRenderBuiltinDNSAndSniffer(t *testing.T) {
	node := Proxy{"name": "remote", "type": "ss"}
	for _, template := range Templates() {
		t.Run(template.ID, func(t *testing.T) {
			doc, result := renderSubscriptionForTest(t, GeneratorConfig{Template: template.ID}, node)
			if doc.IPv6 == nil || !*doc.IPv6 || doc.DNS.IPv6 == nil || !*doc.DNS.IPv6 {
				t.Fatal("default template must preserve dual-stack support")
			}
			if !doc.Sniffer.Enable || doc.Sniffer.OverrideDestination == nil || *doc.Sniffer.OverrideDestination {
				t.Fatal("sniffing should preserve the destination")
			}
			for _, subnet := range []string{"192.168.0.0/16", "::1/128", "fc00::/7", "fe80::/10"} {
				if !slices.Contains(doc.Sniffer.SkipDestinations, subnet) {
					t.Errorf("sniffer must skip %s", subnet)
				}
			}
			if doc.DNS.Listen != "127.0.0.1:1053" || doc.DNS.RespectRules == nil || *doc.DNS.RespectRules ||
				len(doc.DNS.DirectNameservers) != 0 || len(doc.DNS.Fallback) != 0 ||
				!slices.Equal(doc.DNS.DefaultNameservers, []string{"https://223.5.5.5/dns-query", "119.29.29.29"}) {
				t.Fatalf("unexpected DNS settings: %+v", doc.DNS)
			}
			if doc.DNS.Policy["geosite:private"] != "rcode://name_error" ||
				!strings.Contains(result.Content, "https://doh.pub/dns-query#DIRECT") ||
				strings.Contains(result.Content, "https://1.12.12.12/") {
				t.Fatal("expected private DNS isolation and supported domestic DoH")
			}
			for _, domain := range []string{
				"+.nexon.com", "+.nexon.net", "+.nexon.io", "+.nexon.co.jp",
				"+.nexon.co.kr", "+.nexoncdn.co.kr", "+.nexongames.co.kr", "+.nexonstatic.com",
				"+.maplestory.com", "+.maplesea.com", "+.asiasoftsea.com",
				"+.playpark.com", "+.playpark.net", "+.beanfun.com", "+.gamania.com", "+.sdo.com",
			} {
				if !slices.Contains(doc.DNS.FakeIPFilter, domain) {
					t.Errorf("fake-ip-filter missing Nexon/MapleStory domain %q", domain)
				}
			}
			for _, excluded := range []string{"+.recaptcha.net", "www.gstatic.com", "+.steampowered.com", "+.discord.com"} {
				if slices.Contains(doc.DNS.FakeIPFilter, excluded) {
					t.Errorf("fake-ip-filter should not include non-Nexon domain %q", excluded)
				}
			}
			if doc.Groups[0].Name != groupSelect || doc.Groups[len(doc.Groups)-1].Name != groupOverseasDNS {
				t.Fatalf("incorrect first or last group: %v", doc.Groups)
			}
			group := doc.group(t, groupOverseasDNS)
			if group.Type != "select" || group.Lazy || group.Hidden || !slices.Equal(group.Proxies, []string{"remote"}) {
				t.Fatalf("bad overseas group: %+v", group)
			}
			if len(result.Warnings) != 0 {
				t.Fatalf("built-in template has warnings: %v", result.Warnings)
			}
		})
	}
}

func TestRenderIPv4OnlyLeavesBaseConfigIntact(t *testing.T) {
	for _, base := range []string{"", "ipv6: true\ndns: {enable: true, ipv6: true}\n"} {
		cfg := GeneratorConfig{BaseConfig: base, IPv4Only: true}
		doc, _ := renderSubscriptionForTest(t, cfg)
		if doc.IPv6 == nil || *doc.IPv6 || doc.DNS.IPv6 == nil || *doc.DNS.IPv6 {
			t.Fatal("IPv4-only mode must explicitly disable both IPv6 settings")
		}
		cfg.IPv4Only = false
		doc, _ = renderSubscriptionForTest(t, cfg)
		if doc.IPv6 == nil || !*doc.IPv6 || doc.DNS.IPv6 == nil || !*doc.DNS.IPv6 {
			t.Fatal("disabling IPv4-only mode must restore the base settings")
		}
	}
}

func TestRenderKeepsDNSNamesSeparateFromUserGroupsAndNodes(t *testing.T) {
	const firstAlternate = "海外 DNS (内置)"
	const secondAlternate = "海外 DNS (内置) 2"
	nodes := []Proxy{{"name": groupOverseasDNS, "type": "ss"}, {"name": firstAlternate, "type": "trojan"}}
	doc, _ := renderSubscriptionForTest(t, GeneratorConfig{}, nodes...)
	if len(doc.Proxies) != 2 || Name(doc.Proxies[0]) != groupOverseasDNS || Name(doc.Proxies[1]) != firstAlternate {
		t.Fatalf("built-in group must not hide existing nodes: %+v", doc.Proxies)
	}
	if group := doc.group(t, secondAlternate); !slices.Equal(group.Proxies, []string{groupOverseasDNS, firstAlternate}) {
		t.Fatalf("incorrect renamed group: %+v", group)
	}

	groups := []ProxyGroupSpec{
		selectGroup(groupSelect, nil, true),
		selectGroup(groupOverseasDNS, []string{"empty child"}, false),
		{Name: "empty child", Type: "select", IncludeAllNodes: true, Filter: "^missing$"},
	}
	// The editor can save the complete current default via the fill button.
	cfg := GeneratorConfig{BaseConfig: strings.TrimSpace(DefaultBaseConfig), Groups: groups}
	doc, result := renderSubscriptionForTest(t, cfg, Proxy{"name": "remote", "type": "ss"})
	if !slices.Equal(doc.group(t, groupOverseasDNS).Proxies, []string{"empty child"}) ||
		!slices.Equal(doc.group(t, "empty child").Proxies, []string{"DIRECT"}) ||
		!slices.Equal(doc.group(t, firstAlternate).Proxies, []string{"remote"}) {
		t.Fatalf("custom groups and managed groups should remain distinct: %+v", doc.Groups)
	}
	if len(doc.DNS.Nameservers) != 2 || !strings.HasSuffix(doc.DNS.Nameservers[0], "#"+firstAlternate) ||
		!strings.HasSuffix(doc.DNS.Nameservers[1], "#"+firstAlternate) ||
		strings.Count(result.Content, "/dns-query#"+firstAlternate+`"`) != 4 {
		t.Fatal("both default and policy overseas resolvers must reference the safe group")
	}
	if doc.DNS.Policy[dnsTestOverseasPolicy] == nil || len(result.Warnings) < 2 || len(cfg.Groups) != 3 {
		t.Fatalf("expected policy, warnings, and unchanged input groups: %v", result.Warnings)
	}
}

func TestRenderDefaultDNSAndAIRejectWithoutRealProxyNodes(t *testing.T) {
	nodes := []Proxy{{"name": "local dial", "type": "direct"}, {"name": "local resolver", "type": "dns"}}
	for _, input := range [][]Proxy{nil, nodes} {
		doc, _ := renderSubscriptionForTest(t, GeneratorConfig{Template: "standard"}, input...)
		for _, name := range []string{groupOverseasDNS, groupAI} {
			if !slices.Equal(doc.group(t, name).Proxies, []string{"REJECT"}) {
				t.Fatalf("%q must reject when no real proxy is available", name)
			}
		}
	}
	doc, _ := renderSubscriptionForTest(t, GeneratorConfig{Template: "standard"}, append(nodes, Proxy{"name": "remote", "type": "ss"})...)
	for _, name := range []string{groupOverseasDNS, groupAI} {
		if !slices.Equal(doc.group(t, name).Proxies, []string{"remote"}) {
			t.Fatalf("%q must only include the real proxy", name)
		}
	}
}

func TestRenderWarnsAboutCustomDNSAndAIDirectTargets(t *testing.T) {
	cfg := GeneratorConfig{
		BaseConfig: `dns:
  nameserver:
    - "https://1.1.1.1/dns-query#missing"
    - "https://1.1.1.1/dns-query#DIRECT"
    - "https://1.1.1.1/dns-query#RULES"
    - "https://1.1.1.1/dns-query#海外%20DNS&ecs=1.2.3.4/24"
    - "https://1.1.1.1/dns-query#empty%20child"
`,
		Groups: []ProxyGroupSpec{
			overseasDNSGroup(),
			{Name: "empty child", Type: "select", IncludeAllNodes: true, Filter: "^missing$"},
			selectGroup(groupAI, []string{"local dial"}, false),
		},
	}
	doc, result := renderSubscriptionForTest(t, cfg, Proxy{"name": "remote", "type": "ss"}, Proxy{"name": "local dial", "type": "direct"})
	warnings := strings.Join(result.Warnings, "\n")
	for _, expected := range []string{"DNS 上游引用「missing」", "DNS 上游引用「empty child」可走直连", "代理组「🤖 AI 服务」可走直连"} {
		if !strings.Contains(warnings, expected) {
			t.Errorf("missing %q in %v", expected, result.Warnings)
		}
	}
	for _, target := range []string{"DIRECT", "RULES", groupOverseasDNS} {
		if strings.Contains(warnings, "DNS 上游引用「"+target+"」") {
			t.Errorf("unexpected warning about %q: %v", target, result.Warnings)
		}
	}
	if !slices.Equal(doc.group(t, groupAI).Proxies, []string{"local dial"}) {
		t.Fatal("explicit custom AI members must be preserved")
	}
}

func TestRenderStandardExplicitAIRules(t *testing.T) {
	doc, _ := renderSubscriptionForTest(t, GeneratorConfig{Template: "standard"}, Proxy{"name": "remote", "type": "ss"})
	ads := slices.Index(doc.Rules, "GEOSITE,category-ads-all,🛑 广告拦截")
	if ads != 38 {
		t.Fatalf("expected 37 explicit AI rules and one UDP guard before ads, got %d rules", ads)
	}
	explicit := doc.Rules[:ads-1]
	if !slices.Equal(explicit[:16], claudeRulesV2) || explicit[16] != claudeASNRule ||
		!slices.Equal(explicit[17:21], openAIRules) || !slices.Equal(explicit[21:28], googleAIRules) ||
		!slices.Equal(explicit[28:], antigravityRules) {
		t.Fatalf("incorrect explicit AI rule order: %q", explicit)
	}
	var conditions []string
	for _, rule := range explicit {
		matcher, options, ok := strings.Cut(rule, ","+groupAI)
		if !ok || (options != "" && options != ",no-resolve") {
			t.Fatalf("unexpected AI target or options: %q", rule)
		}
		conditions = append(conditions, "("+matcher+options+")")
	}
	want := "AND,((NETWORK,UDP),(OR,(" + strings.Join(conditions, ",") + "))),REJECT"
	if doc.Rules[ads-1] != want {
		t.Fatalf("UDP guard must cover all explicit AI matchers: %q", doc.Rules[ads-1])
	}
}

func TestUpgradeStandardRulesV4AndV5(t *testing.T) {
	previous := legacyStandardRulesV4()
	custom := slices.Clone(previous)
	custom[0] = "DOMAIN-SUFFIX,anthropic.com,DIRECT"
	ai := selectGroup(groupAI, []string{groupSelect, groupAuto}, true)
	for _, version := range []int{4, 5} {
		for _, tc := range []struct {
			template string
			groups   []ProxyGroupSpec
			rules    []string
			want     []string
		}{
			{"", nil, previous, standardRules()},
			{"standard", []ProxyGroupSpec{ai}, previous, standardRules()},
			{"standard", []ProxyGroupSpec{ai}, legacyStandardRules, legacyStandardRules},
			{"standard", []ProxyGroupSpec{ai}, custom, custom},
			{"standard", []ProxyGroupSpec{overseasDNSGroup()}, previous, previous},
			{"minimal", nil, previous, previous},
			{"global", nil, previous, previous},
		} {
			cfg := GeneratorConfig{Template: tc.template, Groups: slices.Clone(tc.groups), Rules: slices.Clone(tc.rules)}
			cfg.UpgradeLegacyTemplateConfig(version)
			if !slices.Equal(cfg.Rules, tc.want) || !reflect.DeepEqual(cfg.Groups, tc.groups) {
				t.Fatalf("v%d %q unexpected migration for %q with groups %+v: %+v", version, tc.template, tc.rules[0], tc.groups, cfg)
			}
		}
	}
}

func TestUpgradeStandardPreservesExplicitSettings(t *testing.T) {
	for _, version := range []int{5, 6} {
		cfg := GeneratorConfig{
			Template: "standard", Rules: legacyStandardRulesV4(), BaseConfig: DefaultBaseConfig,
			Groups: []ProxyGroupSpec{selectGroup(groupAI, nil, true), legacyOverseasDNSGroupV1()},
		}
		cfg.UpgradeLegacyTemplateConfig(version)
		want := legacyStandardRulesV4()
		if version == 5 {
			want = standardRules()
		}
		if !slices.Equal(cfg.Rules, want) || cfg.BaseConfig != DefaultBaseConfig ||
			len(cfg.Groups) != 2 || !isLegacyOverseasDNSGroup(cfg.Groups[1]) {
			t.Fatalf("v%d unexpected migration of explicit settings: %+v", version, cfg)
		}
	}
}

func TestUpgradeLegacyBaseConfig(t *testing.T) {
	for _, base := range []string{
		"",
		legacyGeneralSettingsV1 + legacyDNSSettingsV1,
		legacyGeneralSettingsV2 + legacyDNSSettingsV1,
		baseGeneralSettings + legacyDNSSettingsV2,
		strings.TrimSpace(DefaultBaseConfig),
	} {
		if !usesDefaultBaseConfig(base) || effectiveBaseConfig(base) != DefaultBaseConfig {
			t.Fatal("saved built-in base did not resolve to the current default")
		}
		cfg := GeneratorConfig{BaseConfig: base, Groups: []ProxyGroupSpec{selectGroup(groupSelect, nil, true)}}
		cfg.UpgradeLegacyTemplateConfig(3)
		if cfg.BaseConfig != "" || groupIndex(cfg.Groups, groupOverseasDNS) != 1 {
			t.Fatal("legacy built-in base should use the current default and gain the overseas group")
		}
		if g := cfg.Groups[1]; g.Type != "select" || g.Hidden || g.Lazy {
			t.Fatalf("upgraded overseas group should be visible select: %+v", g)
		}
	}
	v4 := GeneratorConfig{
		Template:   "standard",
		BaseConfig: strings.TrimSpace(baseGeneralSettings + legacyDNSSettingsV2),
		Groups: []ProxyGroupSpec{
			selectGroup(groupSelect, nil, true),
			selectGroup(groupAI, []string{groupSelect, groupAuto}, true),
			legacyOverseasDNSGroupV1(),
		},
		Rules: legacyStandardRules,
	}
	v4.UpgradeLegacyTemplateConfig(4)
	if v4.BaseConfig != "" {
		t.Fatalf("v4 verbatim default base should reset to empty, got %q", v4.BaseConfig)
	}
	if g := v4.Groups[2]; g.Type != "select" || g.Hidden || g.Lazy || !g.IncludeAllNodes || len(g.Proxies) != 0 {
		t.Fatalf("v4 legacy hidden overseas DNS group did not upgrade: %+v", g)
	}
	if !slices.Equal(v4.Rules, legacyStandardRules) || !slices.Equal(v4.Groups[1].Proxies, []string{groupSelect, groupAuto}) {
		t.Fatalf("v4 explicitly saved rules or AI group must not be rewritten: %+v", v4)
	}
	doc, _ := renderSubscriptionForTest(t, GeneratorConfig{
		BaseConfig: strings.TrimSpace(baseGeneralSettings + legacyDNSSettingsV2),
		Groups:     []ProxyGroupSpec{selectGroup(groupSelect, nil, true), legacyOverseasDNSGroupV1()},
		Rules:      []string{"MATCH," + groupSelect},
	}, Proxy{"name": "remote", "type": "ss"})
	if g := doc.group(t, groupOverseasDNS); g.Type != "select" || g.Hidden || !slices.Equal(g.Proxies, []string{"remote"}) {
		t.Fatalf("rendering legacy v4 hidden overseas group should emit visible select group: %+v", g)
	}
	if !slices.Contains(doc.DNS.FakeIPFilter, "+.nexon.com") {
		t.Fatalf("rendering legacy v4 base config should include Nexon fake-ip-filter: %v", doc.DNS.FakeIPFilter)
	}
	const custom = "ipv6: false\ndns: {enable: false}"
	cfg := GeneratorConfig{BaseConfig: custom}
	cfg.UpgradeLegacyTemplateConfig(4)
	if cfg.BaseConfig != custom || effectiveBaseConfig(cfg.BaseConfig) != custom || usesDefaultBaseConfig(custom) {
		t.Fatal("custom base must be preserved")
	}
}
