# 082 隧道入口 IP 采集策略与网络层协议栈隔离（v2 修订版）

## 一、背景与目标

当前系统在入口节点同时配置了 IPv4 和 IPv6 时，存在以下 4 个根因，导致管理员无法实现“仅分享 IPv6 / 禁用 IPv4 入口”：

1. **编辑隧道强制覆盖 `in_ip`**：`go-backend/internal/http/handler/mutations.go` 中 `tunnelUpdate` 忽略请求里的 `inIp`，每次保存都强制调用 `buildTunnelInIP(...)` 把入口节点的 IPv4 和 IPv6 全部重写回 `tunnel.in_ip`；`tunnelCreate` 在 `inIp` 留空时同样全量采集。
2. **转发列表、仪表盘、增强版中转与订阅均会泄露 IPv4**：
   - `go-backend/internal/store/repo/repository.go` 的 `resolveForwardIngress` 查询了 `tunnel.in_ip` 却未使用，默认回退读 `node.server_ip`（优先 IPv4）。
   - `go-backend/internal/store/repo/repository_enhanced.go` 的 `ListForwardEntryEndpoints` 默认回退 `node.server_ip`；且 `enhanced_relay.go` 的 `refreshRelayNodes` 会无条件用历史 `n.RelayHost` 覆盖入口地址、同一入口节点双栈时按 `NodeID` 误撞首条地址、无有效入口时继续保留旧节点进入订阅。
   - `vite-frontend/src/pages/forward.tsx` 的监听 IP 下拉框直接从节点读取 `serverIpV4`，后端 `forwardCreate` / `forwardUpdate` 亦未校验协议栈约束。
3. **网络层默认双栈监听**：GOST 节点默认监听 `[::]:端口`（Linux 下 `IPV6_V6ONLY=0`），即使前端隐藏 IPv4，用户或扫描器仍可通过 `节点IPv4:端口` 连通转发。
4. **策略下发可靠性缺失**：`mutations.go` 在隧道变更重下发存量转发时直接丢弃错误（`_ = h.syncForwardServices(...)`），且离线节点被当成普通警告跳过，容易造成“数据库与面板显示仅 IPv6、部分节点实际仍双栈监听”的假成功状态。

**本次目标**：
- **正交数据模型**：将**对外入口地址来源**（`in_ip_mode`: `auto` / `custom`）与**入口协议栈/网络监听策略**（`listen_family`: `auto` / `v4` / `v6`）解耦，完整支持：双栈自动采集、仅 IPv6 自动采集+纯 IPv6 监听、仅 IPv4 自动采集+纯 IPv4 监听、**手动填域名 + 仅 IPv6/IPv4 监听**、以及手动填 IPv6 + 双栈监听。
- **严格准入与零静默放宽**：
  - 单栈策略（`listen_family = v4/v6`）下，自动采集时入口节点缺少同族地址、仅 IPv6 监听时 GOST Agent 不支持 `ipv6Only`（旧版或离线无法确认能力）、节点显式配置了冲突的 `tcpListenAddr/udpListenAddr`、或 nftables 存量转发目标协议族冲突时，**保存前直接拦截并明确提示**。
  - 存量转发存在冲突的显式 `forward_port.in_ip` 时，**禁止无提示自动清空**；先返回受影响规则列表，由管理员明确确认后再在同一事务内清除并重下发。
  - 节点编辑时若删除的 IPv4/IPv6 正被自动单栈隧道依赖，**禁止删除**；允许修改的节点 IP 与关联自动隧道的 `in_ip` 在**同一事务**内原子更新。
- **全链路防泄露**：隧道 `inIp`、转发列表/仪表盘、监听 IP 选项与后端校验、增强版中转创建/编辑/刷新与订阅生成，全部统一遵守策略；失效中转节点停止写入订阅。
- **网络层真隔离与可观测生效**：
  - GOST 节点基于 Go 标准库 `tcp6`/`udp6` 原生启用 `IPV6_V6ONLY=1`（内核级拒绝 IPv4，且 100% 兼容 NAT/容器/动态 IPv6），并通过 WebSocket 握手上报能力位。
  - 区分“配置已保存”与“节点策略已生效”：禁止丢弃下发错误，部分失败或离线时明确返回未生效节点并挂载已有重连/重试恢复机制（`onNodeOnline` / `scheduleNodeLocalRuntimeRetry`）。
  - nftables 节点使用 `meta nfproto ipv4` / `meta nfproto ipv6` 限制入口协议族（注：修改 NAT 规则对**新建连接**立即生效；Linux conntrack 对已建立会话保持既有映射，属于内核 NAT 标准行为，本次不强行清空全局 conntrack）。

---

## 二、数据模型、迁移与兼容性设计

### 1. 数据库字段（SQLite / PostgreSQL 双兼容）

1. `model.Tunnel`（`go-backend/internal/store/model/model.go`）新增 **2 个字段**：
   ```go
   InIPMode     string `gorm:"column:in_ip_mode;type:varchar(16);not null;default:''"`     // "" / "auto" | "custom"
   ListenFamily string `gorm:"column:listen_family;type:varchar(16);not null;default:''"` // "" / "auto" | "v4" | "v6"
   ```
2. `model.Node`（`go-backend/internal/store/model/model.go`）新增 **1 个能力字段**：
   ```go
   Capabilities string `gorm:"column:capabilities;type:varchar(255);not null;default:''"` // 逗号分隔能力标记，如 "ipv6only"
   ```
3. 控制面与备份结构体同步补齐：
   - `model.TunnelRecord` 新增 `InIP string`、`InIPMode string`、`ListenFamily string`。
   - `model.NodeRecord` 新增 `Capabilities string`。
   - `model.TunnelBackup` 新增 `InIPMode string`（`json:"inIpMode,omitempty"`）与 `ListenFamily string`（`json:"listenFamily,omitempty"`）。
   - `model.ForwardPortBackup`（`model.go` L525）补齐既有遗漏字段 `InIP string`（`json:"inIp,omitempty"`），确保备份导出/导入完整保留精确监听地址。

### 2. 字段组合语义（6 类核心场景全覆盖）

| `inIpMode`（地址来源） | `listenFamily`（协议栈/网络监听） | 对外展示/采集行为 | 网络层监听行为（未指定单规则 `fp.InIP` 时） |
|---|---|---|---|
| `auto`（默认） | `auto`（默认双栈） | 自动采集入口节点的 IPv4 + IPv6（允许单栈节点，无 v4/v6 时回退 `server_ip`） | 保留节点默认监听（通常 `[::]:port` 双栈） |
| `auto` | `v6` | **仅采集 IPv6**；每个入口节点必须有合法 IPv6，缺一即禁止保存 | 仅监听 IPv6（`[::]:port` + `ipv6Only=true`，或保留节点精确 IPv6 监听地址） |
| `auto` | `v4` | **仅采集 IPv4**；每个入口节点必须有合法 IPv4，缺一即禁止保存 | 仅监听 IPv4（`0.0.0.0:port`，或保留节点精确 IPv4 监听地址） |
| `custom` | `auto` | 严格保留用户填写的域名/IP（如只填 IPv6 实现“仅隐藏 IPv4 但保留双栈监听”） | 保留节点默认监听（双栈） |
| `custom` | `v6` | 严格保留用户填写的域名或 IPv6；若填写了纯 IP 字面量，**禁止出现 IPv4** | 仅监听 IPv6（支持**手动域名 + 纯 IPv6 监听**！） |
| `custom` | `v4` | 严格保留用户填写的域名或 IPv4；若填写了纯 IP 字面量，**禁止出现 IPv6** | 仅监听 IPv4（支持**手动域名 + 纯 IPv4 监听**！） |

> **与 `ipPreference` 的彻底解耦**：`ipPreference`（`""` / `"v4"` / `"v6"`）**仅控制隧道内部节点间拨号偏好（入口 → 转发链 → 出口）**，不再参与对外入口地址的排序或过滤。`auto + auto` 模式下对外入口地址固定按 `IPv4, IPv6` 顺序排列，前后端语义完全一致。

### 3. 历史数据迁移与旧接口兼容
- **SQLite / PostgreSQL 迁移**：
  - `prepareSQLiteLegacyColumns`（`repository.go`）为 `model.Tunnel` 补充 `"InIPMode"`, `"ListenFamily"`，为 `model.Node` 补充 `"Capabilities"`；PostgreSQL 由 `AutoMigrate` 自动加列。
- **存量隧道一次性数据迁移（防覆盖历史手填域名/自定义 IP）**：
  - 在 `migrateSchema(db)` 中扫描 `in_ip_mode = ''` 且 `in_ip IS NOT NULL AND TRIM(in_ip) != ''` 的历史隧道：
    - 读取其全部入口节点的 `server_ip` / `server_ip_v4` / `server_ip_v6` / `extra_ips` 集合；
    - 若 `tunnel.in_ip` 中存在任何一项**不在上述入口节点地址集合中**（例如管理员曾手填自定义域名），则将该隧道迁移为 `in_ip_mode = 'custom', listen_family = 'auto'`；
    - 其余存量隧道保持 `in_ip_mode = ''`（逻辑等价于 `auto`）与 `listen_family = ''`（逻辑等价于 `auto`）。
- **旧版 API 调用兼容**：
  - 请求显式传入 `inIpMode` / `listenFamily` 时严格校验枚举值，非法值直接报错。
  - `tunnelCreate` 未传 `inIpMode` 时：若 `inIp` 非空则默认为 `"custom"`，为空默认为 `"auto"`；未传 `listenFamily` 默认为 `"auto"`。
  - `tunnelUpdate` 未传 `inIpMode` / `listenFamily` 时：分别继承 `oldTunnel.InIPMode` / `oldTunnel.ListenFamily`（避免仅改名称等旧请求意外冲掉已有策略）。
- **备份导入导出**：
  - `ExportBackup` 写出 `TunnelBackup.InIPMode`、`TunnelBackup.ListenFamily` 和 `ForwardPortBackup.InIP`。
  - `ImportBackup` 写入上述字段，并在 `Tunnel` 的 `OnConflict.DoUpdates` 加入 `"in_ip_mode"`, `"listen_family"`；导入 `ForwardPort` 时还原 `InIP`（老备份缺少这些字段时安全落默认值）。

---

## 三、核心边界规则与安全机制

### 1. Agent `ipv6Only` 能力上报与强制前置检查（解决 P0-1）
- **Agent 上报**：`go-gost/x/socket/websocket_reporter.go` 的 `buildWebSocketCandidates` 在 `/system-info?...` 查询串中追加 `&caps=ipv6only`（可扩展逗号分隔能力集）。
- **面板记录**：
  - `go-backend/internal/ws/server.go` 的 `handleNode` 解析 `r.URL.Query().Get("caps")`，存入 `nodeSession.capabilities`，并随 `UpdateNodeOnline(...)` 持久化到 `node.capabilities`（老 Agent 不带 `caps` 参数时明确置空 `""`，绝不残留旧值）。
  - 提供方法 `wsServer.NodeHasCapability(nodeID int64, cap string) (online bool, supported bool)`。
  - `/api/v1/node/list` 返回 `capabilities`（或派生布尔 `supportsIpv6Only`），便于前端在隧道编辑弹窗里实时提示哪些入口节点需要升级 Agent。
- **严格准入**：当 `tunnelCreate` / `tunnelUpdate` 设定的 `listenFamily == "v6"` 时，对每个入口节点校验：
  - 若节点为 **GOST 本地节点**：必须当前**在线**且 `caps` 包含 `ipv6only`（若离线或未上报该能力，**直接禁止保存**，明确报错列出需要升级或待上线的节点名）。
  - 若节点为 **远程联邦节点（`is_remote == 1`）**：因当前无法确认对端节点是否支持 `ipv6Only`，`listenFamily == "v6"` 时同样**禁止保存**并明确提示原因。
  - 若节点为 **nftables 节点**：不依赖 GOST Agent，按下方 nftables 校验放行。
  - `listenFamily == "auto"` 与 `"v4"`（使用 `0.0.0.0:port` 旧 Agent 原生支持）保持对旧版 Agent 100% 兼容。

### 2. 策略下发生效追踪与恢复（解决 P0-2）
- **同一事务提交**：在 `tunnelUpdate` 中，更新 `tunnel` 表（`in_ip`, `in_ip_mode`, `listen_family`）与清理经管理员确认的冲突 `forward_port.in_ip`，放在**同一个数据库事务**内提交。
- **禁止静默丢弃下发错误**：
  - `tunnelUpdate` 触发存量转发重下发时，遍历受影响转发，收集 `syncForwardServicesWithWarnings` 返回的错误和节点离线/跳过警告（汇总按节点去重，明确区分 `appliedCount`、`failedNodes`、`warnings`）。
  - 对于 nftables 节点，按涉及的入口节点去重后**每个节点仅调用一次 `syncNftablesNode(nodeID)`**，失败同样记入 `failedNodes` / `warnings`。
  - 对每个下发失败或离线的 GOST 节点，主动调用已有的 `h.scheduleNodeLocalRuntimeRetry(nodeID)`（`upgrade.go`），同时依靠已有的 `onNodeOnline` → `redeployLocalNodeRuntime(nodeID)` 在节点重启/重连后自动重放最新 `ipv6Only` 配置。
  - API 返回 `code: 0` 时若 `warnings` 或 `failedNodes` 非空，必须在 `data` 中返回 `{ "warnings": [...], "failedNodes": [...], "partial": true }`；前端据此展示醒目的「配置已保存，但部分节点尚未生效（含节点名与失败原因）」提示与重试引导，绝不伪装成“全部已生效”。

### 3. 节点精确监听地址与存量 `forward_port.in_ip` 保护（解决 P1-2）
- **节点级 `TCPListenAddr` / `UDPListenAddr`（`control_plane.go`）**：
  - `listenFamily == "auto"`：保持原行为不变。
  - `listenFamily == "v4"`：
    - 若节点配置为通配（`""`、`"::"`、`"[::]"`、`"0.0.0.0"`）→ 使用 `"0.0.0.0:<port>"`。
    - 若节点配置为具体 IPv4 地址（如 `"10.42.0.9"`）→ **保留该精确绑定地址**，不扩大监听范围。
    - 若节点配置为具体 IPv6 地址 → 属于配置冲突，**在隧道保存前置校验中直接报错拒绝**。
  - `listenFamily == "v6"`：
    - 若节点配置为通配（`""`、`"::"`、`"[::]"`）→ 使用 `"[::]:<port>"` + `listener.metadata.ipv6Only = true`。
    - 若节点配置为具体 IPv6 地址（如 `"2001:db8::10"`）→ **保留该精确绑定地址**并附加 `ipv6Only = true`（不扩大监听范围）。
    - 若节点配置为 `"0.0.0.0"` 或具体 IPv4 地址（如 `"10.42.0.9"`）→ 属于配置冲突，**在隧道保存前置校验中直接报错拒绝**。
- **存量转发显式 `forward_port.in_ip`（二次确认机制）**：
  - `tunnelUpdate` 切换 `listenFamily`（如改为 `v6` 或 `v4`）前，查询该隧道下所有转发（含暂停状态）中 `forward_port.in_ip != ""` 且协议族与新 `listenFamily` 冲突的记录：
    - 仅切换协议栈时，符合新协议族的精确绑定**原样保留**。
  - 单入口扩为多入口时，多入口转发无法编辑单独的监听 IP。所有非空绑定均算作冲突，包括暂停转发及符合新协议族的绑定。即使维持 `listenFamily=auto` 也要确认。
  - 两类冲突共用一次确认流程。同一条绑定仅列一次。
    - 若存在冲突记录且请求未携带 `clearConflictingForwardBindIps: true`：**拒绝保存**，返回冲突详情（包含冲突数量、转发 ID、转发名称、当前绑定 IP），提示前端弹出确认框。
    - 管理员确认后，前端携带 `clearConflictingForwardBindIps: true` 重提交；后端在**同一事务**内仅清空冲突的那批 `forward_port.in_ip`（转为隧道默认监听）并随后重下发全部受影响转发。

### 4. nftables 存量转发前置校验（解决 P0-4）
- 当隧道任一入口节点是 `nftables` 模式且新的 `listenFamily` 为 `"v4"` 或 `"v6"` 时：
  - **在落库前**查询该隧道下的**全部存量转发（包括暂停状态 `status == 0` 和运行状态 `status == 1`）**；
  - 逐条解析 `remote_addr` 的目标 IP 协议族，凡与新 `listenFamily` 不匹配者全部收集；
  - 存在任何冲突时**直接禁止保存**，返回冲突数量和具体规则名称/目标地址清单，**绝不破坏该节点上其他正常转发的 nftables 规则**。
- `validateNftablesForwardRequest`（创建/编辑转发时）同样校验：目标 IP 协议族必须与所属隧道 `listenFamily` 兼容（`v6` 禁止 IPv4 目标、`v4` 禁止 IPv6 目标）。
- `RenderTable` 与 `RuleHash`（`go-backend/internal/runtime/nftables/renderer.go`）：
  - `Rule` 新增 `IngressFamily string`（`""` / `"ipv4"` / `"ipv6"`）。
  - `prerouting` 规则在 `IngressFamily != ""` 时前置 `meta nfproto ipv4` 或 `meta nfproto ipv6`（遵循 nftables 官方语法 `meta nfproto {ipv4 | ipv6}`），并将 `IngressFamily` 纳入 `RuleHash`。

### 5. 增强版中转与订阅全链路防泄露（解决 P0-3）
必须同步改造 `enhanced_relay.go`、`enhanced_proxy_node.go`、`enhanced_subscription.go`：
1. **中转创建 / 绑定 / 编辑校验**（`proxyNodeRelayCreate`、`proxyNodeRelayBind`、`proxyNodeUpdate`）：
   - 读取转发所属隧道的 `in_ip_mode` 与 `listen_family`。
   - 若用户手动填了 `relayHost` 且其为 IP 字面量，校验其必须符合隧道的 `listen_family`（如 `v6` 隧道禁止填写 IPv4 `relayHost`，直接报错拒绝；域名允许）。
2. **`refreshRelayNodes`（`enhanced_relay.go`）修复 3 个缺陷**：
   - **拦截冲突的历史 `n.RelayHost`**：若历史存量中转节点存有 `n.RelayHost` 且其为与当前隧道 `listen_family` 冲突的 IP（例如旧 IPv4），**禁止继续使用该 `RelayHost`**，改为自动切换为当前合法入口 `entry.Host`（并同步清空或覆盖失效的 `RelayHost`）；若无任何合法入口则标记该中转节点为无效。
   - **修复单节点双栈匹配碰撞**：当同一 `NodeID` 返回 IPv4 和 IPv6 两条 `ForwardEntryEndpoint` 时，匹配顺序为：① 精确匹配 `(NodeID, Server)`；② 匹配 `(NodeID, 同协议族 IPv4/IPv6)`；③ 回退匹配同 `NodeID` 首条合法端点。确保双栈生成的两个中转节点刷新后各自保持对应 IPv4 / IPv6，不会都撞成第一条。
   - **无有效入口时停止分发**：返回或标记不可用的中转节点（如 `refreshRelayNodes` 返回 `(nodes, invalidIDs, warnings)`）；在 `enhanced_subscription.go` 的 `resolveGeneratorNodes` 中**跳过所有位于 `invalidIDs` 中的失效中转节点，禁止写入订阅**，并在 `subscriptionPreview` 的 `warnings` 中明确提示原因（例如“中转节点「xxx」已不符合隧道仅 IPv6 策略且无可用入口，已从订阅中跳过”）。

### 6. 节点删除 IP 保护与同事务刷新（解决 P1-3 与细节冲突）
- 在 `nodeUpdate`（`mutations.go`）落库前，检查以该节点为入口的所有 `in_ip_mode == "auto"` 隧道：
  - 若存在 `listen_family == "v6"` 隧道，且节点更新后无合法 IPv6 → **直接禁止保存节点**并列出依赖的隧道名。
  - 若存在 `listen_family == "v4"` 隧道，且节点更新后无合法 IPv4 → **直接禁止保存节点**并列出依赖的隧道名。
  - 若节点更新了 `tcpListenAddr` / `udpListenAddr`，同样校验不能与关联单栈隧道的 `listen_family` 冲突。
- 将 `UpdateNode` 与 `RefreshAutoTunnelInIPsForNodeTx(tx, id)` 放入**同一个数据库事务**提交，避免“只记日志导致隧道 `in_ip` 漂移”。

### 7. 多入口自定义地址与端口映射规则（解决 P1-4）
在 `resolveForwardIngress`（`repository.go`）和 `ListForwardEntryEndpoints`（`repository_enhanced.go`）中对 `in_ip_mode == "custom"` 明确规则：
- 单入口或全部 `forward_port` 端口相同时：`tunnel.in_ip` 中每个去重自定义 host 配该端口。
- 多入口且存在不同端口时：
  - 若 `len(customHosts) == len(fpRows)`，按入口节点顺序**一对一配对** `customHosts[i]:fpRows[i].Port`（不做笛卡尔积错误组合）。
  - 否则按 `fpRows[0].Port` 与去重 `customHosts` 组合，并在隧道前端提示“多入口使用手动指定地址且存在差异端口时，请保持地址数量和顺序与入口节点一致，或使用自动采集模式”。
- **所有路径最终兜底防泄露**：在 `resolveForwardIngress` 和 `ListForwardEntryEndpoints` 中，即便 `fp.InIP` 非空，若其协议族与隧道 `listen_family` 冲突（例如历史脏数据），**绝不输出冲突的 IP**，改为回退到符合 `listen_family` 的合法入口（无合法入口则跳过）。

---

## 四、分模块代码改造清单

### 模块 1：`go-gost`（Agent `ipv6Only` 监听 + 能力上报）
1. `go-gost/x/listener/tcp/metadata.go` & `listener.go`：
   - 新增 `ipv6Only bool`（`mdutil.GetBool(md, "ipv6Only")`）。
   - `Init` 中：`if xnet.IsIPv4(l.options.Addr) { network = "tcp4" } else if l.md.ipv6Only { network = "tcp6" }`（Go 标准库自动设置 `IPV6_V6ONLY=1`）。
2. `go-gost/x/listener/udp/metadata.go` & `listener.go`：
   - 新增 `ipv6Only bool`（`mdutil.GetBool(md, "ipv6Only")`）。
   - `Init` 中：`if xnet.IsIPv4(l.options.Addr) { network = "udp4" } else if l.md.ipv6Only { network = "udp6" }`。
3. `go-gost/x/socket/websocket_reporter.go`：
   - `buildWebSocketCandidates` 在查询串末尾追加 `&caps=ipv6only`。
   - 同步更新 `websocket_reporter_test.go` 验证查询串包含 `caps=ipv6only`。
4. 真实回环网络单元测试：
   - `go-gost/x/listener/tcp/listener_test.go`：监听 `[::]:0` + `ipv6Only: true`，验证 `[::1]:port` Dial 成功、数据可收发，且 `127.0.0.1:port` Dial 失败（无 IPv6 回环时 `t.Skip`）。
   - `go-gost/x/listener/udp/listener_test.go`：监听 `[::]:0` + `ipv6Only: true`，验证 `[::1]:port` 实际 UDP 数据收发成功，向 `127.0.0.1:port` 发包时 listener 端在超时窗口内**收不到任何数据且客户端收不到回包**（验证真实数据收发而非仅 Dial）。

### 模块 2：`go-backend/internal/ws/` & `internal/store/`
1. `go-backend/internal/ws/server.go`：
   - `nodeSession` 新增 `capabilities string`；`handleNode` 解析 `query.Get("caps")` 并传入 `UpdateNodeOnline`。
   - 新增 `NodeHasCapability(nodeID int64, capability string) (online bool, supported bool)`。
2. `go-backend/internal/store/model/model.go`：
   - `Tunnel` / `TunnelRecord` / `TunnelBackup` 新增 `InIPMode`, `ListenFamily`（`TunnelRecord` 补 `InIP`）。
   - `Node` / `NodeRecord` 新增 `Capabilities`。
   - `ForwardPortBackup` 补充 `InIP string`（`json:"inIp,omitempty"`）。
3. 新增 `go-backend/internal/store/repo/tunnel_ingress.go`：
   - `TunnelInIPModeAuto` / `TunnelInIPModeCustom`、`TunnelListenFamilyAuto` / `TunnelListenFamilyV4` / `TunnelListenFamilyV6`。
   - `NormalizeTunnelInIPMode`、`NormalizeTunnelListenFamily`、`ParseCustomTunnelInIPs`（校验 IPv4/IPv6/域名合法性，并按 `listenFamily` 拒绝不合法 IP 字面量）。
   - `ExtractNodeIPv4` / `ExtractNodeIPv6`（严格同族提取，绝不跨族回退）。
   - `HostMatchesListenFamily(host, listenFamily string) bool`（对 IP 字面量按族校验，对域名返回 true）。
   - `ResolveNodeIngressHosts(inIPMode, listenFamily, tunnelInIP, serverIP, serverIPv4, serverIPv6 string) []string`（不依赖 `ipPreference`，自动双栈固定 `v4, v6`）。
   - `NodeSupportsCapability(capabilities, capName string) bool`。
4. `go-backend/internal/store/repo/repository.go`：
   - `prepareSQLiteLegacyColumns` 为 `Tunnel` 加 `"InIPMode"`, `"ListenFamily"`，为 `Node` 加 `"Capabilities"`；`migrateSchema` 增加存量自定义 `in_ip` 保护迁移。
   - `ListNodes` 返回 `capabilities` 与 `supportsIpv6Only`；`ListTunnels` 返回 `inIpMode`、`listenFamily`。
   - `resolveForwardIngress` 联表读取 `tunnel.in_ip, tunnel.in_ip_mode, tunnel.listen_family` 与 `node.server_ip_v4, node.server_ip_v6`，实现统一过滤、自定义多入口映射与 `fp.InIP` 防泄露兜底。
   - `ExportBackup` / `ImportBackup` 补齐 `InIPMode`、`ListenFamily`、`ForwardPortBackup.InIP`。
5. `go-backend/internal/store/repo/repository_mutations.go`、`repository_flow.go`、`repository_control.go`、`repository_enhanced.go`：
   - `UpdateNodeOnline` 增加 `capabilities string` 并持久化；`GetNodeRecord` 填充 `Capabilities`；`GetTunnelRecord` 填充 `InIP`、`InIPMode`、`ListenFamily`。
   - `CreateTunnelTx` / `UpdateTunnelTx` 增加 `inIPMode`, `listenFamily`。
   - 新增 Repository 方法（严禁 handler 直调 `repo.DB()`）：
     - `ListConflictingForwardPortBindingsTx(tx *gorm.DB, id int64, family string, expanding bool) ([]ConflictingForwardBinding, error)`
     - `ClearConflictingForwardPortBindIPsTx(tx *gorm.DB, bindings []ConflictingForwardBinding) error`
     - `ListAutoTunnelsByEntryNode(nodeID int64) ([]model.Tunnel, error)`
     - `UpdateNodeAndRefreshAutoTunnelsTx(...)`（或事务版 `UpdateNodeTx` + `RefreshAutoTunnelInIPsForNodeTx`）
     - `ListAllForwardsByTunnel(tunnelID int64) ([]model.ForwardRecord, error)`（含暂停状态，供 nftables 全量预检）
   - `ListForwardEntryEndpoints`（`repository_enhanced.go`）复用统一解析规则并透出 `TunnelListenFamily`（或只返回合法端点），彻底杜绝泄露。

### 模块 3：`go-backend/internal/http/handler/` & `internal/runtime/nftables/`
1. `go-backend/internal/http/handler/mutations.go`：
   - `tunnelCreate` / `tunnelUpdate`：
     - 校验 `inIpMode`、`listenFamily`、自定义地址格式与协议族兼容。
     - 单栈模式（`v4`/`v6`）逐一校验节点 `tcpListenAddr/udpListenAddr` 无冲突。仅 `auto` 采集要求每个节点提供同族地址。`custom` 允许仅配置 DDNS 域名的节点。
     - `listenFamily == "v6"` 校验全部 GOST 入口节点在线且支持 `ipv6only`（远程节点不支持时禁止保存）。
     - nftables 入口节点全量预检该隧道下所有存量转发（含暂停状态）目标协议族。
     - 存量 `forward_port.in_ip` 冲突检查：未传 `clearConflictingForwardBindIps: true` 时返回冲突明细拒绝保存；确认后与隧道更新在**同一事务**内清理。
     - 重下发存量转发时收集所有节点错误与离线 warning，nftables 按节点去重同步一次，对失败/离线 GOST 节点挂载 `scheduleNodeLocalRuntimeRetry`，并将 `warnings`/`failedNodes`/`partial` 明确返回前端。
   - `forwardCreate` / `forwardUpdate`：校验 `inIp` 符合所属隧道 `listenFamily`（及 `inIpMode`）。
   - `nodeUpdate`：前置校验删除 IPv4/IPv6 或修改监听地址不得破坏关联自动单栈隧道；校验通过后同事务更新节点并刷新关联自动隧道 `in_ip`。
2. `go-backend/internal/http/handler/control_plane.go`：
   - `buildForwardServiceConfigs` 按 `tunnel.ListenFamily` + `node.TCPListenAddr/UDPListenAddr` 精确决定 `serviceAddr` 与 `listener.metadata.ipv6Only`（保留节点合法精确绑定，合并 UDP 原有 `keepAlive`/`ttl` 元数据不覆盖）。
   - `fallbackForwardPortToDefaultBind` 自动继承新规则，绝不静默退回双栈。
3. `go-backend/internal/runtime/nftables/types.go`、`renderer.go` & `go-backend/internal/http/handler/nftables_runtime.go`：
   - `Rule.IngressFamily`（`""` / `"ipv4"` / `"ipv6"`），`RenderTable` 前置 `meta nfproto ipv4` / `meta nfproto ipv6`，`RuleHash` 纳入 `IngressFamily`。
   - `validateNftablesForwardRequest` 校验目标 IP 协议族与隧道 `listenFamily` 匹配。
4. `go-backend/internal/http/handler/enhanced_relay.go`、`enhanced_proxy_node.go`、`enhanced_subscription.go`：
   - 补齐 `relayHost` 协议族校验、`refreshRelayNodes` 历史冲突 `RelayHost` 清洗、双栈同节点精准匹配，以及失效中转节点停止写入订阅并给出 warning。

### 模块 4：`vite-frontend/`
> 严格遵守 `AGENTS.md`：仅从 `@/shadcn-bridge/heroui/*` 导入 UI 组件，不引入 `@heroui/*`，不新增前端测试框架。

1. `vite-frontend/src/api/types.ts`：
   - `TunnelApiItem` / `TunnelMutationPayload` 新增 `inIpMode?: "auto" | "custom" | ""`、`listenFamily?: "auto" | "v4" | "v6" | ""`、`clearConflictingForwardBindIps?: boolean`。
   - `Node` 类型新增 `capabilities?: string`、`supportsIpv6Only?: boolean`。
2. `vite-frontend/src/pages/tunnel/form.ts` & `vite-frontend/src/pages/tunnel.tsx`：
   - UI 拆分为清晰的两组控件（位于同一「对外入口地址与协议栈」卡片内）：
     - **地址来源**：`自动从入口节点采集（默认）` / `手动指定入口地址`
     - **入口协议栈（控制展示范围与网络层监听）**：`IPv4 开关`（默认开）+ `IPv6 开关`（默认开），至少开一个；在**自动模式与手动模式下均可用**（支持手动域名 + 仅 IPv6 监听）。
   - 校验与前端反馈与后端严格对齐：
     - 自动采集且 `listenFamily === "auto"` 时，节点有任一可用入口地址即可。
     - `listenFamily === "v4"` 或 `"v6"` 时：仅自动采集要求每个入口节点填写同族 IP，手动指定时按协议栈校验用户填写的地址。为 `"v6"` 且入口含未支持 `ipv6only` 或离线的 GOST 节点时，实时告警提示升级 Agent 并阻止提交。
     - 保存返回存量 `forward_port.in_ip` 冲突列表时，弹出明确确认对话框展示受影响的转发列表，用户确认后再带 `clearConflictingForwardBindIps: true` 提交。
     - 保存返回 `partial: true` / `failedNodes` / `warnings` 时，明确展示“配置已保存，但部分节点尚未生效”及未生效节点列表。
   - 隧道卡片/表格展示 `双栈` / `仅 IPv6` / `仅 IPv4` 及 `手动` 徽章；“隧道内部通信地址偏好”文案明确注明仅影响内部拨号。
3. `vite-frontend/src/pages/forward.tsx`：
   - `tunnelInIpOptionMap` 按隧道 `listenFamily` 过滤监听 IP 下拉选项（`v6` 彻底隐藏 IPv4，`v4` 彻底隐藏 IPv6），切换隧道时自动重置不再合法的 `form.inIp`。

---

## 五、红线与约束

- **禁止修改** `install.sh`、`panel_install.sh` 与 `go-gost/x/internal/util/grpc/proto/*.pb.go`。
- **禁止** handler 层直接调用 `repo.DB()`。
- **禁止**使用 GORM `type:jsonb` 或 `type:serial`。
- **禁止**引入 `@heroui/*` 或前端测试框架。
- **禁止**静默丢弃存量转发下发错误、禁止无提示自动清空冲突绑定扩大监听面、禁止旧版 Agent 在未确认能力时假成功启用 `listenFamily=v6`。
- **不自动修改版本号、打 Tag、发布 Release 或 push**。

---

## 六、测试与验收标准

### 1. 自动化测试（必跑并全部通过）
1. **`go-gost/x` 真实网络行为测试**：
   - `cd go-gost/x && go test -v ./listener/tcp/... ./listener/udp/... ./socket/...`
   - 覆盖：
     - 仅 IPv6 TCP：`[::1]:port` 连通并收发成功，`127.0.0.1:port` 连接失败；
     - 仅 IPv6 UDP：`[::1]:port` 实际数据收发成功，向 `127.0.0.1:port` 发包时 listener 端收不到任何数据且无回包；
     - WebSocket 握手查询串携带 `caps=ipv6only`。
2. **`go-backend` 单元测试与合约测试**（新增 `go-backend/tests/contract/tunnel_in_ip_policy_contract_test.go` 及对应单元/handler 测试）：
   - **正交模型组合**：`auto+auto`、`auto+v6`、`auto+v4`、`custom(域名)+v6`、`custom(域名)+v4`、`custom(IPv6)+auto` 创建与再次编辑均严格保留不被覆盖；`custom+v6` 拒绝纯 IPv4 字面量。
   - **旧版 Agent 拦截**：入口节点未上报 `caps=ipv6only` 或离线时，`listenFamily="v6"` 禁止保存；`auto`/`v4` 继续兼容旧版 Agent。
   - **部分下发失败与重连恢复**：模拟一个入口节点成功、一个失败/离线 → 响应明确包含 `partial: true` 与失败节点，不得显示全部生效；模拟该节点重连触发 `onNodeOnline` → 自动补发带 `ipv6Only: true` 的最新配置。
   - **多入口缺失协议栈拦截**：`auto+v6` 下含纯 IPv4 节点禁止保存；`auto+auto` 允许单栈节点。
   - **存量冲突绑定二次确认**：隧道切 `v6` 时存在显式 IPv4 绑定的转发 → 首次请求拦截并返回冲突规则清单；携带 `clearConflictingForwardBindIps: true` 后同事务清理并重下发；仅切换协议栈时符合新协议族的精确绑定保持不变；节点自身精确监听地址不被擅自扩大。
   - **节点删除 IP 保护与同事务刷新**：存在关联 `auto+v6` 隧道时，删除节点 IPv6 禁止保存；修改节点 IPv6 地址时同事务刷新关联隧道 `in_ip`。
   - **全链路防泄露（含增强版中转与订阅）**：`v6` 隧道的 `forward/list`、`user/package`、`ListForwardEntryEndpoints`、`refreshRelayNodes`、`subscriptionPreview`/`subscriptionContent` 均绝不出现 IPv4；历史手动填了 IPv4 `RelayHost` 的中转节点在隧道切 `v6` 后不再输出旧 IPv4，无合法入口时从订阅中剔除并产出 warning；单节点双栈中转刷新不互相覆盖。
   - **nftables 存量冲突与规则渲染**：包含暂停中 IPv4 目标转发的 nftables 隧道切 `v6` → 保存前拦截，节点原规则不受影响；`RenderTable` 输出 `meta nfproto ipv4` / `meta nfproto ipv6` 且 `RuleHash` 随 `IngressFamily` 变化。
   - **历史迁移与备份恢复**：老隧道手填自定义域名迁移后归为 `custom` 不被覆写；`ExportBackup` / `ImportBackup` 完整保留 `inIpMode`、`listenFamily`、`ForwardPortBackup.InIP`。
3. **构建与静态检查**：
   ```bash
   cd go-gost/x && go test -v ./listener/tcp/... ./listener/udp/... ./socket/...
   cd go-gost && go build ./...
   cd go-backend && go vet ./...
   cd go-backend && go test ./...
   cd go-backend && go test ./tests/contract/...
   cd vite-frontend && npm run build
   ```

### 2. 上线前人工实机验收（非 CI，部署后由管理员验证）
- 在 **Linux 真实双栈 VPS** 上部署新版面板 + 新版 `flux_agent`：
  - GOST 隧道切为 `仅 IPv6` 后，分别从外部用 IPv6 和 IPv4 测试 TCP/UDP 连通性（确认 IPv6 正常转发且可连纯 IPv4 落地机，IPv4 入口直接拒绝/不通）；重启 `flux_agent` 后复测依然有效。
  - nftables 节点切为 `仅 IPv6` 后，检查 `nft list table inet flvx` 包含 `meta nfproto ipv6` 且外部 IPv4 新建连接不被转发。

---

## 七、任务清单

- [x] `go-gost/x`：为 `listener/tcp`、`listener/udp` 增加 `ipv6Only`（`tcp6`/`udp6`），在 `socket/websocket_reporter.go` 上报 `&caps=ipv6only`，并补充 TCP/UDP 真实回环隔离测试与握手测试。
- [x] `go-backend/internal/ws` & `internal/store`：新增 `Tunnel.InIPMode`、`Tunnel.ListenFamily`、`Node.Capabilities`、`ForwardPortBackup.InIP`，补齐 SQLite/PostgreSQL 迁移、存量自定义域名迁移保护、备份导入导出、`ws` 能力解析与 `NodeHasCapability`，并创建统一入口解析模块 `tunnel_ingress.go`。
- [x] `go-backend/internal/store/repo`：更新 `ListNodes`、`ListTunnels`、`resolveForwardIngress`、`ListForwardEntryEndpoints`、`CreateTunnelTx`、`UpdateTunnelTx`、`GetTunnelRecord`、`UpdateNodeOnline`，新增冲突绑定查询/事务清理、关联自动隧道查询/事务刷新及全量转发查询方法。
- [x] `go-backend/internal/http/handler` & `internal/runtime/nftables`：改造 `tunnelCreate` / `tunnelUpdate`（含 Agent 能力校验、nftables 存量含暂停转发预检、冲突绑定二次确认、同事务落库、逐节点下发结果回传与离线重试恢复）、`forwardCreate` / `forwardUpdate`、`nodeUpdate`、`control_plane.go`（精确监听保留 + `ipv6Only` 合并元数据）以及 `nftables` `meta nfproto ipv4/ipv6`。
- [x] `go-backend/internal/http/handler/enhanced_*.go`：改造 `enhanced_relay.go`、`enhanced_proxy_node.go`、`enhanced_subscription.go`，补齐 `relayHost` 协议栈校验、历史 IPv4 清洗、双栈同节点精准刷新与失效中转节点停止写入订阅。
- [x] `vite-frontend`：更新 `api/types.ts`、`pages/tunnel/form.ts`、`pages/tunnel.tsx`（地址来源 + 协议栈开关正交 UI、Agent 能力告警、冲突转发二次确认弹窗、部分下发未生效提示、列表徽章）与 `pages/forward.tsx`（按 `listenFamily` 过滤监听 IP 选项）。
- [x] 补齐并运行 `go-gost/x`、`go-backend`（单元 + 合约 + `go vet`）测试与 `vite-frontend` 构建，勾选完成项并如实记录验证结果与未执行项（如 Linux 实机双栈验收）。

## 八、实施与验证记录（2026-12-13）

v2 复审后未发现阻塞本地开发的 P0/P1 问题。四个模块及第六节自动化验收已完成。开发环境为 Windows amd64，Go 1.27.1，Node.js 24.17.0，npm 11.13.0。

| 目录 | 验证命令 | 本地结果 |
| --- | --- | --- |
| `go-gost/x` | `go test -v ./listener/tcp/... ./listener/udp/... ./socket/...` | 通过。另加 `-count=1` 重跑通过，TCP、UDP 真实回环隔离测试均未跳过，握手能力参数检查通过。 |
| `go-gost` | `go build ./...` | 通过。 |
| `go-backend` | `go vet ./...` | 通过。 |
| `go-backend` | `go test ./...` | 通过。覆盖 SQLite 旧库迁移、旧备份手填域名保护、事务回滚、过期地址过滤、精确监听和 nftables 规则渲染、哈希及按节点合并同步。 |
| `go-backend` | `go test ./tests/contract/...` | 通过。另加 `-count=1` 重跑通过。覆盖六种组合、能力与离线检查、暂停转发、绑定冲突确认、部分失败和重连恢复、备份恢复、双栈中转与订阅过滤。 |
| `vite-frontend` | `npm run build` | 通过。Windows 使用 `npm.cmd`，完成 TypeScript 检查与 Vite 构建。 |

- 用 Node 直接调用表单校验函数，检查六种组合、旧版及离线 Agent、监听地址冲突、通配与 IPv4 映射地址，均通过。没有新增前端测试框架。
- 适配既有测试在 Windows 下的临时目录与数据库释放、Git Bash 路径和权限位语义，保留非 Windows 的权限检查。此前既有限速合约用例 `TestBatchAssignInsertRollbackWhenLimiterDispatchFailsContract` 一度超时，单独重跑 5 次通过。增加 WebSocket 并发请求 ID 防重后，该用例和入口策略用例一起重跑 10 轮通过。未证实当次超时的根因。补充旧备份、离线 IPv4 和过期地址用例后，仓储与合约入口用例另跑 3 轮均通过。
- 数据库内部迁移序号由 6 升至 7，用于一次性识别历史自定义入口。未变更产品版本。升级前应备份数据库与节点配置。若回退至旧面板或旧 Agent，须恢复匹配的配置并重新检查实际监听范围，旧 Agent 无法保证 IPv6 单栈隔离。
- 本地合约使用模拟 Agent 和模拟 nftables 执行器。Linux 双栈 VPS 和 PostgreSQL 的后续外部实测结果见第十节。

## 九、基于 `4a053b0` 的边界修复（2026-12-13）

- [x] 单入口扩为多入口时，将该隧道全部非空 `forward_port.in_ip` 纳入 `conflicts`。管理员确认后，在更新隧道和入口链的同一事务中复查并清空绑定。同步端口时保留端口号，不再复制原单入口绑定。未改变已有多入口隧道的编辑行为，未批量清理历史数据。
- [x] 手动入口允许 DDNS 节点没有静态 IPv4/IPv6。表单、隧道保存、节点编辑与服务下发统一按地址来源校验。保留监听地址兼容性、手填地址格式与协议族、仅 IPv6 的 Agent 在线能力检查。自动采集沿用原校验。
- [x] 在修复前复现两项问题，修复后新增 2 个仓储单元测试和 2 个 HTTP 合约测试，连续 5 轮通过。覆盖暂停和同族绑定、重复冲突去重、未确认时原数据不变、清空后回滚、扩容后再次编辑、DDNS 节点下发、旧 Agent 拦截及自动模式拒绝缺少同族地址。
- [x] Windows 本地通过 `go vet ./...`、`go test ./...`、`go test ./tests/contract/...` 和 `npm run build`。另以 `go test -count=1 ./tests/contract/...` 无缓存复测通过。使用 Node 直接调用表单校验函数检查 DDNS、自动采集、TCP/UDP 监听冲突和离线或旧版 Agent，均通过。

本轮节点下发通过模拟 Agent 检查。使用 DDNS 时需确保域名能解析到当前监听协议族的可达地址。

## 十、2.2.13 发布前外部实测记录

以下为用户提供的外部实测结果，按验证场景脱敏记录。

### Linux 双栈 VPS 跨公网验证

测试环境为 Debian 13、Linux 6.12，系统保持 `bindv6only=0`。

- [x] 新版 `flux_agent` 自动上报 `caps=ipv6only`。入口节点离线时，面板拦截仅 IPv6 策略保存。
- [x] GOST 使用 `auto + v6` 时，内核监听 `[::]:port`，套接字启用 `IPV6_V6ONLY=1`。公网 IPv6 的 TCP 和 UDP 均能转发至纯 IPv4 目标，IPv4 的 TCP 和 UDP 均返回 `Connection refused`。
- [x] 编辑保存后仍为仅 IPv6，转发列表、用户套餐、中转和订阅均未出现 IPv4 入口。自定义域名配合仅 IPv6 监听正常。动态切至仅 IPv4 后，IPv6 入口被隔离。
- [x] 冲突绑定经二次确认后立即生效。重启 `flux_agent` 后隔离仍然有效。
- [x] 真实 Linux 内核成功应用 nftables 的 `meta nfproto ipv6` 规则。IPv6 TCP 和 UDP 的 DNAT 转发正常，计数器增长。IPv4 TCP 和 UDP 均被拒绝。存在目标协议族冲突的已暂停 IPv4 转发时，保存前即被拦截。

### 数据迁移与旧备份兼容性

- [x] PostgreSQL 17 实机迁移通过。`schema_version` 从 6 升至 7，正常新增 `node.capabilities`、`tunnel.in_ip_mode` 和 `tunnel.listen_family`。历史自定义域名隧道自动归为 `inIpMode=custom`、`listenFamily=auto`。
- [x] 真实 v1.0 旧备份已在临时隔离库完成全量导入，数据恢复正常。所有历史自定义入口均自动识别为 `inIpMode=custom`、`listenFamily=auto`，原始入口保持不变。验证结束后未留存备份数据。

### 尚未人工验证

- [ ] 浏览器端 UI 交互。
- [ ] 公网真实 DDNS 地址变化后的动态解析与连通性。
