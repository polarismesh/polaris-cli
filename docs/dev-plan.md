# AI Registry CLI 开发方案（v1.0，可执行版）

> 本文档取代 `docs/cli-design.md`（v0.1 草案，基于 CAM/COS 假设，已过时）中与之冲突的全部内容。
> 适用对象：负责实现的开发 agent / 开发者。**接口契约以 `internal/**` 中的骨架代码为准**，本文解释其意图。

## 0. 已定决策（不再讨论）

| # | 决策 |
|---|---|
| D1 | Go 1.24（`go.mod` 的 `go 1.24`，CI 与本地均用 1.24.x；**禁止**引入要求 Go ≥1.25 的依赖版本） |
| D2 | Skill 的查询、下载、校验、解压**全部走 polaris-go v1.8.0 `SkillAPI`**（gRPC 连接北极星 Skill 服务，默认端口 8094） |
| D3 | CLI 二进制通过 **GitHub Release** 分发（goreleaser，多平台 + `checksums.txt`） |
| D4 | `login` 只接收用户提供的北极星 Token 并保存；**不支持账号密码**；不区分 TCS/公有云 |
| D5 | 只做 6 个命令：`login` `search` `install` `list --installed` `update` `uninstall` |
| D6 | `install --version` 必填，值为具体版本或 `latest`；`latest` 由 Registry 解析为 activeVersion，清单只记录具体版本 |
| D7 | 不做主动上报/审计补报（下载计数由服务端自行统计） |
| D8 | skills 目录优先级：`--dir` > `AIREGISTRY_SKILLS_DIR` > 配置 `skillsDir` > `~/.skills` |

## 1. 已验证的 SDK 事实（2026-12-10 实测，见 `docs/sdk-smoke-reference.go.txt`）

用内存 gRPC server（`specification v1.9.0-RC1` 的 `PolarisSkillServer`）+ 真实 SDK 跑通：

1. **初始化**：`config.NewDefaultConfiguration([]string{discoverAddr})` 必须传 discover 地址（否则 Verify 失败）；discover 不可达**不影响** Skill 调用，只在 SDK 日志里报错。初始化约 0.5s。
2. **副作用必须关闭/重定向**（否则会在 cwd 建 `./polaris/...` 并监听 `0.0.0.0:28080`）：
   ```go
   cfg.GetGlobal().GetStatReporter().SetEnable(false)                  // 不起 28080 admin/metrics
   cfg.GetConsumer().GetLocalCache().SetPersistDir(<Home>/sdk/backup)
   cfg.GetConfigFile().GetLocalCache().SetPersistDir(<Home>/sdk/config)
   cfg.GetSkill().SetPersistDir(<Home>/sdk/skill)
   cfg.GetSkill().SetPersistEnable(false)
   cfg.GetSkill().SetFallbackToLocalCache(false)                     // 不允许网络失败时返回旧数据
   api.ConfigLoggers(<Home>/logs, api.InfoLog)                       // 必须在 NewSkillAPIByConfig 之前调用
   ```
3. **Token**：`cfg.GetSkill().SetToken(t)` 后，每个请求带 gRPC metadata `x-polaris-token`。同时设置 `GetGlobal().GetServerConnector().SetToken(t)`。
4. **错误码**（`model.GetErrorCodeFromError(err)`）：
   - gRPC `Unauthenticated/PermissionDenied` → `2007`（`ErrCodeUnauthorized`；注意其 `String()` 显示为 `ErrCodeUnknown`，**SDKCode 输出数字**，不要用名称）
   - 服务端响应 `code=400202 NotFoundResource` / gRPC NotFound → `1026`（`ErrCodeSkillNotFound`）
   - 服务端响应其它非成功 code → `ErrCodeServerUserError`/`ErrCodeServerException`，原始 code 在 `SDKError.ServerCode()`。**鉴权类 ServerCode 必须映射为 AUTH_FAILED**：`400102 InvalidUserToken`、`401001 NotAllowedAccess`、`401003 TokenDisabled`、`401004 TokenNotExisted`、`403001 AuthTokenForbidden`、`403002 OperationRoleForbidden`
   - 连不上 → `1007`（`ErrCodeNetworkError`），1s connectTimeout 后返回
5. **Install 结果**：`InstalledSkill.Dir` = `<CacheDir>/<ns>/<sha256>/generation-<digest>`，`EntryFile` 形如 `demo/SKILL.md`（ZIP 内可能有一层目录）。**Skill 根目录 = `Dir + path.Dir(EntryFile)`**。根目录含 SDK 私有文件 `.polaris-skill.json`（在 Dir 下），复制时排除。重复 Install 同版本 `CacheHit=true`。
6. `GetSkill(Version:"")` 返回 activeVersion；`VersionDetail.Storage.ContentDigest` 可取到服务端摘要（算法未知，**本期只透传展示，不校验**）。
7. Skill 名/namespace/version 校验规则（SDK `validateSkillSegment`）：非空、无首尾空白、不是 `.`/`..`、不含 `/ \ : @` 和控制字符。CLI 在调用前用同规则预校验，给出 INVALID_ARGUMENT。

## 2. 项目结构与归属

```
cmd/airegistry/main.go                     lead（已完成）
internal/errs/                             lead（已完成）  错误码/退出码
internal/output/                           lead（已完成）  --json 信封
internal/version/                          lead（已完成）  ldflags 注入
internal/cli/root.go, app.go               lead（已完成）  命令树、依赖注入、错误出口
internal/registry/registry.go              lead（已完成）  Client 接口与 DTO（契约）
internal/registry/registrytest/fake.go     lead（已完成）  内存 Fake，供单测
internal/manifest/manifest.go              契约已定 → local-install 实现
internal/installer/installer.go            契约已定 → local-install 实现
internal/config/config.go                  契约已定 → core-sdk 实现
internal/registry/sdk.go                   契约已定 → core-sdk 实现
internal/registry/grpctest/                core-sdk 新建：内存 PolarisSkill gRPC server（集成测试用）
internal/cli/login.go, search.go           core-sdk
internal/cli/install.go, update.go,
             list.go, uninstall.go         local-install
.goreleaser.yaml, Makefile, .golangci.yml,
.github/workflows/{ci,release}.yml,
scripts/install.sh, README.md              release
test/e2e/                                  lead（集成阶段）
internal/pin/pin.go                        依赖锁定占位；core-sdk 与 local-install 都引用到依赖后由 lead 删除
```

**规则**：只改自己归属的文件；需要改契约（导出签名、DTO 字段、错误码）先 SendMessage 给 lead。可在自己目录下新增非导出文件和 `_test.go`。

## 3. 配置与目录

```
~/.airegistry/                 (AIREGISTRY_HOME 可覆盖) 0700
  config.yaml                  0600
  cache/                       SkillAPI.Install 的 CacheDir（SDK 管理）
  sdk/{skill,backup,config}    SDK 持久化目录（重定向用）
  logs/                        SDK 日志
<skillsDir>/                   Agent 读取目录
  <name>/SKILL.md ...
  .airegistry-manifest.json
  .airegistry.lock
```

`config.yaml`：

```yaml
version: 1
skillAddress: polaris.example.com:8094
discoverAddress: polaris.example.com:8091
token: "xxxx"          # 明文，依赖 0600 权限
namespace: default
skillsDir: ""          # 可选
```

- Token 优先级：`AIREGISTRY_TOKEN` > 文件。**任何命令都不提供 `--token` 参数**。
- 环境变量全集见 `internal/config/config.go` 常量。
- `Resolve` 展开 `~`，把 skillsDir 转绝对路径；`LoggedIn = SkillAddress!="" && DiscoverAddress!="" && Token!=""`。
- `Save`：写 `<Home>/.config.yaml.tmp-*` → chmod 0600 → fsync → rename；Home 不存在则 `MkdirAll 0700`。
- 读到权限宽于 0600 的配置文件：stderr 告警（不失败）。

## 4. 命令规格

全局参数：`--json`、`--verbose`、`--namespace`。所有命令遵守：
- 非 TTY 或 `--json` 时**绝不阻塞等待输入**；需要确认/输入却无法交互 → `INVALID_ARGUMENT` 并给 hint。
- stdout：`--json` 时仅一个 JSON 对象；人类模式输出结果。stderr：提示、进度、告警。
- 退出码：0 成功；1 INTERNAL/SERVER_ERROR/PARTIAL_FAILURE；2 INVALID_ARGUMENT；3 NOT_LOGGED_IN/AUTH_FAILED；4 NOT_FOUND；5 NETWORK_ERROR；6 PACKAGE_INVALID；7 CONFLICT/LOCKED/DISK_ERROR。

### 4.1 `login`（core-sdk）

```
airegistry login --server <host[:port]> [--skill-addr host:port] [--discover-addr host:port]
                 [--namespace ns] [--token-stdin] [--skip-verify]
```

- 地址：`--server host` → skill=`host:8094`、discover=`host:8091`；`--server host:port` 视为 skill 地址，discover 用 `host:8091`；`--skill-addr/--discover-addr` 单独覆盖。都未给则沿用配置文件已有值；最终仍为空 → INVALID_ARGUMENT。
- Token 来源（按顺序取第一个）：`--token-stdin`（读 stdin 全部内容并 TrimSpace）> `AIREGISTRY_TOKEN` > 交互式隐藏输入（仅 `app.Interactive()`）> 报 INVALID_ARGUMENT，hint 提示用 `--token-stdin`。空 token → INVALID_ARGUMENT。
- 校验：除非 `--skip-verify`，用新配置 `client.Ping(namespace)`；失败**不保存**，直接返回其错误（AUTH_FAILED/NETWORK_ERROR…）。
- 保存后输出 data：`{"skillAddress","discoverAddress","namespace","configPath","verified":bool}`；**不输出 token**（人类模式可显示 `token: ****<后4位>`）。

### 4.2 `search`（core-sdk）

```
airegistry search [keyword] [--tag t] [--limit 20] [--offset 0] [--sort downloads|updated] [--order desc|asc]
```

- 需登录（未登录 → NOT_LOGGED_IN，hint `airegistry login`）。
- `--limit` 范围 1~100；`--sort downloads`→`download_count`，`updated`→`mtime`；默认不传排序。
- data：`registry.SearchResult`（`{"total":N,"items":[...]}`）。
- 人类模式：表格 `NAME  VERSION  DOWNLOADS  DESCRIPTION`（描述截断到 60 字符），末行 `Showing a-b of N`；0 条输出 `No skills found.`。

### 4.3 `install`（local-install）

```
airegistry install <name> --version <v|latest> [--dir path] [--force]
```

1. 校验参数（name/version 段规则；`--version` 缺失 → INVALID_ARGUMENT，hint 说明可用 `latest`）。
2. 加载配置，需登录。`version=="latest"` → `client.Resolve(ns,name,"")`；否则 `client.Resolve(ns,name,v)`（确认已发布）。
3. 若清单中已有同 namespace+name+同版本，且 `Check==ok` 且未 `--force` → 不下载，输出 `status:"unchanged"`。
4. `client.Fetch(ns,name,resolved.Version, cfg.CacheDir)` → `installer.Install(pkg, {Force})`。
5. data：`{"namespace","name","version","requestedVersion","previousVersion","path","status":"installed|updated|unchanged","packageDigest"}`。

### 4.4 `list --installed`（local-install）

```
airegistry list --installed [--dir path]
```

- `--installed` 必须显式给出（不给 → INVALID_ARGUMENT，hint 说明当前只支持 `--installed`；远端列表请用 `search`）。
- **不需要登录、不初始化 SDK、不访问网络**。
- data：`{"skillsDir":"...","items":[{namespace,name,version,path,installedAt,status:"ok|modified|missing"}]}`。
- 清单不存在 → 空列表（成功）。

### 4.5 `update`（local-install）

```
airegistry update <name>... | --all  [--version <v|latest>] [--dir path] [--force] [--dry-run]
```

- 必须给 name 或 `--all`（二者互斥）；`--version` 仅在单个 name 时允许，默认 `latest`。
- 对每个目标：清单无记录 → 该项 `NOT_FOUND`；Resolve 目标版本（用清单记录的 namespace）；版本相同且 `Check==ok` → `unchanged`；本地 `modified` 且未 `--force` → 该项 `skipped`（reason `locally modified`）；否则 Fetch+Install → `updated`。`--dry-run` 只 Resolve 不 Fetch，status 为 `would-update`/`unchanged`/`skipped`。
- data：`{"items":[{name,namespace,fromVersion,toVersion,status,error?}]}`。
- 全部成功 → 退出 0；任一项失败 → 返回 `&PartialError{Err: errs.New(PARTIAL_FAILURE,...), Data}`（单个目标失败时直接返回该项的错误码）。

### 4.6 `uninstall`（local-install）

```
airegistry uninstall <name>... [--dir path] [--yes]
```

- 不需要登录。交互模式下未加 `--yes` 需确认 `[y/N]`；非交互必须 `--yes`，否则 INVALID_ARGUMENT。
- 只删清单内记录的目录；无记录 → NOT_FOUND。
- data：`{"items":[{name,version,path}]}`。

## 5. registry/sdk.go 实现要点（core-sdk）

- `New` 按第 1 节构造配置；`opts.Verbose` → `api.DebugLog`。超时：配置文件给了就 `SetConnectTimeout/SetMessageTimeout/SetDownloadTimeout`。
- 进程内只允许一个 SDK context：`ConfigLoggers` 是全局的，`New` 内用 `sync.Once` 包住。
- `Ping` = `GetSkillListResult{Namespace, Limit:1}`。
- `Search`：`GetSkillListResult` → DTO；`VersionInfo` 为 nil 的条目跳过（SDK 已过滤，防御性处理）。
- `Resolve`：`GetSkill{Namespace,Name,Version}`；返回 `Version = res.Version`、`ActiveVersion = res.VersionInfo.ActiveVersion`、`ContentDigest = res.VersionDetail.Storage.ContentDigest`（判空）。
- `Fetch`：`Install{Namespace,Name,Version,CacheDir}`；`RootDir = filepath.Join(in.Dir, filepath.FromSlash(path.Dir(in.EntryFile)))`；校验 `RootDir` 在 `in.Dir` 内。
- 错误映射见 `registry.go` 包注释 + 第 1.4 节 ServerCode 表；用 `errors.As(err, &sdkErr model.SDKError)` 取 `ErrorCode()/ServerCode()/ServerInfo()`；`SDKCode` 填 `strconv.Itoa(int(code))`。消息里不得出现 token。
- `Close` → `Destroy()`，幂等。
- **测试**：`internal/registry/grpctest` 提供可编程的 fake `PolarisSkillServer`（监听 127.0.0.1:0，可配置 token、skills、版本、ZIP 内容、注入错误码）；`sdk_test.go` 覆盖：鉴权失败 gRPC/响应体两种 → AUTH_FAILED、NotFound、网络不可达（指向关闭端口）→ NETWORK_ERROR、Search 分页、Resolve latest/指定版本、Fetch RootDir 正确（ZIP 有/无顶层目录两种）、cwd 无文件产生（测试里 `os.Chdir(t.TempDir())` 后检查为空）。

## 6. installer 实现要点（local-install）

- 契约全文见 `internal/installer/installer.go` 包注释，必须逐条满足。
- 锁：`flock.New(filepath.Join(SkillsDir, ".airegistry.lock")).TryLockContext(ctx, 100ms)`，ctx 超时 `LockTimeout`。
- staging/backup/trash 都在 `SkillsDir` 内（保证同文件系统 rename 原子）。
- 复制时拒绝符号链接与非常规文件 → PACKAGE_INVALID；目标路径必须在 staging 内（防路径穿越）。
- Windows：rename 目标存在会失败，所以必须"旧→backup，staging→目标"两步，不能直接覆盖。
- 清单 `Dir` 存相对名；`Check` 时 `filepath.Join(SkillsDir, e.Dir)`，并拒绝含分隔符或 `..` 的 Dir（清单被篡改）。
- **测试**：用 `registrytest.Fake.Fetch` 产出包。覆盖：首装、覆盖升级、unchanged、冲突（未管理目录/跨 namespace）+Force、模拟失败回滚（注入钩子：把一个非导出 `renameFunc` 变量在测试中替换为失败实现）、Save 失败回滚、并发两个 Install 串行化（第二个等待或 LOCKED）、Uninstall、Check 三种状态、TreeDigest 稳定性（文件顺序/mtime 无关、可执行位相关）、无残留断言（`.airegistry-staging-*`/`backup`/`trash` 均不存在）。

## 7. 发布（release）

- `.goreleaser.yaml`：`builds` linux/darwin/windows × amd64/arm64，`CGO_ENABLED=0`，`-trimpath`，ldflags 注入 `internal/version.{Version,Commit,Date}`；archives tar.gz（windows zip），名 `airegistry_{{.Version}}_{{.Os}}_{{.Arch}}`；`checksum.name_template: checksums.txt`；changelog 用 git。
- `.github/workflows/ci.yml`：push/PR → setup-go 1.24 → `go vet` → `golangci-lint`（v1.64.x，兼容 go1.24）→ `go test -race ./...` → `goreleaser build --snapshot --clean`。
- `.github/workflows/release.yml`：tag `v*` → goreleaser release（`GITHUB_TOKEN`）。
- `scripts/install.sh`：检测 OS/ARCH → 下载对应 archive 与 `checksums.txt` → `sha256sum`/`shasum -a 256` 校验 → 安装到 `${AIREGISTRY_INSTALL_DIR:-$HOME/.local/bin}`；支持 `AIREGISTRY_VERSION`（默认 latest，经 GitHub `releases/latest` 重定向解析）；仓库地址用变量 `AIREGISTRY_REPO`（默认 `polarismesh/airegistry-cli`，**待确认**）。
- `Makefile`：`build` `test` `lint` `snapshot`。所有 go 命令加 `GOTOOLCHAIN=local`。
- `README.md`：安装（脚本 / 手动下载 / `go install`）、快速开始（login→search→install→list→update→uninstall）、命令参考、`--json` 与退出码表、配置与环境变量、安全说明（token 存储、gRPC 明文需内网或 TLS 网关）。

## 8. 构建环境注意（所有 agent）

```bash
export PATH=/usr/local/go/bin:$PATH
export GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn GOTOOLCHAIN=local
```

- **不要 `go get xxx@latest`**：多个库最新版要求 Go 1.26 会触发 toolchain 下载并卡死。依赖版本已锁定在 `go.mod`：polaris-go v1.8.0、specification v1.9.0-RC1、grpc v1.64.0、genproto(+rpc) 20240318、cobra v1.10.2、x/term v0.30.0、flock v0.12.1、yaml.v3 v3.0.1。需要新依赖先问 lead。
- 本机无 golangci-lint，本地以 `gofmt -l` + `go vet` 为准。
- 不要在 `go test` 中访问外网或真实北极星。

## 9. 验收标准（lead 集成时逐条检查）

1. `go build ./... && go vet ./... && go test -race ./...` 全绿；`gofmt -l .` 为空。
2. `test/e2e`：用 grpctest server + 编译出的二进制，`AIREGISTRY_HOME`/`--dir` 指向临时目录，跑 login(token-stdin)→search→install latest→list→服务端发布 1.1.0→update→uninstall 全链路，校验每步 `--json` 输出与退出码；错误 token 的 login 退出码 3 且不写配置。
3. 运行任何命令后 cwd 无新文件，无端口监听。
4. 全部输出（stdout/stderr/日志目录除外的文件）不含 token 原文。
5. `goreleaser build --snapshot` 产出 6 个平台二进制（若本机无 goreleaser，用 `GOOS/GOARCH` 交叉编译验证）。

## 10. 待确认（不阻塞开发）

- GitHub 仓库最终地址（影响 module path 与 install.sh 默认值）；当前 module 为 `github.com/polarismesh/airegistry-cli`。
- 服务端 `ContentDigest` 算法 → 确认后可在 install 增加二次校验。
- Skill gRPC 明文：生产需内网或 TLS 网关；SDK 当前硬编码 insecure。
- 真实北极星服务端联调（鉴权错误实际返回形态）。
