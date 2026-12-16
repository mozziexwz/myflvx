package repo

import (
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"go-backend/internal/store/model"
	"gorm.io/gorm"
)

const (
	TunnelInIPModeAuto     = "auto"
	TunnelInIPModeCustom   = "custom"
	TunnelListenFamilyAuto = "auto"
	TunnelListenFamilyV4   = "v4"
	TunnelListenFamilyV6   = "v6"
)

func policyDefault(s string) string {
	if s == "" {
		return "auto"
	}
	return s
}

func NormalizeTunnelInIPMode(raw string) (string, error) {
	switch raw {
	case "", TunnelInIPModeAuto, TunnelInIPModeCustom:
		return policyDefault(raw), nil
	}
	return "", errors.New("入口地址来源无效")
}

func NormalizeTunnelListenFamily(raw string) (string, error) {
	switch raw {
	case "", TunnelListenFamilyAuto, TunnelListenFamilyV4, TunnelListenFamilyV6:
		return policyDefault(raw), nil
	}
	return "", errors.New("入口协议栈无效")
}

func NodeSupportsCapability(caps, name string) bool {
	for _, v := range strings.Split(caps, ",") {
		if name != "" && strings.EqualFold(strings.TrimSpace(v), name) {
			return true
		}
	}
	return false
}

// Treat IPv4-mapped IPv6 addresses as IPv4 in every path.
func literal(raw string) (netip.Addr, bool) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		raw = raw[1 : len(raw)-1]
	}
	a, err := netip.ParseAddr(raw)
	return a.Unmap(), err == nil && a.Zone() == ""
}

func IPFamily(host string) string {
	a, ok := literal(host)
	if !ok {
		return ""
	}
	if a.Is4() {
		return "v4"
	}
	return "v6"
}

func validDomain(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	alpha := false
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			switch {
			case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
				alpha = true
			case c == '-' || c >= '0' && c <= '9':
			default:
				return false
			}
		}
	}
	return alpha
}

func HostMatchesListenFamily(host, family string) bool {
	if _, err := NormalizeTunnelListenFamily(family); err != nil {
		return false
	}
	a, ok := literal(host)
	if !ok {
		return validDomain(host)
	}
	return !a.IsUnspecified() && (policyDefault(family) == "auto" || IPFamily(host) == family)
}

func ParseCustomTunnelInIPs(raw, family string) ([]string, error) {
	var result []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(c rune) bool { return c == ',' || c == '\n' || c == '\r' }) {
		host := strings.TrimSpace(part)
		if host == "" {
			continue
		}
		if !HostMatchesListenFamily(host, family) {
			return nil, fmt.Errorf("入口地址 %q 格式无效或与入口协议栈不符", host)
		}
		if a, ok := literal(host); ok {
			host = a.String()
		}
		key := strings.ToLower(host)
		if !seen[key] {
			result = append(result, host)
			seen[key] = true
		}
	}
	if len(result) == 0 {
		return nil, errors.New("请填写入口 IP 或域名")
	}
	return result, nil
}

func extractAddress(family string, values ...string) string {
	for _, v := range values {
		if a, ok := literal(v); ok && !a.IsUnspecified() && IPFamily(v) == family {
			return a.String()
		}
	}
	return ""
}

func ExtractNodeIPv4(v4, legacy string) string { return extractAddress("v4", v4, legacy) }

func ExtractNodeIPv6(v6, legacy string) string { return extractAddress("v6", v6, legacy) }

func ResolveNodeIngressHosts(mode, family, custom, legacy, v4, v6 string) []string {
	if mode == "custom" {
		hosts, _ := ParseCustomTunnelInIPs(custom, family)
		return hosts
	}
	var hosts []string
	if policyDefault(mode) != "auto" {
		return nil
	}
	legacy = strings.TrimSpace(legacy)
	for _, v := range []string{ExtractNodeIPv4(v4, legacy), ExtractNodeIPv6(v6, legacy)} {
		if v != "" && HostMatchesListenFamily(v, family) {
			hosts = append(hosts, v)
		}
	}
	if len(hosts) == 0 && policyDefault(family) == "auto" && validDomain(legacy) {
		hosts = append(hosts, legacy)
	}
	return hosts
}

// Single-stack listeners can narrow a wildcard but never replace a specific address.
func TunnelListenerHost(raw, family string) (string, error) {
	host := strings.TrimSpace(raw)
	if policyDefault(family) == "auto" {
		return host, nil
	}
	if host == "" || host == "::" || host == "[::]" {
		if family == "v4" {
			return "0.0.0.0", nil
		}
		if family == "v6" {
			return "::", nil
		}
	}
	if a, ok := literal(host); ok && IPFamily(host) == family {
		return a.String(), nil
	}
	return "", fmt.Errorf("监听地址 %q 与 IPv%s 策略冲突", raw, strings.TrimPrefix(family, "v"))
}

func entryNodesTx(tx *gorm.DB, id int64) ([]model.Node, error) {
	var nodes []model.Node
	err := tx.Model(&model.Node{}).Select("node.*").Joins("JOIN chain_tunnel ct ON ct.node_id = node.id").
		Where("ct.tunnel_id = ? AND ct.chain_type = ?", id, "1").Order("ct.inx, ct.id").Find(&nodes).Error
	return nodes, err
}

func migrateLegacyTunnelIngress(tx *gorm.DB) error {
	var rows []model.Tunnel
	if err := tx.Where("in_ip_mode = '' AND TRIM(in_ip) <> ''").Find(&rows).Error; err != nil {
		return err
	}
	return classifyLegacyIngress(tx, rows)
}

func classifyLegacyIngress(tx *gorm.DB, rows []model.Tunnel) error {
	for _, t := range rows {
		nodes, err := entryNodesTx(tx, t.ID)
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, node := range nodes {
			for _, s := range append(strings.Split(node.ExtraIPs.String, ","), node.ServerIP, node.ServerIPV4.String, node.ServerIPV6.String) {
				known[hostKey(s)] = true
			}
		}
		for _, host := range strings.FieldsFunc(t.InIP.String, func(c rune) bool { return c == ',' || c == '\n' || c == '\r' }) {
			if strings.TrimSpace(host) != "" && !known[hostKey(host)] {
				if err := tx.Model(&t).Updates(map[string]any{"in_ip_mode": "custom", "listen_family": "auto"}).Error; err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

func hostKey(host string) string {
	if a, ok := literal(host); ok {
		return a.String()
	}
	return strings.ToLower(strings.TrimSpace(host))
}

func entryTunnels(tx *gorm.DB, id int64, autoOnly bool) ([]model.Tunnel, error) {
	var tunnels []model.Tunnel
	q := tx.Where("id IN (?)", tx.Model(&model.ChainTunnel{}).Select("tunnel_id").Where("node_id = ? AND chain_type = ?", id, "1"))
	if autoOnly {
		q = q.Where("in_ip_mode IN ?", []string{"", "auto"})
	}
	err := q.Find(&tunnels).Error
	return tunnels, err
}

func (r *Repository) ListAutoTunnelsByEntryNode(id int64) ([]model.Tunnel, error) {
	return entryTunnels(r.db, id, true)
}

func CheckNodeIngress(node *model.NodeRecord, mode, family string) error {
	// Custom hosts may use DDNS. Only automatic collection needs a node address.
	if mode != TunnelInIPModeCustom && len(ResolveNodeIngressHosts("auto", family, "", node.ServerIP, node.ServerIPv4, node.ServerIPv6)) == 0 {
		if policyDefault(family) == "auto" {
			return errors.New("缺少入口地址")
		}
		return fmt.Errorf("未配置合法 IPv%s 地址", strings.TrimPrefix(family, "v"))
	}
	if family == "v4" || family == "v6" {
		for _, addr := range []string{node.TCPListenAddr, node.UDPListenAddr} {
			if _, err := TunnelListenerHost(addr, family); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Repository) ValidateNodeIngressChange(node *model.NodeRecord) error {
	tunnels, err := entryTunnels(r.db, node.ID, false)
	if err != nil {
		return err
	}
	return validateNodeDependencies(tunnels, node)
}

func validateNodeDependencies(tunnels []model.Tunnel, node *model.NodeRecord) error {
	var conflicts []string
	for _, t := range tunnels {
		if policyDefault(t.ListenFamily) == "auto" {
			continue
		}
		if err := CheckNodeIngress(node, t.InIPMode, t.ListenFamily); err != nil {
			conflicts = append(conflicts, t.Name+"："+err.Error())
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("以下隧道依赖该节点：%s", strings.Join(conflicts, "，"))
	}
	return nil
}

func (r *Repository) RefreshAutoTunnelInIPsForNodeTx(tx *gorm.DB, id int64) error {
	tunnels, err := entryTunnels(tx, id, false)
	if err != nil || len(tunnels) == 0 {
		return err
	}
	n, err := r.GetNodeRecordTx(tx, id)
	if err != nil {
		return err
	}
	if n == nil {
		return errors.New("入口节点不存在")
	}
	if err = validateNodeDependencies(tunnels, n); err != nil {
		return err
	}
	for _, t := range tunnels {
		if policyDefault(t.InIPMode) != "auto" {
			continue
		}
		nodes, err := entryNodesTx(tx, t.ID)
		if err != nil {
			return err
		}
		var hosts []string
		for _, node := range nodes {
			parts := ResolveNodeIngressHosts("auto", t.ListenFamily, "", node.ServerIP, node.ServerIPV4.String, node.ServerIPV6.String)
			if len(parts) == 0 {
				return fmt.Errorf("隧道 %s 的入口节点 %s 缺少可用地址", t.Name, node.Name)
			}
			hosts = append(hosts, parts...)
		}
		hosts, err = ParseCustomTunnelInIPs(strings.Join(hosts, ","), t.ListenFamily)
		if err != nil {
			return err
		}
		if err = tx.Model(&t).Update("in_ip", strings.Join(hosts, ",")).Error; err != nil {
			return err
		}
	}
	return nil
}

// Join the policy and the port in one snapshot, including when a forward changes tunnels.
func forwardIngress(db *gorm.DB, forwardID int64) ([]ForwardEntryEndpoint, sql.NullInt64, string, error) {
	type row struct {
		NodeID                                     int64
		NodeName, ServerIP, V4, V6, BindIP, Custom sql.NullString
		Port                                       int
		Mode, Family                               string
	}
	var rows []row
	err := db.Table("forward_port fp").Select(`fp.node_id, fp.port, fp.in_ip AS bind_ip, n.name AS node_name, n.server_ip,
 n.server_ip_v4 AS v4, n.server_ip_v6 AS v6, t.in_ip AS custom, t.in_ip_mode AS mode, t.listen_family AS family`).
		Joins("JOIN forward f ON f.id = fp.forward_id JOIN tunnel t ON t.id = f.tunnel_id").
		Joins("LEFT JOIN node n ON n.id = fp.node_id").
		Joins("LEFT JOIN chain_tunnel ct ON ct.tunnel_id = t.id AND ct.node_id = fp.node_id AND ct.chain_type = ?", "1").
		Where("fp.forward_id = ?", forwardID).Order("ct.inx, fp.id").Scan(&rows).Error
	out := make([]ForwardEntryEndpoint, 0)
	if err != nil || len(rows) == 0 {
		return out, sql.NullInt64{}, "", err
	}
	first := rows[0]
	// The configured listener belongs to a single port row. Display addresses
	// may be custom hostnames or expand to multiple IPs for the same row.
	var bindIP string
	// A legacy row can predate the single-stack policy. Do not expose
	// disallowed addresses through the editor or silently clear them here.
	if len(rows) == 1 && HostMatchesListenFamily(first.BindIP.String, first.Family) {
		bindIP = strings.TrimSpace(first.BindIP.String)
	}
	port := sql.NullInt64{Int64: int64(first.Port), Valid: first.Port > 0}
	seen := map[string]bool{}
	add := func(item row, host string) {
		key := formatForwardIngressAddress(host, int64(item.Port))
		if key == "" || seen[key] || !HostMatchesListenFamily(host, item.Family) {
			return
		}
		seen[key] = true
		out = append(out, ForwardEntryEndpoint{NodeID: item.NodeID, NodeName: item.NodeName.String, Host: host, Port: item.Port, TunnelListenFamily: policyDefault(item.Family)})
	}
	if first.Mode == "custom" {
		hosts, _ := ParseCustomTunnelInIPs(first.Custom.String, first.Family)
		// Without a one-to-one mapping only the first port can be advertised.
		for i, host := range hosts {
			item := first
			if len(hosts) == len(rows) {
				item = rows[i]
			}
			add(item, host)
		}
		return out, port, bindIP, nil
	}
	for _, item := range rows {
		if a, ok := literal(item.BindIP.String); ok && HostMatchesListenFamily(a.String(), item.Family) {
			add(item, a.String())
			continue
		}
		for _, host := range ResolveNodeIngressHosts(item.Mode, item.Family, "", item.ServerIP.String, item.V4.String, item.V6.String) {
			add(item, host)
		}
	}
	return out, port, bindIP, nil
}

type ConflictingForwardBinding struct {
	ID        int64  `json:"-"`
	ForwardID int64  `json:"forwardId"`
	Name      string `json:"name"`
	InIP      string `json:"inIp"`
}

func (r *Repository) ListConflictingForwardPortBindingsTx(tx *gorm.DB, id int64, family string, expanding bool) ([]ConflictingForwardBinding, error) {
	if !expanding && policyDefault(family) == "auto" {
		return nil, nil
	}
	var bindings []ConflictingForwardBinding
	err := tx.Table("forward_port fp").Select("fp.id,fp.forward_id,f.name,fp.in_ip").
		Joins("JOIN forward f ON f.id = fp.forward_id").Where("f.tunnel_id = ? AND TRIM(fp.in_ip) <> ''", id).Order("fp.id").Scan(&bindings).Error
	// Per-forward binds cannot be edited on a multi-entry tunnel.
	if err != nil || expanding {
		return bindings, err
	}
	var conflicts []ConflictingForwardBinding
	for _, b := range bindings {
		if IPFamily(b.InIP) != family || !HostMatchesListenFamily(b.InIP, family) {
			conflicts = append(conflicts, b)
		}
	}
	return conflicts, nil
}

func (r *Repository) ClearConflictingForwardPortBindIPsTx(tx *gorm.DB, bindings []ConflictingForwardBinding) error {
	for _, b := range bindings {
		res := tx.Model(&model.ForwardPort{}).Where("id = ? AND forward_id = ? AND in_ip = ?", b.ID, b.ForwardID, b.InIP).Update("in_ip", "")
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("转发绑定已变化，请刷新后重试")
		}
	}
	return nil
}
