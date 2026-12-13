package handler

import (
	"errors"
	"fmt"
	"strings"

	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
	"gorm.io/gorm"
)

type tunnelIngressPolicy struct {
	mode, family, hosts string
	bindings            []repo.ConflictingForwardBinding
}

func (h *Handler) resolveTunnelIngress(tx *gorm.DB, req map[string]any, state *tunnelCreateState, old *tunnelRecord) (tunnelIngressPolicy, error) {
	var p tunnelIngressPolicy
	raw := asString(req["inIp"])
	if old != nil {
		p.mode, p.family = old.InIPMode, old.ListenFamily
		if _, ok := req["inIp"]; !ok {
			raw = old.InIP
		}
	} else if strings.TrimSpace(raw) != "" {
		p.mode = "custom"
	}
	for key, target := range map[string]*string{"inIpMode": &p.mode, "listenFamily": &p.family} {
		if value, ok := req[key]; ok {
			s, valid := value.(string)
			if !valid {
				return p, fmt.Errorf("%s 参数无效", key)
			}
			*target = s
		}
	}
	var err error
	if p.mode, err = repo.NormalizeTunnelInIPMode(p.mode); err != nil {
		return p, err
	}
	if p.family, err = repo.NormalizeTunnelListenFamily(p.family); err != nil {
		return p, err
	}
	var hosts, problems []string
	var nft bool
	var ids []int64
	for _, in := range state.InNodes {
		n := state.Nodes[in.NodeID]
		if n == nil {
			return p, errors.New("入口节点不存在")
		}
		ids = append(ids, n.ID)
		if err := repo.CheckNodeIngress(n, p.family); err != nil {
			problems = append(problems, fmt.Sprintf("%s：%v", n.Name, err))
			continue
		}
		if isNftablesForwardMode(n.ForwardMode) {
			nft = true
		}
		if p.family == "v6" {
			online, supported := h.wsServer.NodeHasCapability(n.ID, "ipv6only")
			switch {
			case n.IsRemote == 1:
				problems = append(problems, n.Name+"：联邦节点无法确认仅 IPv6 监听能力")
			case isNftablesForwardMode(n.ForwardMode):
			case !online:
				problems = append(problems, n.Name+"：节点离线，无法确认仅 IPv6 监听能力")
			case !supported:
				problems = append(problems, n.Name+"：请升级 Agent 以支持仅 IPv6 监听")
			}
		}
		hosts = append(hosts, repo.ResolveNodeIngressHosts("auto", p.family, "", n.ServerIP, n.ServerIPv4, n.ServerIPv6)...)
	}
	if len(problems) > 0 {
		return p, errors.New(strings.Join(problems, "；"))
	}
	if p.mode == "auto" {
		raw = strings.Join(hosts, ",")
	}
	hosts, err = repo.ParseCustomTunnelInIPs(raw, p.family)
	if err != nil {
		return p, err
	}
	p.hosts = strings.Join(hosts, ",")
	if nft && p.family != "auto" {
		if state.Type != 1 || len(ids) != 1 {
			return p, errors.New("nftables 仅支持单入口直连隧道")
		}
		if old != nil {
			forwards, err := h.repo.ListForwardsByTunnelTx(tx, state.TunnelID)
			if err != nil {
				return p, err
			}
			for _, f := range forwards {
				if err := h.validateNftablesForwardRequest(&tunnelRecord{Type: state.Type, ListenFamily: p.family}, f.RemoteAddr, ids); err != nil {
					problems = append(problems, fmt.Sprintf("%s (%s)：%v", f.Name, f.RemoteAddr, err))
				}
			}
			if len(problems) > 0 {
				return p, fmt.Errorf("存在 %d 条 nftables 转发冲突：%s", len(problems), strings.Join(problems, "；"))
			}
		}
	}
	if old != nil {
		p.bindings, err = h.repo.ListConflictingForwardPortBindingsTx(tx, state.TunnelID, p.family)
	}
	return p, err
}

func validateForwardBindIP(raw, family string) error {
	if strings.TrimSpace(raw) == "" || family == "" || family == "auto" {
		return nil
	}
	if repo.IPFamily(raw) != family || !repo.HostMatchesListenFamily(raw, family) {
		return errors.New("监听 IP 无效或与隧道入口协议栈不符")
	}
	return nil
}

type ingressFailure struct {
	NodeID int64  `json:"nodeId"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type ingressApplyResult struct {
	AppliedCount int              `json:"appliedCount"`
	Partial      bool             `json:"partial"`
	FailedNodes  []ingressFailure `json:"failedNodes"`
	Warnings     []string         `json:"warnings"`
}

func (result *ingressApplyResult) warn(reason string) {
	result.Partial = true
	for _, msg := range result.Warnings {
		if reason == msg {
			return
		}
	}
	result.Warnings = append(result.Warnings, reason)
}

func (result *ingressApplyResult) fail(id int64, name, reason string) {
	result.warn(name + "：" + reason)
	for i, f := range result.FailedNodes {
		if f.NodeID == id {
			if !strings.Contains(f.Reason, reason) {
				result.FailedNodes[i].Reason += "；" + reason
			}
			return
		}
	}
	result.FailedNodes = append(result.FailedNodes, ingressFailure{id, name, reason})
}

// Reconcile once per nftables node. GOST failures are isolated per entry so that
// one unavailable node cannot stop the rest from applying the new listeners.
func (h *Handler) syncTunnelIngress(state *tunnelCreateState, result *ingressApplyResult) response.R {
	forwards, err := h.listForwardsByTunnel(state.TunnelID)
	if err != nil {
		result.warn("读取存量转发失败：" + err.Error())
	}
	for _, in := range state.InNodes {
		n := state.Nodes[in.NodeID]
		if err != nil {
			result.fail(n.ID, n.Name, err.Error())
			if !isNftablesForwardMode(n.ForwardMode) && n.IsRemote != 1 {
				h.scheduleNodeLocalRuntimeRetry(n.ID)
			}
			continue
		}
		if isNftablesForwardMode(n.ForwardMode) {
			if syncErr := h.syncNftablesNode(n.ID); syncErr != nil {
				result.fail(n.ID, n.Name, syncErr.Error())
			} else {
				result.AppliedCount++
			}
			continue
		}
		failed := false
		for i := range forwards {
			warnings, syncErr := h.syncForwardServicesForEntry(&forwards[i], "UpdateService", true, n.ID)
			if syncErr != nil {
				warnings = append(warnings, syncErr.Error())
			}
			for _, w := range warnings {
				result.fail(n.ID, n.Name, w)
				failed = true
			}
		}
		if failed {
			if n.IsRemote != 1 {
				h.scheduleNodeLocalRuntimeRetry(n.ID)
			}
		} else if len(forwards) > 0 {
			result.AppliedCount++
		}
	}
	return response.OK(result)
}
