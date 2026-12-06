# 080 Nexon `fake-ip-filter` 补充与「海外 DNS」策略组可见可选整改

## 一、背景与根因

### 1. Nexon / MapleStory 配合 MSBOOST 闪退

本项目内置 Mihomo 订阅模板（`go-backend/internal/proxykit/templates.go` 中的 `baseDNSSettings`）默认启用 `enhanced-mode: fake-ip`（`198.18.0.1/16`）与 `profile.store-fake-ip: true`，但 `fake-ip-filter` 未包含 Nexon / MapleStory 域名。

当 Clash（Mihomo）处于 TUN 或接管 DNS 状态并与 MSBOOST 启动器同时运行时：

1. Nexon 登录器、MapleStory / MapleStory Classic World 与反作弊进程（NGS / BlackCipher）解析 Nexon 域名得到 Clash 返回的 `198.18.x.x` 假 IP。
2. MSBOOST 启动器在驱动层按进程拦截这些连接，并将目标地址 `198.18.x.x` 转发至远端 MSBOOST 节点；远端节点无法路由本地假 IP，导致 NGS 校验/游戏连接瞬间失败并闪退。
3. 即使不配合 MSBOOST 直接走 Clash，把 Nexon / MapleStory 域名加入 `fake-ip-filter` 返回真实 IP 也能避免反作弊对 Fake-IP 的兼容性问题；模板已启用 `sniffer`（`force-dns-mapping: true`、`parse-pure-ip: true`、`override-destination: false`）与海外 DoH（`#海外 DNS`），不破坏正常代理分流。

> 共存提示：参考 `mozziexwz/node` 仓库 `apps/web/public/guides/launcher.html`，MSBOOST 与 Clash **系统代理模式**可直接共存；开启 Clash **TUN 模式**时仍可能二次代理 MSBOOST 自身/游戏流量，加速时仍建议关闭 TUN 或在客户端排除 MSBOOST 进程与节点地址。

### 2. 「海外 DNS」隐藏且不可手选导致的跨区 DNS 隐患

当前 `overseasDNSGroup()` 定义为 `type: fallback`、`lazy: true`、`hidden: true`（在客户端隐藏且无法手动指定节点），默认永远优先选择节点列表里**排在最前面的可用真实代理**（例如节点顺序为 `[香港, 美西]` 时默认走香港）。

当 `🤖 AI 服务` 选美西而 `海外 DNS` 默认走香港时：

- **常规 Fake-IP 主路径（`A`/`AAAA` 命中显式域名规则）**：Mihomo 直接返回 `198.18.x.x` 并把域名交给美西节点远端解析，**通常不会经过香港**。
- **但以下 3 类请求仍会实际触发 `海外 DNS`（从香港出去）**：
  1. **非 `A`/`AAAA` DNS 查询**（如浏览器/Electron 的 `HTTPS` Type 65 / `SVCB` / `TXT`），Fake-IP 不接管，会直接向 `1.1.1.1#海外 DNS` 和 `8.8.8.8#海外 DNS` 并发查询；其中 **`8.8.8.8` 默认透传 EDNS Client Subnet（ECS）**，会把香港节点的 `/24` 网段带给支持 ECS 的权威 DNS。
  2. **落到底部 `GEOIP,cn` 的未分类第三方/风控/CDN 子域**：`GEOIP,cn` 未带 `no-resolve`，触发真实 DNS 查询时会经香港走 `1.1.1.1` / `8.8.8.8`。
  3. **DNS 泄露检测网站以及所有命中 `fake-ip-filter` 的域名（包含本次新增的 16 个 Nexon/MapleStory 域名）**：都会强制走 `海外 DNS` 解析真实 IP；隐藏且默认走香港会导致测出香港 DNS，且美服 GMS 域名也可能经香港 `8.8.8.8` ECS 拿到偏亚太的 CDN 边缘 IP。

因此应当**取消 `海外 DNS` 的隐藏并改为可手选（`type: select`、`hidden: false`）**，同时保持**仅含真实代理节点、禁选 `DIRECT`、无真实代理节点兜底 `REJECT`**的安全边界（与 `🤖 AI 服务` 同级策略）。

---

## 二、待确认的 Nexon / MapleStory 域名清单（仅 Nexon / MapleStory，共 16 项）

完全对齐 `https://github.com/mozziexwz/node` 中 `installers/node/msboost.sh`（L904–L921，快照 `2026-10-17`）的 Nexon / MapleStory 白名单段，按 Mihomo `fake-ip-filter` 语法统一写为 `+.domain`（同时匹配根域与所有子域）：

| 序号 | `fake-ip-filter` 条目 | 覆盖范围与用途 |
|---:|---|---|
| 1 | `+.nexon.com` | Nexon 全局主域（GMS / Classic World / Worlds / Launcher / 登录 / NGS） |
| 2 | `+.nexon.net` | Nexon 北美与国际服主域（GMS / Launcher / 补丁 / 反作弊） |
| 3 | `+.nexon.io` | Nexon API 与平台服务 |
| 4 | `+.nexon.co.jp` | JMS 日服 |
| 5 | `+.nexon.co.kr` | KMS 韩服 |
| 6 | `+.nexoncdn.co.kr` | Nexon CDN（客户端更新 / 静态资源） |
| 7 | `+.nexongames.co.kr` | Nexon Games 官方域 |
| 8 | `+.nexonstatic.com` | Nexon 静态资源与 CDN（含 Classic World `g.nexonstatic.com/mscw/`） |
| 9 | `+.maplestory.com` | MapleStory 官方域 |
| 10 | `+.maplesea.com` | MapleSEA 东南亚服 |
| 11 | `+.asiasoftsea.com` | 东南亚服运营商 Asiasoft |
| 12 | `+.playpark.com` | 东南亚服运营商 PlayPark |
| 13 | `+.playpark.net` | 东南亚服运营商 PlayPark |
| 14 | `+.beanfun.com` | TMS 台服 Beanfun 平台 |
| 15 | `+.gamania.com` | TMS 台服游戏橘子 |
| 16 | `+.sdo.com` | CMS 国服盛趣 |

> 明确排除：`msboost.sh` 中的 GTop100 私服列表、reCAPTCHA（`recaptcha.net` / `www.gstatic.com`）、Steam 与 Discord 域名本次均**不加入**；本次也不修改 `rules` 与 `nameserver-policy`（海外 Nexon 域名仍走 `#海外 DNS`，`sdo.com` 仍经 `geosite:cn` 走国内 DoH）。

---

## 三、代码整改方案

### 1. `go-backend/internal/proxykit/templates.go`

- **DNS 模板更新**：
  - 将当前 `2.2.8` / `2.2.9` 的 `baseDNSSettings` 原样保留为 `legacyDNSSettingsV2`。
  - 在新的 `baseDNSSettings` 的 `dns.fake-ip-filter` 中追加上述 16 个 Nexon / MapleStory 域名；`DefaultBaseConfig` 自动对 `minimal`、`standard`、`global` 三个内置模板生效。
  - 在 `usesDefaultBaseConfig` 中补充识别 `baseGeneralSettings + legacyDNSSettingsV2`，确保旧版点过“填入默认配置”保存下来的默认 `BaseConfig` 在渲染和编辑器读取时自动升级到新默认配置，用户自定义的 `BaseConfig` 原样保留。
- **「海外 DNS」策略组改造**：
  - 将原 `overseasDNSGroup()` 保留为 `legacyOverseasDNSGroupV1()`（`type: fallback`、`lazy: true`、`hidden: true`、`includeAllNodes: true`）。
  - 新 `overseasDNSGroup()` 改为 `selectGroup(groupOverseasDNS, nil, true)`（`type: select`、`hidden: false`、`includeAllNodes: true`），与 `🤖 AI 服务` 保持一致：
    - 在客户端可见且支持手动选择指定节点（例如手动固定到美西），并受 `profile.store-selected: true` 持久化；
    - 仍然只纳入真实代理节点（排除 `direct`/`dns` 等非真实代理），不含 `DIRECT` 或 `🚀 节点选择`，无真实代理节点时兜底 `REJECT`。
- **旧订阅迁移（`UpgradeLegacyTemplateConfig`）**：
  - 版本门槛由 `4` 提升至 `5`（`if version >= 5 { return }`）。
  - `version < 5` 时：
    - 命中 `usesDefaultBaseConfig(cfg.BaseConfig)` 则将 `cfg.BaseConfig` 归一为 `""`；
    - 遍历 `cfg.Groups`，若存在完全匹配 `legacyOverseasDNSGroupV1()` 的旧内置 `海外 DNS` 组，将其就地升级为新版可见 `select` 组（用户自定义的同名组不改动）。
  - 仅在 `version < 4` 时执行 `upgradeLegacyStandard` 与缺失 `海外 DNS` 组时的补齐逻辑，避免误改 `version == 4` 用户显式保存的旧规则或自定义 AI 代理组。

### 2. `go-backend/internal/proxykit/clash_dns.go`

- `isBuiltinOverseasDNSGroup(group ProxyGroupSpec)` 同时识别新版 `overseasDNSGroup()` 与 `legacyOverseasDNSGroupV1()`：
  - 保证 `Render` 渲染历史配置时能把旧内置隐藏组平滑替换为新版可见 `select` 组，并继续对其强制限制为仅真实代理节点 / `REJECT` 兜底；
  - 保持同名冲突保护：若用户自定义了同名 `海外 DNS` 组（含显式 `Proxies` 或 `Filter` 等），仍原样保留用户组并将内置组重命名为 `海外 DNS (内置)`。

### 3. `go-backend/internal/http/handler/enhanced_subscription.go`

- 将 `currentTemplateRulesVersion` 从 `4` 升级为 `5`。
- 前端 [sub-generator.tsx](file:///i:/AI/project/flvx增强版/vite-frontend/src/pages/sub-generator.tsx) 动态读取后端 `/api/v1/subscription/templates` 返回的 `defaultBaseConfig` 与 `templates`，无需修改前端代码。

### 4. 回归测试与验证

- `go-backend/internal/proxykit/clash_dns_test.go`：
  - 断言三个内置模板导出的 `dns.fake-ip-filter` 包含全部 16 个 Nexon / MapleStory 域名；
  - 断言 `海外 DNS` 组为 `type: select`、`hidden: false`、`lazy: false`、仅含真实代理节点、无真实代理节点时为 `REJECT`、同名冲突保护正常；
  - 断言 `legacyDNSSettingsV2` 与 `legacyOverseasDNSGroupV1` 在 `version == 4` 下平滑升级，自定义 `BaseConfig` 与 `version == 4` 显式保存的规则/自定义组不受影响。
- `go-backend/tests/contract/myflvx_enhanced_contract_test.go`：
  - 校验生成订阅下载结果包含 16 个 Nexon / MapleStory `fake-ip-filter` 条目与可见可选的 `海外 DNS` 组；
  - 校验 `version == 4` 旧订阅自动迁移，且原有 `version == 4` 显式保存旧规则/旧 AI 组不被改写的契约持续通过。
- 执行 `go test ./internal/proxykit/...`、`go test ./tests/contract -run TestMyflvx` 与 `go vet ./...`（若本机存在 `mihomo` 则实际加载导出配置校验）。

---

## 四、任务清单

- [x] 确认 16 个 Nexon / MapleStory 域名清单与「海外 DNS」改为 `select` + 取消隐藏的方案。
- [x] 更新 `go-backend/internal/proxykit/templates.go` 与 `go-backend/internal/proxykit/clash_dns.go`。
- [x] 更新 `go-backend/internal/http/handler/enhanced_subscription.go` 的模板版本号。
- [x] 更新并运行 `clash_dns_test.go` 与 `myflvx_enhanced_contract_test.go` 及 `go vet ./...`。
- [x] 使用本机 Mihomo v1.19.33 校验导出配置并推送标签 `2.2.11` 触发镜像构建与 Release 发布。

## 五、验证结果

- `go test -v ./internal/proxykit/...`、`go test -v ./tests/contract -run TestMyflvx`、`go vet ./...` 与 `git diff --check` 全部通过。
- 全量契约测试中 `TestTunnelUpdateRecoversFromAddressInUseContract` 出现已知 Windows 间歇波动，单独复跑通过。
- 使用本机 `Mihomo Meta v1.19.33` 对 `minimal`、`standard`、`global`、`standard-ipv4only`、`standard-noreal`、`standard-collision` 共 6 份实际导出配置执行 `-t` 校验，全部加载通过；`standard.yaml` 导出确认包含 16 个 Nexon / MapleStory `fake-ip-filter` 条目，且「海外 DNS」以可见 `select` 策略组输出（仅含真实代理节点）。
- 升级后从 `main` 提交打标签 `2.2.11` 推送，由 `.github/workflows/docker-build.yml` 自动构建多架构镜像并生成 Release。
- 用户侧生效提示：更新面板并刷新 Clash 订阅后，建议重启 Clash（或清理旧 Fake-IP `cache.db`）、执行 `ipconfig /flushdns`，并在 Clash 面板中将「海外 DNS」手动选定到目标节点（如美西）。
