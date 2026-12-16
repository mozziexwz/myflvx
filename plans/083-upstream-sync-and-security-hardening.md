# 083 上游核心同步与安全加固交接计划

> **文档性质**：供后续接手执行者（开发者 / 新会话 Agent）直接按阶段实施的完整交接计划。  
> **制定时间**：2026-12-16  
> **当前状态**：阶段 A 已推送（1548c29），阶段 B 已推送（0b72caf），阶段 C 已推送（56c8223）。阶段 D 暂缓。

---

## 一、当前基线快照（已核实事实）

接手时先确认本地基线仍与下表一致（若有新提交，先基于最新 `HEAD` 重新核对冲突面）：

| 组件 | 本地当前基线 | 上游最新状态 | 备注 |
|---|---|---|---|
| **本仓库 `myflvx`** (`origin`: `mozziexwz/myflvx`) | `main` @ `db55339` (tag `2.2.13`, 2026-12-13) | — | 基于 `2.2.0-alpha4` UI + 增强版订阅/部署/隧道策略 |
| **上游面板 `flvx`** (`upstream`: `Sagit-chu/flvx`) | 上次同步于 `3.0.1-rc7` (`46bfb86`, 2026-11-01，见本地 `30fd9ba`) | **`3.0.1-rc17`** (`8aad087`, 2026-12-14) | 领先 10 个版本 / 11 个提交（`rc8` ~ `rc17`） |
| **内置 GOST 核心** (`go-gost/`) | `core v0.3.1` + 本地 fork `x v0.5.3` (2025-02-18) | `gost` **`v3.3.3`** (2026-11-02) / nightly `v3.3.4-nightly.20261203`；`x` **`v0.34.2`**；`core` **`v0.6.1`** | 上游 `Sagit-chu/flvx` 最新 `rc17` 仍沿用同一 `x v0.5.3` fork；本地累积约 105 次定制提交 |
| **Go 运行时** | `1.26.10` (`go-backend/go.mod`, `go-gost/go.mod`, `go-gost/x/go.mod`, `go-backend/Dockerfile`) | **`1.26.12`**（1.26 分支最新；另有 `1.27.5`） | `1.26.10` 存在 6 个 stdlib CVE + 11 个 toolchain CVE（`1.26.11`/`1.26.12` 修复） |
| **Node.js 运行时** | `22.23.4` (`.node-version`, `vite-frontend/Dockerfile`) | **`22.24.0`** (2026-12-07) | 落后 2 个安全补丁版（`22.23.5`、`22.24.0`） |
| **Go 关键依赖** | `go-backend`: `x/crypto v0.42.0`, `proxyparser v0.4.6`；`go-gost`: `x/crypto v0.50.0`, `x/net v0.53.0`, `quic-go v0.59.0`, `grpc v1.80.0`, `pion/dtls/v3 v3.0.11` | `x/crypto v0.62.0`, `x/net v0.65.0`, `quic-go v0.59.1` (最新 `v0.66.0`), `grpc v1.86.0`, `pion/dtls v3.1.13+`, `proxyparser v0.5.7` | 含多项已披露 SSH/HTTP2/QUIC/DTLS 漏洞及订阅解析修复 |
| **前端关键依赖** | `react-router-dom 6.30.3` 等 | `npm audit --omit=dev` 报告 5 项（含 `react-router` Open Redirect / ReDoS、`postcss`、`tar`）；全量 18 项 | 优先处理生产运行时依赖，构建期依赖审慎更新 |
| **`mihomo_script`** | `mozziexwz/mihomo_script` `1.2.1` (`f26499d`) | `1.2.1` (2026-11-05) | 已最新，无需同步 |

### 接手前置检查（只读）

```powershell
git status -sb
git log -n 5 --oneline
git fetch upstream --tags
git log --oneline 46bfb86..upstream/main
```

---

## 二、核心技术决策与硬性约束（执行前必读）

### 1. 架构决策：不整包重基官方 `go-gost`，改为「上游 FLVX 补丁 + 官方定点安全补丁」
- **禁止**直接把 `go-gost/` 整包升级到官方 `go-gost/gost v3.3.3` / `x v0.34.2` / `core v0.6.1`。
  - 原因：`go-gost/` 已深度 fork（约 105 次 FLVX/myflvx 提交），且上游 `Sagit-chu/flvx` 最新版也未重基；单方面重基会引入大量破坏性接口改动，并导致后续每次同步 `Sagit-chu/flvx` 的 Agent 补丁都无法直接对齐。
- 官方 `go-gost` 已披露安全问题核查结论：
  - **`CVE-2026-98432`（MPTCP，必做）**：Go 1.24+ 在 Linux 上默认对 TCP 监听开启 MPTCP，暴露未打内核补丁机器的远程 root 利用链。**必须**在 `go-gost` 和 `go-backend` 默认关闭 MPTCP（`godebug multipathtcp=0`）。
  - **`GHSA-m2qc-4jx5-f895`（Redis 协议嗅探 DoS，不受影响）**：已核查 `go-gost/x/internal/util/sniffing/` 仅有 `sniff.go` / `sniffer.go`，无 `sniffer_redis.go` / `ParseRedisMetadata`，无需处理。
  - **`Gost-Target` 策略绕过（`dd65d46`，顺手修）**：FLVX 默认不启用 HTTP 代理，但 `go-gost/x/handler/http/handler.go` 仅需补两行同步 `req.URL.Host = h`，零副作用。
  - **SSH Dialer HostKey 校验（`358198b`，暂不强推）**：FLVX 不下发 GOST SSH 链，且上游该修复为破坏性变更，暂不引入。

### 2. 项目硬性红线（绝对不可违反）
1. **不引入商业授权**：移植上游提交（尤其是 `rc16` #584 或其他涉及 `handler.go` / `config.tsx` 的变更）时，严格剔除 `keygen.sh` 激活、后台授权校验与品牌付费锁定，保持 `myflvx` 免费品牌设置。
2. **保留 `myflvx` 增强版功能与 `2.2.0-alpha4` UI**：不破坏 `enhanced_*.go`（代理节点、订阅、生成订阅、订阅下载、隧道中转、Agent 执行 `mihomo_script` 部署）以及前端增强页与拖拽排序。
3. **保留备份三格式兼容**：
   - `go-backend/internal/store/model/backup_alpha4.go` **禁止新增任何字段**（原版 alpha4 使用 `DisallowUnknownFields`）。
   - 增强版完整格式 / 兼容原版 3.x / 兼容原版 alpha4 导出与导入必须全部回归通过。
   - 引入 Relay 认证（`rc8`）后，遵循上游安全边界：**配置级 JSON 导出不得包含私有 relay 凭据**。
4. **保留 `2.2.13` 隧道入口与协议栈策略**（见 `plans/082-tunnel-entry-ip-policy.md`）：
   - 保留 `tunnel.in_ip_mode`、`tunnel.listen_family`、`node.capabilities`、`ipv6Only` 监听能力上报与单栈严格准入、冲突绑定二次确认（`clearConflictingForwardBindIps`）及全链路防 IPv4 泄露。
   - 保留 `go-gost/x/socket/websocket_reporter.go` 中 `/system-info?...&caps=ipv6only` 的能力上报与 `go-gost/x/socket/mihomo_script.go`。
5. **遵循 `AGENTS.md` 规范**：
   - 不手改 `install.sh` / `panel_install.sh`（CI 发布时覆写）；
   - 不在 handler 中直调 `repo.DB()`；
   - 不使用 `type:jsonb` / `type:serial`（兼容 SQLite）；
   - 新 GORM 模型必须实现 `TableName()`；
   - **禁止擅自修改版本号、打 Git Tag、触发 Release 或操作生产环境**（需用户另行明确授权）。

---

## 三、分阶段实施路线（建议按 A → B → C 独立提交与验收，D 按需）

> 每完成一个阶段，都应独立跑通该阶段验收测试并提交清晰的 Git commit；**前一阶段未通过验收时，禁止进入下一阶段**。

---

### 阶段 A：P0 基础安全加固 + 运行时/依赖升级 + 低冲突修复（建议优先执行）

**目标**：以最小冲突面迅速堵住公开 CVE、修复 Agent 升级安全校验与监控/用户名 Bug。

#### A1. 缓解 `CVE-2026-98432`（默认关闭 Go MPTCP 监听）
- **改动文件**：
  - `go-gost/go.mod`：增加 `godebug multipathtcp=0`
  - `go-backend/go.mod`：增加 `godebug multipathtcp=0`
  - （可选双保险）`go-gost/main.go`：参考官方 `go-gost/gost` `ce088c1`，仅在 `GODEBUG` 未显式含 `multipathtcp` 时追加 `multipathtcp=0`（注意 `go.mod` 的 `godebug` 指令在 Go 1.23+ 为编译期默认，不依赖 `init()` 顺序，比运行时 `os.Setenv` 更早生效；两者结合或仅用 `go.mod` 均可，推荐优先 `go.mod` 指令 + 单元测试验证 `net.ListenConfig{}.MultipathTCP()` 默认行为）。
- **验证**：新增/执行单元测试确认默认 `net.ListenConfig` / `debug.ReadBuildInfo` 含 `multipathtcp=0`；用户仍可通过显式环境变量 `GODEBUG=multipathtcp=1` 覆盖。

#### A2. 移植上游 `3.0.1-rc9`（`743bf6f`, PR #570）：Agent 升级 Fail-Closed 校验 + OpenRC 支持
- **参考提交**：`git show 743bf6f`
- **主要文件**：
  - 新增：`go-gost/x/socket/agent_restart.go`, `agent_restart_linux.go`, `agent_restart_other.go`, `agent_restart_test.go`, `agent_restart_linux_test.go`, `upgrade_test.go`
  - 修改：`go-gost/x/socket/websocket_reporter.go`, `websocket_reporter_test.go`
- **注意事项**：
  - `websocket_reporter.go` 已被 `myflvx` 改过（含 `mihomo_script` 命令分发和 `2.2.13` 的 `&caps=ipv6only` 上报），**严禁整文件覆盖**，需逐块合并。
  - 核对 Agent 升级 URL 校验逻辑是否仍指向 `mozziexwz/myflvx` 仓库而非上游 `Sagit-chu/flvx`。
  - 重点核实：缺 checksum URL、非 200、读取失败、格式错误、SHA256 不匹配全部返回失败且不替换二进制；OpenRC 脱离原进程组并保留原子回滚。

#### A3. 定点修复 `go-gost/x` 的 `Gost-Target` 策略同步（官方 `dd65d46`）
- **改动文件**：`go-gost/x/handler/http/handler.go`（约 L214-L223）
- **改动点**：在解析 `Gost-Target` / `X-Gost-Target` 更新 `req.Host = h` 时，同步更新 `if req.URL != nil { req.URL.Host = h }`，并补充最小回归单元测试。

#### A4. Go / Node.js 运行时与第三方依赖安全升级
1. **Go 运行时 `1.26.10` → `1.26.12`**（不要跨大版本到 `1.27.x`）：
   - 修改 `go-backend/go.mod`、`go-gost/go.mod`、`go-gost/x/go.mod` 的 `go 1.26.12`；
   - 修改 `go-backend/Dockerfile`：`FROM golang:1.26.12-bookworm AS builder`；
   - 检查 `.github/workflows/*.yml`（当前均通过 `go-version-file` 读取 `go.mod`，确认无硬编码 `1.26.10`）。
2. **Go 第三方模块升级**（升级后必须 `go mod tidy` 并验证无编译/行为破坏）：
   - `go-backend`:
     - `golang.org/x/crypto`: `v0.42.0` → **`v0.62.0`**（或至少 `v0.56.0+`，修复多项 `x/crypto/ssh` CVE；注意 `internal/runtime/nftables/runner.go` 实际使用了 `x/crypto/ssh`）。
     - `github.com/MMWOrg/mmwX-plugins/proxyparser`: `v0.4.6` → **`v0.5.7`**（修复 `mierus://` 多端口、SS 传输参数、Trojan gRPC 明文、HTTPUpgrade/SplitHTTP 等；升级后务必检查 API 签名兼容性并运行所有 `enhanced_*` 与订阅解析测试）。
   - `go-gost` 与 `go-gost/x`（**两处 `go.mod` 必须保持同步**）：
     - `golang.org/x/crypto`: `v0.50.0` → **`v0.62.0`**
     - `golang.org/x/net`: `v0.53.0` → **`v0.65.0`**（或至少 `v0.64.0+`）
     - `github.com/quic-go/quic-go`: `v0.59.0` → **`v0.59.1`**（优先最小补丁版修 `CVE-2026-40898`，避免直接跳 `v0.66.0` 与旧 `go-gost/x` / `webtransport-go v0.10.0` 出现 API 不兼容）
     - `google.golang.org/grpc`: `v1.80.0` → **`v1.83.2+`**（或 `v1.86.0`，需确认与现有 `*.pb.go` 兼容；记住 **禁止手改 `*.pb.go`**）
     - `github.com/pion/dtls/v3`: `v3.0.11` → **`v3.1.13`**（修复 2026-12-09 公布的 4 个 DTLS 漏洞；若与 `x/listener/dtls` 有签名变动则回查 `v3.1.x` 兼容版本）
3. **Node.js 与前端依赖**：
   - `.node-version` 与 `vite-frontend/Dockerfile`：`22.23.4` → **`22.24.0`**。
   - 前端依赖（`vite-frontend/package.json` & `package-lock.json`）：
     - 重点修复生产依赖中 `react-router` / `react-router-dom`（当前 `6.30.3`；检查 `6.x` 是否有修复补丁版本，避免无规划跨大版本到 v7 破坏路由 API，若 v6 无修复版需评估升级范围并单独说明）；
     - 复核 `overrides`（如 `fast-uri`、`serialize-javascript`、`postcss`、`tar`），在**不引入 `@heroui/*`、不破坏 React 18 与 `rolldown-vite` 构建**前提下执行最小化安全更新；
     - 跑 `npm audit --omit=dev` 与 `npm run build` 留存前后对比记录。

#### A5. 移植上游低冲突功能 Bug 修复（`rc10` + `rc13` 修复部分）
1. **`3.0.1-rc10`（`a784350`, PR #571）**：
   - 文件：`vite-frontend/src/pages/monitor.tsx`、`vite-frontend/src/pages/node/monitor-view.tsx`。
   - 核对本地 `alpha4` 监控页结构，移植请求序号防乱序覆盖、组件卸载忽略响应、以及与 WebSocket 实时状态合并的逻辑。
2. **`3.0.1-rc13`（`577c189`, PR #576）中的纯 Bug 修复部分**（先不强绑用户/限速排序 UI）：
   - 修复改名后现有转发规则、所属用户筛选仍显示旧用户名（#574，按不可变 `user_id` 关联当前用户名）；
   - 修复超过 10 个用户时新建后列表截断；
   - 对比 `go-backend/internal/store/repo/repository_backup_postgres.go`（上游事务内表锁 + 序列推进）与本地 `repository.go` 现有 `setval` 逻辑，吸收更健壮的并发事务锁保护（同时保留 `myflvx` 新增的增强版表序列推进！）。

---

### 阶段 B：P0 安全核心 — Relay 隧道逐跳认证与缺链 Fail-Closed（独立批次）

**打包同步上游**：
- `3.0.1-rc8`（`fadc2b6`, PR #569）：Relay 逐跳认证 + `chain.strict` 缺链拒绝直连 + 拓扑串行化 + 失败清理
- `3.0.1-rc12`（`3209ff8`, PR #573）：SQLite 旧库幂等补 `tunnel.relay_auth_mode` 列
- `3.0.1-rc15`（`8339f52`, PR #579）：PostgreSQL relay 链角色文本编码修复

**必须重点关注的高冲突文件清单**：
- `go-backend/internal/store/model/model.go`（+ 新增 `relay_auth.go`, `tunnel_runtime_cleanup.go`）
- `go-backend/internal/store/repo/repository.go`, `repository_mutations.go`, `repository_federation.go`, `repository_flow.go`（+ 新增 `repository_relay_auth.go`, `repository_tunnel_cleanup.go`）
- `go-backend/internal/http/handler/control_plane.go`, `mutations.go`, `federation.go`, `handler.go`, `jobs.go`, `upgrade.go`, `tunnel_delete_resolution.go`, `peer_share_runtime_lifecycle.go`（+ 新增 `relay_auth.go`, `tunnel_lifecycle.go`, `tunnel_runtime_cleanup.go`）
- `go-backend/internal/http/client/federation.go`
- `go-backend/internal/relaysecurity/auth.go`（新增）
- `go-gost/x/chain/router.go`, `go-gost/x/config/parsing/service/parse.go`（+ 5 个 `go-gost/x/chain/*_test.go`）
- `vite-frontend/src/pages/tunnel.tsx`（仅移植与 relay pending / auth 提示相关部分，保持 `2.2.13` 隧道表单和 `alpha4` UI 样式）

**阶段 B 必查 5 大风险点**：
1. **存量平滑迁移**：老 SQLite（含 `schema_version=6`）与老 PostgreSQL 启动时必须幂等补列，存量 relay 隧道保持 `legacy`（绝不能自动改成 `required` 导致旧节点立刻断流），新建/转 relay 隧道默认 `required`。
2. **与 `2.2.13` 隧道策略兼容**：`tunnelCreate` / `tunnelUpdate` 中 `inIpMode` / `listenFamily` / `Capabilities` / `clearConflictingForwardBindIps` 校验不得被上游旧版 `mutations.go` 冲掉。
3. **与增强版中转（`enhanced_relay.go`）兼容**：确认在增强版节点管理里选用新 `required` 认证模式的 relay 隧道创建/刷新/删除中转转发全链路正常。
4. **与备份三格式兼容**：
   - `Alpha4BackupData` 不增加字段；
   - 确认配置级备份导出不包含私有 relay 凭据，且导入旧版（alpha4 / 3.0.1-rc7）备份时 `relay_auth_mode` 安全落默认值 `legacy`；
   - 补齐 `repository_backup_test.go` 回归用例。
5. **运维升级边界（写入发布说明提醒用户）**：
   - 升级前务必完成一致性数据库备份（SQLite WAL 不可仅拷贝单文件）；
   - 面板与节点 Agent 必须配套升级才能识别 `chain.strict`；
   - 升级后不可直接回滚旧面板（旧面板会重新下发无认证监听）。

---

### 阶段 C：P1 精细融合 — `3.0.1-rc17`（#586 显式监听 IP `bindIp`）与 `2.2.13` 策略融合

**参考提交**：`git show 8aad087`（`3.0.1-rc17`）

**融合设计原则（切勿覆盖 `2.2.13`）**：
1. **字段语义清晰拆分**：
   - `inIp`：转发对外展示的入口地址（继续严格遵守 `2.2.13` 的 `inIpMode` + `listenFamily` 策略，绝不泄露被禁协议族）。
   - `bindIp`（新增返回字段）：数据库 `forward_port.in_ip` 保存的实际显式监听绑定 IP（未指定时为空字符串 `""`）。
2. **后端控制面与回滚保护**：
   - `go-backend/internal/http/handler/control_plane.go`：当 `savedForwardBindIP(ports) != ""`（即配置了显式 `bindIp`）时，**即便 `tunnel.ListenFamily == "auto"`，也必须禁用 `allowBestEffort` / `allowFallbackAdd`**，防止 `UpdateService` 失败恢复旧服务后被 `AddService` 掩盖成假成功。
   - `go-backend/internal/store/repo/repository_mutations.go`：吸收 `WithForwardPorts` 同事务提交和 `RollbackForwardFields` 返回 `error`，显式绑定下发失败时完整回滚规则与端口记录。
   - `go-backend/internal/http/handler/nftables_runtime.go`：核对与 `2.2.13` 的 `meta nfproto ipv4/ipv6` 规则无冲突。
3. **后端多入口校验融合**：
   - 保留 `2.2.13` 的 `clearConflictingForwardBindIps` 二次确认交互（单入口扩多入口时提示并经确认清空绑定），同时吸收 `rc17` 对 `forwardBindIP` 的校验保护，避免双套校验口径打架。
4. **前端 `forward.tsx` & `api/types.ts`**：
   - `ForwardApiItem` / `Forward` 增加 `bindIp`；
   - 打开编辑弹窗时 `form.inIp` 初始化为 `forward.bindIp`（而非 `forward.inIp`）；
   - 若已保存的 `bindIp` 不再位于节点当前下拉选项中，将其置顶保留在下拉列表中以免被静默清空；
   - 下拉选项仍严格遵守 `2.2.13` 的 `listenFamily` 协议族过滤。

---

### 阶段 D：按需可选项（默认暂缓，实施前先向用户确认）

| 上游版本 / PR | 内容 | 是否建议引入与注意点 |
|---|---|---|
| `3.0.1-rc11` (`7e81e1c`, #572) | 面板网页自升级持久化任务与独立 helper | **若常用网页一键升级面板则建议引入**；移植时务必确保发布源/镜像/Compose URL 指向 `mozziexwz/myflvx`，并保留 `2.2.7` (`9d613b7`) 的 host-bound 端口升级修复 |
| `3.0.1-rc16` (`f357b30`, #584) | 原子端口预留 + 可选顺序端口分配 | **有高并发建转发或偏好顺序端口需求时引入**；**必须剥离其中的商业授权相关代码** |
| `3.0.1-rc13` (`577c189`, #576) 排序部分 | 用户/限速服务端拖拽排序 UI | 增强版在 `2.2.3` 已为代理/订阅页做了拖拽排序；若希望用户/限速页风格一致可补做，注意适配 `alpha4` 卡片与表格 |
| `3.0.1-rc14` (`b26e9ee`, #577) | 隧道批量下发 SSE/流式进度 + Nginx 配置 | 前后端强耦合（`nginx.conf` + `/api/v1/tunnel/batch-redeploy/stream`），纯体验项，低优先级 |

---

## 四、统一验收标准与测试命令

每个阶段完成后，必须执行与该阶段改动匹配的验证，**并在汇报中严格区分「已执行通过」与「受环境限制未执行」**：

### 1. 后端验证（`go-backend/`）
```powershell
cd i:\AI\project\flvx增强版\go-backend
go vet ./...
go test ./...
go test -race ./internal/http/handler/... ./internal/store/repo/... ./tests/contract/...
# 交叉编译检查（匹配发布目标）
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"; go build ./cmd/paneld
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="arm64"; go build ./cmd/paneld
```
- 如有可用 PostgreSQL 测试环境，需额外运行 PostgreSQL 备份序列与 relay 契约测试；如无本地 PostgreSQL，**必须明确标注 PostgreSQL 真实库未在本地验证（需依赖 CI 或隔离环境补验）**。

### 2. 节点端验证（`go-gost/` 与 `go-gost/x/`）
```powershell
cd i:\AI\project\flvx增强版\go-gost\x
go test ./chain/... ./socket/... ./listener/tcp/... ./listener/udp/... ./handler/http/...
cd i:\AI\project\flvx增强版\go-gost
go vet ./...
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"; go build -o NUL .
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="arm64"; go build -o NUL .
```
- 阶段 A 必须实测编译产物 `go version -m` 包含 `godebug multipathtcp=0` 且 `go1.26.12`。
- 阶段 B 必须跑通 `go-gost/x/chain` 新增的 `required_relay_*` 全部测试。

### 3. 前端验证（`vite-frontend/`）
```powershell
cd i:\AI\project\flvx增强版\vite-frontend
cmd /c "npm run build"
cmd /c "npm audit --omit=dev"
```
- 注意：项目未配置 Jest/Vitest，**不得凭 `npm run build` 通过就宣称浏览器交互已验收**；涉及 UI 逻辑（`monitor.tsx`、`forward.tsx`、`tunnel.tsx`）时，汇报须注明是否完成真实浏览器手测。

### 4. Git 同步检查（推送前必做）
- 检查 `git status`、`git diff`、`git diff --cached`，确保无构建产物（如 `paneld`、`gost` 二进制）、日志、数据库或临时文件混入。
- `.github/workflows/docker-build.yml` 仅在推送 Tag 时触发发版镜像，`deploy-docs.yml` 仅监听 `doc/**` / `mkdocs.yml`，推送普通 commit 到 `main` 只会触发 `ci-build.yml` 与 `udp-destination.yml`（安全）。
- **不得擅自打 Tag 发布新版本**（如 `2.2.14`），须由用户明确确认并完成线上/测试环境验证后再发布。

---

## 五、执行任务清单（完成后逐项勾选）

### 阶段 A：基础安全加固、运行时/依赖升级与低冲突修复
- [x] **A1**：`go-gost` 与 `go-backend` 默认禁用 MPTCP（`godebug multipathtcp=0`，缓解 `CVE-2026-98432`）并补充测试验证
- [x] **A2**：移植 `Sagit-chu/flvx` `3.0.1-rc9`（#570 Agent 校验 Fail-Closed + OpenRC helper/回滚），保留 `mihomo_script` 与 `caps=ipv6only`
- [x] **A3**：定点修复 `go-gost/x/handler/http/handler.go` `Gost-Target` / `X-Gost-Target` 同步 `req.URL.Host`（`dd65d46`）并补单测
- [x] **A4-1**：升级 Go 运行时 `1.26.10` → `1.26.12`（三份 `go.mod` + `go-backend/Dockerfile`）
- [x] **A4-2**：升级 Go 安全与核心依赖（`x/crypto`、`x/net`、`quic-go v0.59.1`、`grpc`、`pion/dtls v3.1.13`、`proxyparser v0.5.7`）并跑全量单测
- [x] **A4-3**：升级 Node.js `22.23.4` → `22.24.0`（`.node-version` + `vite-frontend/Dockerfile`）并处理前端生产依赖漏洞
- [x] **A5-1**：移植 `3.0.1-rc10`（#571 监控页实时状态统一与防过期请求覆盖）
- [x] **A5-2**：移植 `3.0.1-rc13`（#576）中的改名后转发用户名同步（#574）、超 10 用户截断修复及 PG 备份序列事务锁改进
- [x] **A 验收**：通过 Go 后端/Agent 全量测试、race 检查、Linux 交叉编译与前端生产构建，提交并推送阶段 A

### 阶段 B：Relay 逐跳认证与缺链 Fail-Closed（`rc8` + `rc12` + `rc15`）
- [x] **B1**：合并 `3.0.1-rc8`（#569）后端、模型与 `go-gost/x/chain` 的 relay 认证与 `chain.strict` 逻辑
- [x] **B2**：合并 `3.0.1-rc12`（#573 SQLite 旧库 `relay_auth_mode` 幂等迁移）与 `3.0.1-rc15`（#579 PG 链角色文本编码）
- [x] **B3**：适配 `myflvx` 增强版中转（`enhanced_relay.go`）、`2.2.13` 隧道策略与三格式备份兼容性（不修改 `backup_alpha4.go`、不导出私有凭据）
- [x] **B4**：同步 `tunnel.tsx` 必要的 relay pending/认证状态提示，保持 `alpha4` UI 风格
- [x] **B 验收**：通过 SQLite 旧库迁移、relay 认证契约、备份兼容回归与 `go-gost/x/chain` 测试，提交并推送阶段 B

### 阶段 C：融合 `3.0.1-rc17`（#586 显式监听 IP `bindIp`）
- [x] **C1**：后端区分转发返回字段 `inIp`（对外展示入口）与 `bindIp`（实际绑定 IP），与 `2.2.13` 协议栈策略完整兼容
- [x] **C2**：`control_plane.go` 对显式 `bindIp` 禁止 `allowBestEffort` / `allowFallbackAdd`，结合 `WithForwardPorts` / `RollbackForwardFields` 保证失败回滚
- [x] **C3**：前端 `forward.tsx` 编辑回填 `bindIp` 并保留失效绑定可见性，同时保留 `2.2.13` 协议族下拉过滤与扩展确认弹窗
- [x] **C 验收**：合并/补全 `forward_bind_contract_test.go` 与 `tunnel_in_ip_policy_contract_test.go` 双重回归测试通过，提交并推送阶段 C

### 阶段 D：按需可选（需先确认是否实施）
- [ ] **D1（可选）**：评估并移植 `3.0.1-rc11`（#572 面板自升级持久化任务，仓库指向 `mozziexwz/myflvx`）
- [ ] **D2（可选）**：评估并移植 `3.0.1-rc16`（#584 原子端口预留与顺序分配，剔除商业授权逻辑）
- [ ] **D3（可选）**：评估是否引入 `3.0.1-rc14`（#577 批量下发流式进度）与 `3.0.1-rc13` 用户/限速排序 UI

## 六、执行记录

### 阶段 A（2026-12-16）

- Go 1.26.12 三模块全量测试及 vet 通过。后端 handler、repo、contract 的 race 通过。Linux amd64/arm64 共四个构建产物实测 DefaultGODEBUG=multipathtcp=0。原有转发重试契约将上线重部署误计入更新操作，现单独等待模拟节点注册后测试，保持原断言，连续 15 次通过。
- QEMU 隔离 Linux 中执行 socket 测试，含 OpenRC 脱离进程组、启动失败和回滚。使用模拟服务管理器，未操作真实节点。校验使用独立暂存文件，校验源仍由面板下发。临时 PostgreSQL 16 通过改名、备份并发/回滚和增强表序列测试。
- Node 22.24.0 构建通过。Router 6.30.6 仍有告警，现有 BrowserRouter、Routes 和导航 API 可直接使用 7.18.7。生产审计 5 → 0，全量剩 PWA/Workbox 构建链 4 项中危。仓库忽略 package-lock.json，未强制跟踪本地锁文件。浏览器用本地模拟 HTTP/WS 验证登录跳转、请求中在线事件优先、后续离线快照纠偏，以及第 13 名用户新增后列表完整。

### 阶段 B（2026-12-16）

- 移植 rc8、rc12、rc15，保留单栈准入、入口变更冲突确认、部分失败反馈和增强版中转。上游旧库用例覆盖 schema_version 0、6、7，旧自定义入口按 2.2.13 规则同时迁移。认证策略由面板决定，旧 Relay 保留 legacy，新建和直连转 Relay 采用 required。
- SQLite、独立 PostgreSQL 16 旧库重复启动、认证与备份测试通过。增强中转在直连和认证隧道下均验证创建、更新、删除。三格式旧隧道往返通过。增强版及原版 3.x 配置保留 required 标记但不带私有凭据，无法单靠 JSON 恢复认证隧道。alpha4 不支持此标记，禁止将认证隧道静默导出为未认证隧道。
- 隔离 Linux 运行 chain 全套用例，含认证、缺链拒绝、缺跳恢复、TCP/TLS/KCP 传输。浏览器使用模拟接口确认认证/兼容模式和入口标识同时显示。升级与回退边界见 README。CI 仅扩充测试范围，触发条件不变。

### 阶段 C（2026-12-16）

- 融合 rc17 的监听绑定和事务回滚，沿用 2.2.13 入口解析及多入口扩展确认，不引入 rc16 的端口分配改动。转发列表以 inIp 展示入口，bindIp 返回符合协议族的单入口显式绑定。编辑时请求省略 inIp 保留原值，传空字符串明确清除。
- 首轮回归发现旧库残留的异族绑定可通过新字段泄露。现按 listenFamily 过滤返回值，不改写存量数据。同族离线地址可回填，切换到不兼容隧道须明确重选。显式绑定或清空原绑定下发失败时禁止用 AddService 掩盖错误，恢复规则和端口并报告恢复失败。nftables 拒绝不支持的显式绑定。
- 三个 Go 模块 vet 和全量测试、后端三组 race、隔离 PostgreSQL 16 契约、Linux amd64/arm64 四个构建、前端生产构建与生产依赖审计均通过。浏览器用模拟 API 验证域名展示、旧绑定置顶、单栈过滤、切换冲突拦截及重选默认入口。CI 补充监听契约及 nftables 用例，触发条件不变。
- 阶段 A、B 的 GitHub Actions 构建和 UDP 回归均通过。未操作生产库、部署、打标签或发版。上线前仍须按 README 在隔离环境联调配套面板和节点，验证一致性数据库备份可恢复。

### CI 重连契约复核（2026-12-16）

- 阶段 C 首轮远端 PostgreSQL 契约在模拟出口重连后等待认证配置超时，原用例在隔离 PostgreSQL 连跑 15 次未复现。WebSocket 握手早于服务端登记会话，原测试未等旧连接下线和新连接上线，且只看批量请求外层状态。
- [x] 等待服务端离线和在线状态切换，仅采集替代会话的认证配置，并同时检查批量成功与失败计数。保留密码一致性断言及原超时。后端契约、隔离 PostgreSQL 全套契约、双库重连各 15 次、SQLite 专项 race 3 次均通过。
