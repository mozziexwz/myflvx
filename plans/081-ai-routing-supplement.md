# 081 「常用分流」补充 OpenAI / Google AI / Antigravity 精准 AI 分流规则

## 一、背景与目标

当前内置 Mihomo 订阅模板「常用分流」（`go-backend/internal/proxykit/templates.go`）在顶部显式配置了 17 条 Claude / Claude Code 规则及对应 UDP 防泄露兜底，其余 AI 服务完全依赖下方的 `GEOSITE,category-ai-!cn,🤖 AI 服务`。

对照模板引用的上游 `MetaCubeX/meta-rules-dat`（`geosite:category-ai-!cn`）实际内容与「常用分流」规则结构，存在两类需要精准补漏的场景：

1. **上游 `category-ai-!cn` 存在明确缺口**：
   - `aiplatform.googleapis.com`（Vertex AI / Antigravity GCP 项目绑定）
   - `webchannel-robinfrontend-pa.googleapis.com`（Gemini 移动端实时通道；上游仅含 `+.robinfrontend-pa.googleapis.com`，无法匹配连字符前缀）
   - `optimizationguide-pa.googleapis.com`（Chrome 内置 AI / Gemini 相关后端）
   - `daily-cloudcode-pa.sandbox.googleapis.com`、`autopush-cloudcode-pa.sandbox.googleapis.com`（Antigravity / Cloud Code 灰度与 sandbox 后端）
   - 当用户把 `🔍 Google` 选成香港、把 `🤖 AI 服务` 选成美西/日本时，上述漏掉的域名会落到下方 `GEOSITE,google,🔍 Google` 走香港，直接触发地区不支持或请求异常。
2. **新客户端 `geosite.dat` 更新滞后及广告规则误伤防护**：
   - Antigravity 域名较新，部分旧版/初装客户端内置 `geosite.dat` 尚未收录；
   - `ab.chatgpt.com`（Codex / ChatGPT 客户端 Statsig 开关，被拦会导致约 30 秒卡顿）和 `antigravity-unleash.goog`（Unleash 特性开关）若放在 `GEOSITE,category-ads-all` 之后，存在随上游广告列表更新被误伤的风险。

**目标**：在不搬运整套 `geosite`、不引入宽泛误伤规则、不改动 DNS / `fake-ip-filter` 的前提下，在「常用分流」顶部补充 20 条精准 AI 规则并统一 UDP 防泄露兜底，同时做好 `v0 / v2 / v3 / v4 / v5 -> v6` 的无感兼容升级。

---

## 二、新增规则清单（共 20 条，全部指向 `🤖 AI 服务`）

保持现有 `claudeRulesV2`（16 条）+ `claudeASNRule`（1 条）位置和顺序不变，在其后依次追加以下三组规则：

### 1. OpenAI / ChatGPT / Codex（4 条）

| 规则 | 覆盖范围与作用 |
|---|---|
| `DOMAIN-SUFFIX,openai.com,🤖 AI 服务` | API、Auth（`auth.openai.com` / `auth0.openai.com`）、Platform、Codex 主域 |
| `DOMAIN-SUFFIX,chatgpt.com,🤖 AI 服务` | 网页/客户端、WebSocket（`ws.chatgpt.com`）、Codex 后端（`/backend-api/codex`）及防广告误伤 `ab.chatgpt.com` |
| `DOMAIN-SUFFIX,oaistatic.com,🤖 AI 服务` | OpenAI / ChatGPT 前端静态资源 |
| `DOMAIN-SUFFIX,oaiusercontent.com,🤖 AI 服务` | 用户上传文件、生成产物与代码执行附件 |

### 2. Google AI（Gemini / AI Studio / Vertex AI，7 条）

| 规则 | 覆盖范围与作用 |
|---|---|
| `DOMAIN,aiplatform.googleapis.com,🤖 AI 服务` | 上游缺失：Vertex AI / Antigravity GCP 项目绑定 |
| `DOMAIN,webchannel-robinfrontend-pa.googleapis.com,🤖 AI 服务` | 上游缺失：Gemini iOS/Android 实时通道 |
| `DOMAIN,optimizationguide-pa.googleapis.com,🤖 AI 服务` | 上游缺失：Chrome AI / Gemini 后端 |
| `DOMAIN,ai.google.dev,🤖 AI 服务` | Google AI 开发者入口与文档/API 入口 |
| `DOMAIN-SUFFIX,gemini.google.com,🤖 AI 服务` | Gemini Web 主域 |
| `DOMAIN-SUFFIX,aistudio.google.com,🤖 AI 服务` | Google AI Studio 主域 |
| `DOMAIN-SUFFIX,generativelanguage.googleapis.com,🤖 AI 服务` | Gemini API 核心域 |

### 3. Antigravity / Cloud Code（9 条）

| 规则 | 覆盖范围与作用 |
|---|---|
| `DOMAIN-SUFFIX,antigravity.google,🤖 AI 服务` | Antigravity 官方主域 |
| `DOMAIN-SUFFIX,antigravity-unleash.goog,🤖 AI 服务` | Antigravity Unleash 特性开关域（防广告列表误伤） |
| `DOMAIN,antigravity.googleapis.com,🤖 AI 服务` | Antigravity API 主域 |
| `DOMAIN,antigravity-pa.googleapis.com,🤖 AI 服务` | Antigravity PA 后端域 |
| `DOMAIN,cloudcode-pa.googleapis.com,🤖 AI 服务` | Cloud Code 生产后端 |
| `DOMAIN,daily-cloudcode-pa.googleapis.com,🤖 AI 服务` | Cloud Code Daily 后端 |
| `DOMAIN,daily-cloudcode-pa.sandbox.googleapis.com,🤖 AI 服务` | 上游缺失：Cloud Code Daily Sandbox 后端 |
| `DOMAIN,autopush-cloudcode-pa.sandbox.googleapis.com,🤖 AI 服务` | 上游缺失：Cloud Code Autopush Sandbox 后端 |
| `DOMAIN,cloudaicompanion.googleapis.com,🤖 AI 服务` | Cloud AI Companion 后端 |

### 明确不纳入的红线（禁止添加）

- **不修改 `dns.fake-ip-filter` 与 `dns.nameserver-policy`**：AI 域名依赖 Fake-IP 交给 `🤖 AI 服务` 出口做远端解析；上述域名均不命中国内 DoH。
- **不添加宽泛公共域**：禁止加入 `googleapis.com`、`gstatic.com`、`google.com`、`accounts.google.com`、`oauth2.googleapis.com`、`run.app`、`ai.com` 及 `DOMAIN-KEYWORD` 泛匹配。
- **不添加 OpenAI / Google 的 IP-CIDR 或 IP-ASN**：Cloudflare（`AS13335`）与 Google（`AS15169`）为共享网段，不可效仿 Anthropic `AS399358`。
- **不搬运 `category-ai-!cn` 中的边缘域与第三方遥测域**（如 `sora.com`、`chat.com`、`livekit.cloud`、Sentry/Datadog/Qualtrics 等），继续交由下方 `GEOSITE,category-ai-!cn` 或 `category-ads-all` 处理。

---

## 三、详细改造设计

### 1. `go-backend/internal/proxykit/templates.go`

- **新增规则切片**：
  - 定义 `openAIRules`（4 条）、`googleAIRules`（7 条）、`antigravityRules`（9 条），保持现有 `claudeRulesV2` 与 `claudeASNRule` 不变。
- **泛化 UDP 兜底构造器**：
  - 将 `claudeUDPRejectRule(rules []string) string` 重命名或泛化为 `aiUDPRejectRule(rules []string) string`（实现逻辑不变：去除目标策略位、保留 `no-resolve`，拼接为 `AND,((NETWORK,UDP),(OR,(...))),REJECT`）。
- **保留 v4/v5 默认规则快照**：
  - 新增 `legacyStandardRulesV4() []string`，返回原 `standardRules()`（即仅含 17 条 Claude 规则 + Claude UDP 兜底 + 广告/内网/`category-ai-!cn`/通用规则的精确列表），用于识别 v4 与 v5 未修改的默认订阅。
- **更新新版 `standardRules()`**：
  - `explicitAIRules := slices.Concat(claudeRulesV2, []string{claudeASNRule}, openAIRules, googleAIRules, antigravityRules)`（共 37 条）。
  - 规则顺序：
    1. `explicitAIRules`（37 条，Claude 在前 17 条，紧接着 OpenAI / Google AI / Antigravity 20 条）
    2. `aiUDPRejectRule(explicitAIRules)`（1 条）
    3. `GEOSITE,category-ads-all,🛑 广告拦截`
    4. `privateDirectRules`
    5. `GEOSITE,category-ai-!cn,🤖 AI 服务`
    6. `AND,((NETWORK,UDP),(GEOSITE,category-ai-!cn)),REJECT`
    7. 其余通用规则（YouTube、流媒体、RFC-EMBY、Telegram、GitHub、Google、微软、苹果、`geolocation-!cn`、`cn`、`MATCH`）保持完全不变。
- **更新模板描述文案**：
  - `Templates()` 中 `standard` 模板的 `Description` 更新为：
    `"AI（含 Claude / OpenAI / Google AI / Antigravity）、YouTube、流媒体、RFC-EMBY、Telegram、Google、GitHub、微软、苹果分流，广告拦截"`。
- **升级旧订阅迁移逻辑（`UpgradeLegacyTemplateConfig` & `upgradeLegacyStandard`）**：
  - 将顶部版本号门槛从 `5` 升为 `6`（`if version >= 6 { return }`）。
  - **严格按版本分档触发，避免误改历史显式配置**：
    - `version < 5`：执行 `usesDefaultBaseConfig` 归一与 `isLegacyOverseasDNSGroup` 升级为可见 `select` 组。
    - `version < 6` 且 `cfg.Template == "" || cfg.Template == "standard"`：调用 `cfg.upgradeLegacyStandard(version)`。
    - `upgradeLegacyStandard(version)` 内部：
      - **仅当 `version < 4`** 时，才把旧默认 AI 组 `[🚀 节点选择, ⚡ 自动选择]` 清空为直选真实节点（保留既有契约：v4/v5 用户显式保存的自定义 AI 组不可被改写）。
      - `previousRules` 严格按版本匹配：
        - `case 0`: `legacyStandardRules`
        - `case 2`: `slices.Concat(claudeRulesV2, legacyStandardRules)`
        - `case 3`: `legacyStandardRulesV3`
        - `case 4, 5`: `legacyStandardRulesV4()`
        - `default`: `return`
      - 仅当 `slices.Equal(cfg.Rules, previousRules)` 且（`len(cfg.Groups) == 0 || ai >= 0`）时，将 `cfg.Rules` 替换为新版 `standardRules()`。
      - **仅当 `version < 4`** 时，才执行缺失 `RFC-EMBY` 组的补齐逻辑。
    - **仅当 `version < 4`** 时，才执行缺失 `海外 DNS` 组的补齐逻辑。

### 2. `go-backend/internal/http/handler/enhanced_subscription.go`

- 将 `currentTemplateRulesVersion` 从 `5` 升级为 `6`。

### 3. `vite-frontend/src/pages/sub-generator.tsx`

- 更新 `udpGuardLabel(rule, target)`（约 L145–L163）：
  - 当命中 `AND,((NETWORK,UDP),...)` 且目标为 `REJECT` 时：
    - 若同时包含 Claude 与新增显式 AI 域（例如 `OPENAI.COM` / `CHATGPT.COM` / `ANTIGRAVITY.GOOGLE` / `AIPLATFORM.GOOGLEAPIS.COM`），返回 `"AI 显式域名 UDP 防泄露兜底"`（或 `"显式 AI UDP 防泄露兜底"`）；
    - 若仅包含旧版 `CLAUDE.AI` / `ANTHROPIC.COM`，保持返回 `"Claude UDP 防泄露兜底"`；
    - 若包含 `GEOSITE,CATEGORY-AI-!CN`，保持返回 `"AI UDP 防泄露兜底"`。
- 其余模板与规则均由后端 `/api/v1/subscription/templates` 动态下发，无需修改前端数据结构。

### 4. 测试更新与补充

- **`go-backend/internal/proxykit/clash_dns_test.go`**：
  - 补充对新版 `standard` 模板规则顺序与内容的断言：37 条显式 AI 规则均在 `GEOSITE,category-ads-all` 之前，紧随其后的合并 `aiUDPRejectRule` 包含 Claude ASN 以及新增的 OpenAI / Google AI / Antigravity 关键匹配子项。
  - 补充 `UpgradeLegacyTemplateConfig` 迁移测试：
    - `version == 4` 和 `version == 5` 且 `Rules` 精确匹配 `legacyStandardRulesV4()` 时，平滑升级到新版 `standardRules()`；
    - `version == 4` 和 `version == 5` 显式保存旧 `legacyStandardRules` 或自定义规则、自定义 AI 组时，原样保留不被改写；
    - `version == 6` 不再触发任何迁移；
    - `BaseConfig` 与 `fake-ip-filter` 保持与 v5 一致（无多余改动）。
- **`go-backend/tests/contract/myflvx_enhanced_contract_test.go`**：
  - 更新 `TestMyflvxClaudeRouting`（注意原 L355/L358 假设 `adsIndex == asnIndex+2` 且 `claudeGuard := standard.Rules[asnIndex+1]`）：
    - 校验 Claude 规则（含 `IP-CIDR6` 与 `IP-ASN,399358`）顺序不变；
    - 校验新增 20 条 OpenAI / Google AI / Antigravity 规则位于 `asnIndex` 之后、`adsIndex` 之前；
    - 校验 `aiGuard := standard.Rules[adsIndex-1]` 为合法 `AND,((NETWORK,UDP),(OR,...)),REJECT` 且同时包含 `(IP-ASN,399358,no-resolve)`、`(DOMAIN-SUFFIX,openai.com)`、`(DOMAIN,aiplatform.googleapis.com)`、`(DOMAIN-SUFFIX,antigravity.google)` 等子句；
    - 使用 v4/v5 历史默认规则（基于 `standard.Rules[:asnIndex+1]` + Claude UDP guard + `standard.Rules[adsIndex:]` 构造）测试 `version == 4`（含旧隐藏 `海外 DNS` 组）与 `version == 5` 默认订阅的下载及编辑器加载自动升级；
    - 保持 `v4CustomID`（v4 显式保存旧规则和旧 AI 组）及新增 `v5CustomID`（v5 显式保存旧规则或自定义规则）不被改写的契约断言。

---

## 四、验收标准

1. **后端测试**：
   - `cd go-backend && go test -v ./internal/proxykit/...` 全部通过。
   - `cd go-backend && go test -v ./tests/contract -run TestMyflvx` 全部通过。
   - `cd go-backend && go vet ./...` 无警告无错误。
2. **前端构建**：
   - `cd vite-frontend && npm run build` 通过（验证 `sub-generator.tsx` 类型与打包正常）。
3. **真实 Mihomo 内核校验（若本机存在 `mihomo` 可执行文件）**：
   - 导出 `standard` 模板真实 YAML 配置，使用 `mihomo -t -f <file>` 校验配置加载成功，特别确认包含 37 个子条件的 `AND,((NETWORK,UDP),(OR,(...))),REJECT` 逻辑规则被 Mihomo 正确解析且无语法报错。
4. **范围检查**：
   - `git diff --check` 无格式问题；
   - 确认 `dns.fake-ip-filter`、`dns.nameserver-policy` 及 `minimal` / `global` 模板规则均未被误改；
   - 本次仅提交代码与本计划文档，不自动打 Tag 或发版（如需发版另行确认）。

---

## 五、任务清单

- [x] 在 `go-backend/internal/proxykit/templates.go` 中补充 20 条 OpenAI / Google AI / Antigravity 显式规则，泛化 `aiUDPRejectRule`，保存 `legacyStandardRulesV4()`，更新 `standardRules()`、模板描述及 `UpgradeLegacyTemplateConfig`（v6 迁移逻辑）。
- [x] 在 `go-backend/internal/http/handler/enhanced_subscription.go` 中将 `currentTemplateRulesVersion` 升至 `6`。
- [x] 在 `vite-frontend/src/pages/sub-generator.tsx` 中更新 `udpGuardLabel` 以准确显示显式 AI UDP 防泄露兜底标签。
- [x] 更新并补充 `go-backend/internal/proxykit/clash_dns_test.go` 与 `go-backend/tests/contract/myflvx_enhanced_contract_test.go`。
- [x] 运行 `go test ./internal/proxykit/...`、`go test ./tests/contract -run TestMyflvx`、`go vet ./...`、`vite-frontend` 构建及 `mihomo -t` 校验（如环境可用），并记录验证结果。

## 六、验证结果

- Windows 本机使用 Go 1.27.1，`go test -v ./internal/proxykit/...`、`go test -v ./tests/contract -run TestMyflvx`、`go vet ./...`、`npm run build` 与 `git diff --check` 均通过。
- 订阅下载与编辑器加载覆盖 v0、v2、v3、v4、v5 默认规则升级，以及 v4、v5 自定义配置保留。用修改前实际导出的 42 条规则回放，v4、v5 升级为 62 条，v6 显式保存的旧规则保持 42 条。
- 对比修改前后的实际导出结果，`minimal` 和 `global` 的 YAML 完全一致，`standard` 的基础配置（含 DNS）、策略组、前 17 条 Claude 规则及从广告拦截开始的全部规则保持一致。用前后两份模板检查前端标签，新旧显式规则与 GEOSITE 兜底均正确识别。
- 使用本机 Mihomo Meta v1.19.33 对导出的 `standard` YAML 执行 `-t`，含 37 个匹配条件的 UDP 兜底成功加载。未连接生产节点或验证第三方 AI 服务的实际可用性。
