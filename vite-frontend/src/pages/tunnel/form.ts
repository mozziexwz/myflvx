import type { InIpMode, ListenFamily } from "@/api/types";

interface TunnelChainNode {
  nodeId: number;
}

interface TunnelFormInput {
  inIpMode: InIpMode;
  listenFamily: ListenFamily;
  inIp: string;
  name: string;
  type: number;
  inNodeId: TunnelChainNode[];
  outNodeId?: TunnelChainNode[];
  trafficRatio: number;
}

interface TunnelNodeInput {
  name: string;
  serverIp?: string;
  serverIpV4?: string;
  serverIpV6?: string;
  isRemote?: number;
  forwardMode?: string;
  supportsIpv6Only?: boolean;
  tcpListenAddr?: string;
  udpListenAddr?: string;
  id: number;
  status: number;
}

export const createTunnelFormDefaults = () => {
  return {
    name: "",
    type: 1,
    inNodeId: [],
    outNodeId: [],
    chainNodes: [],
    flow: 1,
    trafficRatio: 1.0,
    inIp: "",
    inIpMode: "auto" as const,
    listenFamily: "auto" as const,
    ipPreference: "",
    status: 1,
  };
};

export function ipFamily(raw?: string): "v4" | "v6" | undefined {
  const host = raw?.trim().replace(/^\[(.*)\]$/, "$1");

  if (!host) return;
  if (/^(\d{1,3}\.){3}\d{1,3}$/.test(host)) {
    if (host.split(".").every((part) => Number(part) <= 255 && String(Number(part)) === part)) return "v4";

    return;
  }
  if (!host.includes(":") || !/^[\da-f:.]+$/i.test(host)) return;
  try {
    const canonical = new URL("http://[" + host + "]/").hostname;

    return canonical.startsWith("[::ffff:") ? "v4" : "v6";
  } catch {
    return;
  }
}

function validDomain(host: string) {
  const name = host.replace(/\.$/, "");

  return name.length <= 253 && /[a-z]/i.test(name) &&
    name.split(".").every((part) => /^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?$/i.test(part));
}

export function ingressIpFamily(raw?: string) {
  const family = ipFamily(raw);
  const host = raw?.trim().replace(/^\[(.*)\]$/, "$1");

  if (!family || !host || host === "0.0.0.0") return;
  if (host.includes(":")) {
    const canonical = new URL("http://[" + host + "]/").hostname;

    if (canonical === "[::]" || canonical === "[::ffff:0:0]") return;
  }

  return family;
}

export function nodeIngressAddresses(node: TunnelNodeInput, family: ListenFamily) {
  const addresses: string[] = [];

  for (const key of ["v4", "v6"] as const) {
    if (family !== "auto" && key !== family) continue;
    const host = [key === "v4" ? node.serverIpV4 : node.serverIpV6, node.serverIp]
      .find((value) => ingressIpFamily(value) === key);

    if (host) addresses.push(host.trim());
  }
  if (!addresses.length && family === "auto" && node.serverIp && validDomain(node.serverIp.trim())) {
    addresses.push(node.serverIp);
  }

  return addresses;
}

export function ingressProblem(form: TunnelFormInput, nodes: TunnelNodeInput[]): string {
  const family = form.listenFamily;
  const problems: string[] = [];

  for (const { nodeId } of form.inNodeId) {
    const node = nodes.find((n) => n.id === nodeId);

    if (!node) return "入口节点不可用，请重新选择";
    if (form.inIpMode !== "custom" && !nodeIngressAddresses(node, family).length) {
      problems.push(node.name + " 缺少" + (family === "auto" ? "入口" : family === "v6" ? " IPv6 " : " IPv4 ") + "地址");
    }
    if (family === "auto") continue;
    for (const addr of new Set([node.tcpListenAddr, node.udpListenAddr])) {
      if (addr && !["::", "[::]"].includes(addr) && ipFamily(addr) !== family) {
        problems.push(node.name + " 的监听地址 " + addr + " 与所选协议栈冲突");
      }
    }
    if (family === "v6") {
      if (node.isRemote === 1) problems.push(node.name + " 是联邦节点，无法确认仅 IPv6 监听能力");
      else if (node.forwardMode !== "nftables") {
        if (node.status !== 1) problems.push(node.name + " 离线，请等待节点上线");
        else if (!node.supportsIpv6Only) problems.push(node.name + " 不支持仅 IPv6 监听，请升级 Agent");
      }
    }
  }
  if (form.inIpMode === "custom") {
    const hosts = form.inIp.split(/[,\n]/).map((s) => s.trim()).filter(Boolean);

    if (!hosts.length) problems.push("请填写入口地址");
    for (const host of hosts) {
      const ip = ingressIpFamily(host);

      if (ip && family !== "auto" && family !== ip) problems.push(host + " 与入口协议栈冲突");
      if (!ip && !validDomain(host)) {
        problems.push("无效入口地址 " + host);
      }
    }
  }

  return problems.join("；");
}

export const validateTunnelForm = (
  form: TunnelFormInput,
  nodes: TunnelNodeInput[],
  isEdit = false,
): Record<string, string> => {
  const errors: Record<string, string> = {};

  if (!form.name.trim()) {
    errors.name = "请输入隧道名称";
  } else if (form.name.length < 2 || form.name.length > 50) {
    errors.name = "隧道名称长度应在2-50个字符之间";
  }

  if (!form.inNodeId || form.inNodeId.length === 0) {
    errors.inNodeId = "请至少选择一个入口节点";
  } else if (!isEdit) {
    // Only enforce online check for new tunnels. During edit the backend
    // allows existing offline nodes (user may be removing them).
    const offlineInNodes = form.inNodeId.filter((item) => {
      const node = nodes.find((n) => n.id === item.nodeId);

      return node && node.status !== 1;
    });

    if (offlineInNodes.length > 0) {
      errors.inNodeId = "所有入口节点必须在线";
    }
  }

  if (form.trafficRatio <= 0 || form.trafficRatio > 100.0) {
    errors.trafficRatio = "流量倍率须大于0，支持小数（如 0.5）";
  }

  if (form.type === 2) {
    if (!form.outNodeId || form.outNodeId.length === 0) {
      errors.outNodeId = "请至少选择一个出口节点";
    } else {
      if (!isEdit) {
        const offlineOutNodes = form.outNodeId.filter((item) => {
          const node = nodes.find((n) => n.id === item.nodeId);

          return node && node.status !== 1;
        });

        if (offlineOutNodes.length > 0) {
          errors.outNodeId = "所有出口节点必须在线";
        }
      }

      const inNodeIds = form.inNodeId.map((item) => item.nodeId);
      const outNodeIds = form.outNodeId.map((item) => item.nodeId);
      const overlap = inNodeIds.filter((id) => outNodeIds.includes(id));

      if (overlap.length > 0) {
        errors.outNodeId = "隧道转发模式下，入口和出口不能有相同节点";
      }
    }
  }

  const problem = ingressProblem(form, nodes);

  if (problem) errors.inIp = problem;

  return errors;
};

export const getTunnelTypeDisplay = (type: number) => {
  switch (type) {
    case 1:
      return { text: "端口转发", color: "primary" };
    case 2:
      return { text: "隧道转发", color: "secondary" };
    default:
      return { text: "未知", color: "default" };
  }
};

export const getTunnelFlowDisplay = (flow: number) => {
  switch (flow) {
    case 1:
      return "单向计算";
    case 2:
      return "双向计算";
    default:
      return "未知";
  }
};
