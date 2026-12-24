# 086 适配 `mihomo_script` v2.0.1（Sudoku v2）、依赖/CI 与 GOST 定向补丁交接计划

> **文档性质**：供后续接手执行者（Codex / 开发者）直接实施的完整交接计划。\
> **制定 / 更新时间**：2026-12-25\
> **当前状态**：已完成实现及本地验收，验证范围见第七节。\
> **目标基线**：`main` @ `db5a4ed`（tag `2.2.14`）\
> **上游脚本目标**：`mozziexwz/mihomo_script` `v2.0.1`（发布于 2026-12-24 17:19 UTC）\
> **核心策略**：不保留 Sudoku v1 部署参数与旧版分享链接兼容；存量部署记录通过「重新部署」直接切换为 Sudoku v2 新配置；`go-gost` 坚持**不整包重基**，仅定向移植 3 处低风险高价值官方小补丁。

---

## 一、实施范围总览

本计划包含 **1 项核心主线 + 3 项依赖/CI 顺手项 + 3 项 GOST 定向小补丁**：

1. **主线（P0）**：全面适配 `mozziexwz/mihomo_script` `v2.0.1`（Sudoku v2 / tsudoku），并将默认脚本源锁定到 Release 固定版本 + Agent SHA-256 校验。
2. **顺手项 1**：`go-backend/go.mod` 升级 `github.com/MMWOrg/mmwX-plugins/proxyparser` `v0.5.7` → **`v0.6.2`**（补齐 `naive://` 分享链接解析/导出与 EasyTier 支持）。
3. **顺手项 2**：`vite-frontend/package.json` 将 `axios` 版本下限抬至 **`^1.22.0`**（消除 `npm audit --omit=dev` 报告的 `GHSA-26pv-57r2-4g6r`）。
4. **顺手项 3**：`.github/workflows/ci-build.yml` 补全 `go-backend` 全量 `go test ./...`（覆盖全部 119 个测试文件），并扩充 `go-gost/x` 测试包范围覆盖本次新增补丁目录。
5. **GOST 定向补丁（来自官方 `go-gost/x` `v0.34.6`）**：
   - `go-gost/x/registry/auther.go`：未知认证器改为 Fail-Closed（参考官方 PR #171 `9af331f`）；
   - `go-gost/x/internal/net/udp/listener.go`：隔离单客户端 UDP 读超时，防止污染共享监听器（参考官方 PR #177 `b79c58e`）；
   - `go-gost/x/connector/relay/conn.go`：`udpConn.Read` 先 flush 缓冲请求头并支持超时重试（参考官方 `3c70a81` + `4a1779f`）。

### 硬性红线（绝对不可违反）
- **禁止**修改 `go-backend/internal/store/model/backup_alpha4.go`（保持 alpha4 备份 `DisallowUnknownFields` 兼容）。
- **禁止**手改 `install.sh` / `panel_install.sh`（CI 发布时覆写）。
- **禁止**引入商业授权逻辑、破坏 `ss` / `mieru` 现有部署与中转同步，或改动 `2.2.0-alpha4` UI 体系与 `shadcn-bridge/heroui/*` 约定。
- **禁止**在 handler 中直调 `repo.DB()`，禁止 GORM 使用 `type:jsonb` / `type:serial`。
- **禁止**擅自修改版本号、打 Git Tag、触发 Release 或操作生产环境。

---

## 二、主线设计：适配 `mihomo_script v2.0.1`（Sudoku v2）

### 1. 上游脚本 `v2.0.1` 协议与接口变更对照（已核实）
- **Release 资产 URL**：`https://github.com/mozziexwz/mihomo_script/releases/download/v2.0.1/mihomo.sh`
- **资产 SHA-256**：`175c6978fbfb2c2c487ba57b964d10cff2f91525c4dc19480a33b94c6451e8aa`
- **Sudoku v2（tsudoku，需 `mihomo v1.19.36+`）变更点**：
  - 服务端固定同端口 TCP + UDP（`udp-mode: "on"`），固定关闭 HTTP 伪装与回落；`install` 检测到旧内核不支持 v2 时自动升级到最新正式版。
  - 密钥改为服务端通过 `mihomo generate sudoku-v2-keypair` / `sudoku-v2-user` 自动生成（X25519 服务端公钥 43 字符 + 用户私钥 43 字符）；`--sudoku-key` **仅接受 `new`**（重新生成密钥）。
  - CLI 参数精简为：`--sudoku-port N`、`--sudoku-table prefer_entropy|prefer_ascii`（默认 `prefer_entropy`）、`--sudoku-padding-rate R`（正则 `^(0(\.[0-9]{1,4})?|1(\.0{1,4})?)$`，默认 `0.15`）；原 v1 参数 `--sudoku-padding`、`--sudoku-pure-downlink`、`--sudoku-custom-tables` 已被移除且会触发 `die "未知参数"`。
  - 分享链接格式变更为：`sudoku://SERVER-KEY:PRIVATE-KEY@HOST:PORT[?low-entropy=true&padding-rate=0.15]#NAME`（客户端默认 `udp=on`、`conns=2`、`padding-rate=0`、`low-entropy=false`，仅写出与默认不同的查询项）。
  - mihomo 客户端 YAML 格式：
    ```yaml
    - name: "<name>"
      type: sudoku
      server: "<host>"
      port: <port>
      server-key: "<SERVER_PUB>"
      key: "<USER_PRIV>"
      table-type: prefer_entropy # 或 prefer_ascii
      padding-rate: 0.15
      udp-mode: "on"
    ```

### 2. 节点端 Agent 改动（`go-gost/x/socket/mihomo_script.go`）
- 更新 `mihomoOps["install"]` 参数白名单：
  - **移除**：`--sudoku-padding`、`--sudoku-pure-downlink`、`--sudoku-custom-tables`；
  - **新增**：`--sudoku-padding-rate`；
  - **保留**：`--sudoku-port`、`--sudoku-table`、`--sudoku-key`；并在 `validateMihomoRequest` 中强制限制 `--sudoku-key` 的参数值只能为 `"new"`。
- 增加脚本完整性校验（Fail-Closed）：
  - `mihomoScriptRequest` 新增可选字段 `ScriptSHA256 string \`json:"scriptSha256,omitempty"\``；
  - `validateMihomoRequest` 校验 `ScriptSHA256` 若非空必须为 64 位合法十六进制摘要；
  - `runMihomoTask` 下载脚本后若 `scriptSha256 != ""`，计算 `sha256.Sum256(script)` 并采用常量时间或精确字符串比对，不一致则直接失败退出且不写入/执行脚本。

### 3. `proxykit` 改动（`go-backend/internal/proxykit/deploy.go` & `links.go`）
- **锁定默认脚本与摘要（`deploy.go`）**：
  - `DefaultMihomoScriptURL = "https://github.com/mozziexwz/mihomo_script/releases/download/v2.0.1/mihomo.sh"`
  - `DefaultMihomoScriptSHA256 = "175c6978fbfb2c2c487ba57b964d10cff2f91525c4dc19480a33b94c6451e8aa"`
  - 说明：`enhanced_deploy.go` 的 `deployScriptURL()` 已支持为 `https://github.com/` 前缀套用 `github_proxy_url`。
- **更新 `DeployParams` 与校验（`deploy.go`）**：
  - 移除 v1 字段：`SudokuKeyMode`、`SudokuPadding`、`SudokuPureDownlink`、`SudokuCustomTables`，移除不再使用的 `ParsePadding` / `validCustomTables` / `NewUUID`（如无他处引用）。
  - 保留 / 新增 v2 字段：
    - `SudokuPort int \`json:"sudokuPort,omitempty"\``
    - `SudokuServerKey string \`json:"sudokuServerKey,omitempty"\``（服务端公钥，安装/刷新后从 `share.txt` 回填）
    - `SudokuKey string \`json:"sudokuKey,omitempty"\``（用户私钥，安装/刷新后从 `share.txt` 回填）
    - `SudokuTable string \`json:"sudokuTable,omitempty"\``（仅允许 `prefer_entropy` / `prefer_ascii`，默认 `prefer_entropy`）
    - `SudokuPaddingRate string \`json:"sudokuPaddingRate,omitempty"\``（默认 `"0.15"`，正则 `^(0(\.[0-9]{1,4})?|1(\.0{1,4})?)$`）
    - `SudokuRekey bool \`json:"sudokuRekey,omitempty"\``（为 `true` 时在 `InstallArgs` 追加 `--sudoku-key new`）
  - **存量旧库记录无缝重部署（关键边界）**：
    - 提供 `NormalizeLegacyDeployParams(p *DeployParams)`（在 `decodeDeployParams` 读库后立即执行）：
      - 旧库 JSON 中的已移除字段由 `json.Unmarshal` 自动忽略；
      - `SudokuPaddingRate` 为空时补 `"0.15"`；
      - `SudokuTable` 不属于 `prefer_entropy`/`prefer_ascii`（例如旧的 `up_ascii_down_entropy`）时归一化为 `"prefer_entropy"`；
      - 若检测到旧版 v1 遗留密钥（例如 `SudokuKey == SudokuServerKey` 的旧 PSK、或含 `-` 的 36 位 UUID 格式而非 X25519 公私钥对），自动清空 `SudokuKey` 与 `SudokuServerKey`，防止在重部署前误生成损坏的 v2 节点配置。
    - 效果：管理员无需删除旧部署记录，升级面板与节点端后直接在旧卡片上点「重新部署」，即可覆盖安装 `mihomo v1.19.36+` 并生成 v2 密钥与新代理节点。
  - 更新 `InstallArgs`：
    - 启用 Sudoku 时仅输出 `--sudoku-port`、`--sudoku-table`、`--sudoku-padding-rate`，且仅在 `p.SudokuRekey` 为 `true` 时追加 `--sudoku-key new`。
  - 更新 `ApplyShareLinks`：
    - 从解析后的 v2 Sudoku 代理中回填 `SudokuServerKey`（`server-key`）、`SudokuKey`（`key`）、`SudokuPort`（`port`）、`SudokuTable`（`table-type`）、`SudokuPaddingRate`（`padding-rate`）。
  - 更新 `ClientProxies`：
    - 仅当 `p.SudokuServerKey != ""` 且 `p.SudokuKey != ""` 时输出 v2 节点：
      - `name`、`type: "sudoku"`、`server`、`port`、`server-key`、`key`、`table-type`、`padding-rate`（解析为数值 `float64` / `int`，如 `0.15` 或 `0`）、`udp-mode: "on"`。
- **更新分享链接解析与导出（`links.go`）**：
  - 删除旧版 `sudokuShortLink`（v1 base64url JSON）编解码逻辑，全面切换为 Sudoku v2 官方格式：
    - `parseSudokuLink(link string)`：解析 `sudoku://SERVER-KEY:PRIVATE-KEY@HOST:PORT[?low-entropy=true&padding-rate=0.15&udp=...&conns=...]#NAME`（正确处理 IPv6 `[host]`、`#name` URL 解码、默认 `table-type: "prefer_ascii"` 当无 `low-entropy=true` 时、默认 `padding-rate: 0`、默认 `udp-mode: "on"`、校验 `server-key` / `key` / `host` / `port` 必填与 `padding-rate` 合法范围）。
    - `sudokuLink(p Proxy)`：读取 `server`、`port`、`server-key`、`key`、`table-type`、`padding-rate`、`udp-mode`、`name`，输出与 `mihomo.sh` 的 `sudoku_link()` 逐字节一致的链接（仅当 `table-type == "prefer_entropy"` 写 `low-entropy=true`；`padding-rate > 0` 写 `padding-rate=<值>`；`udp-mode` 非空且不为 `"on"` 时写 `udp=<mode>`）。缺少 `server-key` 或 `key` 时返回清晰错误提示。
  - **YAML 渲染核验**：在单测中验证 `proxyToNode` / `Render` 渲染 `udp-mode: "on"` 时 `yaml.v3` 不会产生歧义，重新反序列化后仍为字符串 `"on"` 且 `padding-rate` 为数值而非字符串。

### 4. 后端 Handler 联动（`go-backend/internal/http/handler/enhanced_deploy.go`）
- `decodeDeployParams` 调用 `proxykit.NormalizeLegacyDeployParams(&p)`。
- `buildDeployRecords`（新建与复制到其他节点）：始终清空 `params.SudokuKey`、`params.SudokuServerKey` 与 `params.SudokuRekey`（每台服务器独立生成 X25519 密钥对）。
- `deployUpdate`：
  - 若请求中未修改或未带密钥，保留原记录已回填的 `SudokuServerKey` / `SudokuKey`（防止修改端口/填充率时把已读回的密钥清空）；
  - 允许设置 `SudokuRekey: true` 以便下次重新部署时传入 `--sudoku-key new` 轮换密钥。
- `deployScriptSpec()`（或扩展 `deployScriptURL()`）：判断当前是否使用默认脚本 URL，使用默认地址时在 `startDeployTask` 下发给 Agent 的 payload 中附带 `"scriptSha256": proxykit.DefaultMihomoScriptSHA256`；自定义 `scriptUrl` 时不附带。
- `finishDeployTask`：部署成功回填 `share.txt` 后将 `params.SudokuRekey = false` 持久化，并通过 `syncDeployNodes` 自动更新代理节点与中转子节点（`syncRelayChildren`）。
- `friendlyDeployError`：补充识别旧节点端返回的 `不支持的参数: --sudoku-padding-rate`，输出明确中文提示引导管理员先在「节点」页面升级节点端。

### 5. 前端部署页与文档更新（`vite-frontend/` & `README.md`）
- `vite-frontend/src/api/enhanced.ts`：更新 `DeployParams` 接口，移除 `sudokuKeyMode` / `sudokuPadding` / `sudokuPureDownlink` / `sudokuCustomTables`，新增 `sudokuPaddingRate?: string`、`sudokuRekey?: boolean`。
- `vite-frontend/src/pages/deploy.tsx`：
  - `PROTOCOLS` 中 Sudoku 描述改为：`v2，约 1.34×（填充 0.15），TCP + UDP 同端口`；
  - `SUDOKU_TABLES` 精简为 `prefer_entropy（低熵，默认）` 与 `prefer_ascii`；
  - Sudoku 表单精简为：端口、编码表、填充率（`0`–`1`，默认 `0.15`，建议 `<= 0.2`），并说明「密钥由服务器在部署时自动生成 X25519 密钥对，完成后自动回填」；
  - 移除密钥模式选择、PSK 输入框、`randomUUID`（若无他处引用）、自定义编码表和「纯 Sudoku 下行」开关；
  - 编辑已有部署记录时增加「重新部署时重新生成 Sudoku 密钥」开关（绑定 `sudokuRekey`）；
  - `regenerate`（「重新生成端口和密钥」）保留 SS/mieru 端口与密钥重随机，并将 Sudoku 设为新随机端口（编辑态自动勾选 `sudokuRekey: true`）；
  - `mihomoVersion` 输入框占位改为 `例如 v1.19.36`，并同步提示 Sudoku v2 需升级节点端至新版本。
- `README.md`：更新「部署节点」说明，注明 Sudoku v2（TCP+UDP）及配套升级节点端要求。

---

## 三、已确认的三项顺手更新

### 1. `go-backend/go.mod`：`proxyparser` `v0.5.7` → `v0.6.2`
- 在 `go-backend/` 执行 `go get github.com/MMWOrg/mmwX-plugins/proxyparser@v0.6.2 && go mod tidy`。
- 检查 API 签名兼容性（`proxyparser.Parse`、`substore.NewURIProducer` 等），补充 `naive://` 分享链接解析与往返导出单测（验证与 `proxykit.SupportedTypes` 中已有的 `"naive"` 对齐）。

### 2. `vite-frontend/package.json`：`axios` 下限抬至 `^1.22.0`
- 将 `vite-frontend/package.json` 中 `"axios": "^1.11.0"` 更新为 `"axios": "^1.22.0"`。
- 重新安装依赖并验证 `npm audit --omit=dev` 生产依赖漏洞数为 `0`、`npm run build` 通过。

### 3. `.github/workflows/ci-build.yml`：补全后端与 Agent 测试覆盖
- 保留现有的专项测试/PostgreSQL 契约 job；
- 将 `myflvx-tests`（或新增/扩展 `backend-tests` 步骤）从仅跑 `-run` 子集扩展为执行 `go test -count=1 ./...`；
- 将 `go-gost/x` 测试步骤从 `./socket/ ./chain/ ./handler/http/` 扩展为同时覆盖 `./registry/ ./connector/relay/ ./internal/net/udp/`。
- 确认触发条件不变（仅 `push` / `pull_request` 跑 CI，不触发发版镜像构建）。

---

## 四、已确认的三项 GOST 定向小补丁（不重基 `go-gost`）

> 严格限定在以下 3 处低风险文件，**不要**顺手引入官方 `redirect/udp`、`tungo` 或 `forward/local` UDP 嗅探改动。

### 1. 未知认证器 Fail-Closed（`go-gost/x/registry/auther.go`，参考 `go-gost/x` `9af331f`）
- **改动点**：`autherWrapper.Authenticate` 中当 `v == nil`（引用的命名 `Auther` 未注册）时，从 `return "", true`（Fail-Open）改为 `return "", false`（Fail-Closed）。
- **验证点**：新增 `go-gost/x/registry/auther_test.go` 覆盖未注册 auther 返回拒绝、已注册 auther 正常委托认证，并确认现有全部 Relay 认证测试不受影响。

### 2. UDP 虚拟连接单客户端读超时隔离（`go-gost/x/internal/net/udp/listener.go`，参考 `go-gost/x` `b79c58e`）
- **改动点**：
  - `conn` 结构体新增 `readTimer *deadline.Deadline`（导入 `github.com/pion/transport/v5/deadline`，`github.com/pion/transport/v5 v5.0.0` 已存在于 `go-gost/go.mod` 与 `go-gost/x/go.mod`，`go mod tidy` 将其提升为直接依赖即可，不引入新第三方库）。
  - `newConn` 初始化 `readTimer: deadline.New()`。
  - 实现 `SetReadDeadline(t time.Time) error`（仅设置 `c.readTimer.Set(t)`，不再穿透到共享的 `net.PacketConn`）；同步实现 `SetDeadline(t time.Time) error`（调用 `c.SetReadDeadline(t)` 与 `c.SetWriteDeadline(t)`），防止 `SetDeadline` 把读超时泄露到共享监听器。
  - `ReadFrom` 的 `select` 增加 `case <-c.readTimer.Done(): return 0, nil, os.ErrDeadlineExceeded`。
- **验证点**：新增 `go-gost/x/internal/net/udp/deadline_test.go`，验证对客户端 A 调用 `SetReadDeadline` 超时后，客户端 A 返回超时错误且同一监听器上的客户端 B 仍可正常收发，同时确保 `packet_linux_test.go` 与 `listener/udp` 回归全部通过。

### 3. UDP Relay 连接先读 flush 与超时可重试（`go-gost/x/connector/relay/conn.go`，参考 `go-gost/x` `3c70a81` + `4a1779f`）
- **改动点**：
  - `udpConn` 将 `once sync.Once` 替换为 `rmu sync.Mutex` 与 `respRead bool`。
  - `udpConn.Read`：
    1. 使用 `c.rmu.Lock(); defer c.rmu.Unlock()` 串行化读取；
    2. 当 `!c.respRead` 时，在 `c.mu` 保护下检查 `c.wbuf != nil` 且 `c.wbuf.Len() > 0`，先通过 `c.wbuf.WriteTo(c.Conn)` 将缓存的 Relay 请求头写出；
    3. 释放 `c.mu` 后调用 `readResponse(c.Conn)`，**仅在返回 `nil` 时**将 `c.respRead = true`（确保首次读超时后下次 `Read` 仍正确解析 Relay 响应头，而不是被 `sync.Once` 永久跳过）。
- **验证点**：新增 `go-gost/x/connector/relay/conn_test.go`，覆盖「先 `Read` 自动 flush `wbuf` 并收到首包」与「首次 `Read` 触发超时后第二次 `Read` 仍可正常解析响应头并读到数据报」两类场景。

---

## 五、任务清单（执行时逐项勾选）

- [x] **T1（`proxykit`）**：更新 `go-backend/internal/proxykit/deploy.go`、`links.go`，完成默认脚本锁定 `v2.0.1` + SHA-256、Sudoku v2 参数/校验/命令行/链接编解码/客户端 YAML/旧库记录归一化
- [x] **T2（后端 Handler）**：更新 `go-backend/internal/http/handler/enhanced_deploy.go`，透传 `scriptSha256`、支持 `sudokuRekey`、保留编辑态密钥、复制清空密钥、补全旧 Agent 报错提示
- [x] **T3（节点端 Agent）**：更新 `go-gost/x/socket/mihomo_script.go`，切换至 v2 参数白名单（含 `--sudoku-padding-rate` 与 `--sudoku-key new` 校验）并实现可选 `scriptSha256` Fail-Closed 校验
- [x] **T4（GOST 定向补丁）**：完成 `go-gost/x/registry/auther.go`、`go-gost/x/internal/net/udp/listener.go`、`go-gost/x/connector/relay/conn.go` 三项小补丁及对应单测，并在 `go-gost/` 与 `go-gost/x/` 同步 `go mod tidy`
- [x] **T5（前端与文档）**：更新 `vite-frontend/src/api/enhanced.ts`、`vite-frontend/src/pages/deploy.tsx`、`README.md`
- [x] **T6（依赖与 CI 顺手项）**：升级 `proxyparser v0.6.2`（补 `naive://` 测试）、升级 `axios ^1.22.0`、扩展 `.github/workflows/ci-build.yml` 后端全量测试与 Agent 新增测试目录
- [x] **T7（部署/契约测试补全）**：更新/补充 `go-backend/internal/proxykit/proxykit_test.go`、`go-gost/x/socket/mihomo_script_test.go`、`go-backend/tests/contract/myflvx_enhanced_contract_test.go`（覆盖 v2 链接往返、`yaml.v3` 渲染、旧库 v1 记录直接重部署、SHA-256 不匹配拒绝、中转节点同步）
- [x] **T8（统一验收与提交）**：完成下方全部验证项并检查 `git status` / `git diff` 后提交推送

---

## 六、统一验收标准与测试命令

> 汇报结果时必须严格区分「已执行通过」与「受环境限制未执行」。

### 1. 后端验证（`go-backend/`）
```powershell
cd go-backend
go vet ./...
go test -count=1 ./...
go test -race ./internal/proxykit/... ./internal/http/handler/... ./tests/contract/...
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"; go build -o NUL ./cmd/paneld
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="arm64"; go build -o NUL ./cmd/paneld
```

### 2. 节点端验证（`go-gost/` 与 `go-gost/x/`）
```powershell
cd go-gost\x
go test -count=1 ./socket/... ./chain/... ./handler/http/... ./registry/... ./connector/relay/... ./internal/net/udp/... ./listener/udp/...
cd ..\
go vet ./...
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"; go build -o NUL .
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="arm64"; go build -o NUL .
```

### 3. 前端验证（`vite-frontend/`）
```powershell
cd vite-frontend
cmd /c "npm install --legacy-peer-deps"
cmd /c "npm run build"
cmd /c "npm audit --omit=dev"
```
- `npm audit --omit=dev` 必须为 `0` 漏洞；因项目无前端测试框架，须如实说明是否进行了真实浏览器页面验证。

### 4. 核心功能验收要点
1. `proxykit.ShareLink` 生成的 Sudoku v2 链接与 `mihomo_script v2.0.1` 的 `sudoku_link()` 逐字段一致，且 `ParseShareLink` ↔ `ShareLink` 往返无损。
2. `InstallArgs` 产出参数完全符合 `mihomo_script v2.0.1` 解析规则与 Agent 白名单，不再出现任何 v1 参数。
3. 数据库中原有的 v1 `proxy_deploy` JSON 记录经 `decodeDeployParams` 加载后，不报错且可直接发起「重新部署」，完成后回填 v2 `server-key` / `key` 并自动更新代理节点与中转子节点。
4. 默认脚本下载内容 SHA-256 与 `DefaultMihomoScriptSHA256` 不一致时，Agent 拒绝执行且不留残留脚本。
5. `naive://` 链接可经 `proxykit.ParseShareLink` 与 `proxykit.ShareLink` 正常解析与导出。
6. GOST 定向补丁：`registry` 未注册认证器拒绝认证、`internal/net/udp` 单连接读超时不影响同监听器其他客户端、`connector/relay` `udpConn.Read` 支持先读自动 flush 与超时重试。

## 七、本地验收记录（2026-12-25）

- 已核对 GitHub Release 中的脚本摘要及上游链接样例。旧版 Sudoku 指定低于 v1.19.36 的内核时，脚本会优先下载指定版本，导致自动升级失效。读取此类记录时将版本调至 v1.19.36，其他协议及更高版本的选择保持不变。
- Windows 本地通过后端全量测试、Go 静态检查、指定包竞态检测和节点端专项测试。后端与节点端均已交叉编译 Linux amd64、arm64。数据库迁移场景使用 SQLite 旧记录与模拟 WebSocket 节点验证，覆盖代理节点、中转子节点和转发目标更新。
- 前端构建及生产依赖审计通过。完整审计仍报告 4 个开发依赖中危项。无头 Chrome 使用模拟接口，在 1440 和 390 像素宽度检查新建、编辑、填充率校验、重新生成和保存。
- Linux 隔离网络及 PostgreSQL 专项由 GitHub Actions 验证。本地未运行真实服务器安装或生产部署。
- 首次 CI 的全量测试暴露联邦端口契约测试的时序问题。模拟节点从离线状态开始，等服务端登记上线后再下发命令，保留原有权限与端口断言。
- 第二轮 CI 中，转发绑定编辑测试混入了上线恢复命令。该用例改用独立的节点上线通知，按原断言精确检查创建、编辑、回滚和暂停命令。生产环境的上线恢复流程未修改。
