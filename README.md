# polaris-cli

`polaris-cli` 是北极星（Polaris）的命令行客户端，用于从北极星 Skill 服务**搜索、安装、更新、卸载** Agent Skills。
Skill 的查询、下载、校验、解压全部通过 [polaris-go](https://github.com/polarismesh/polaris-go) v1.8.0 `SkillAPI`（gRPC，默认端口 8094）完成。

> GitHub 仓库地址：`https://github.com/polarismesh/polaris-cli`（**待确认**，最终地址确定后本文档、`scripts/install.sh` 默认值与 Go module path 会同步更新）。

---

## 安装

支持平台：linux / darwin / windows × amd64 / arm64。每个 Release 都附带 `checksums.txt`（SHA-256）。

### 方式一：安装脚本（linux / macOS）

```bash
curl -fsSL https://raw.githubusercontent.com/polarismesh/polaris-cli/main/scripts/install.sh | sh
```

脚本会检测 OS/ARCH，下载对应的 `polaris-cli_<version>_<os>_<arch>.tar.gz` 与 `checksums.txt`，用 `sha256sum` 或 `shasum -a 256` 校验后安装。**不需要 root**。

| 环境变量 | 说明 | 默认值 |
|---|---|---|
| `POLARIS_CLI_VERSION` | 安装的版本（`v1.0.0` 或 `1.0.0`） | `latest`（经 GitHub `releases/latest` 重定向解析） |
| `POLARIS_CLI_INSTALL_DIR` | 安装目录 | `$HOME/.local/bin` |
| `POLARIS_CLI_REPO` | GitHub 仓库 `owner/name` | `polarismesh/polaris-cli`（待确认） |
| `POLARIS_CLI_BASE_URL` | GitHub 或内网镜像地址 | `https://github.com` |

```bash
# 安装指定版本到 /opt/bin
curl -fsSL https://raw.githubusercontent.com/polarismesh/polaris-cli/main/scripts/install.sh \
  | POLARIS_CLI_VERSION=v1.0.0 POLARIS_CLI_INSTALL_DIR=/opt/bin sh
```

安装完成后若安装目录不在 `PATH` 中，脚本会打印添加方法。

### 方式二：手动下载

从 Release 页面下载对应平台的压缩包（linux/darwin 为 `.tar.gz`，windows 为 `.zip`）和 `checksums.txt`：

```bash
VERSION=1.0.0
curl -fsSLO https://github.com/polarismesh/polaris-cli/releases/download/v${VERSION}/polaris-cli_${VERSION}_linux_amd64.tar.gz
curl -fsSLO https://github.com/polarismesh/polaris-cli/releases/download/v${VERSION}/checksums.txt
sha256sum --ignore-missing -c checksums.txt      # macOS: shasum -a 256 --ignore-missing -c checksums.txt
tar -xzf polaris-cli_${VERSION}_linux_amd64.tar.gz
install -m 0755 polaris-cli ~/.local/bin/polaris-cli
```

### 方式三：go install

需要 Go 1.24.x：

```bash
GOTOOLCHAIN=local go install github.com/polarismesh/polaris-cli/cmd/polaris-cli@latest
```

> `go install` 构建的二进制 `polaris-cli --version` 显示为 `dev`。

验证安装：

```bash
polaris-cli --version
# polaris-cli version 1.0.0 (commit abc1234, built 2026-12-10T00:00:00Z)
```

---

## 快速开始

```bash
# 1. 登录：保存北极星地址与 Token（Token 从 stdin 读入，不进 shell 历史）
echo "$POLARIS_TOKEN" | polaris-cli login --server polaris.example.com --token-stdin

# 2. 搜索
polaris-cli search pdf --limit 10

# 3. 安装（--version 必填，可用 latest）
polaris-cli install pdf-tools --version latest

# 4. 查看本地已安装
polaris-cli list --installed

# 5. 更新
polaris-cli update pdf-tools          # 默认更新到 latest
polaris-cli update --all

# 6. 卸载
polaris-cli uninstall pdf-tools --yes
```

Skill 默认安装到 `~/.skills/<name>/`（可用 `--dir` / `POLARIS_CLI_SKILLS_DIR` / 配置 `skillsDir` 修改），Agent 直接读取该目录。

---

## 命令参考

全局参数（所有命令可用）：

| 参数 | 说明 |
|---|---|
| `--json` | stdout 只输出一个 JSON 对象（见下文 [JSON 输出](#json-输出)） |
| `--verbose` | 打开 SDK debug 日志（写入日志目录）并打印日志路径 |
| `--namespace` | 北极星命名空间（默认取配置，否则 `default`） |

通用约定：

- 非 TTY 或 `--json` 时**绝不阻塞等待输入**；需要确认/输入却无法交互时返回 `INVALID_ARGUMENT` 并给出 hint。
- stdout 输出结果；提示、进度、告警一律写 stderr。
- 任何命令都**不提供 `--token` 参数**（避免 Token 进入 shell 历史与进程列表）。

### login

```
polaris-cli login --server <host[:port]> [--skill-addr host:port] [--discover-addr host:port]
                 [--namespace ns] [--token-stdin] [--skip-verify]
```

- 地址：
  - `--server host` → Skill 地址 `host:8094`、discover 地址 `host:8091`；
  - `--server host:port` → 视为 Skill 地址，discover 用 `host:8091`；
  - `--skill-addr` / `--discover-addr` 单独覆盖；
  - 都未给则沿用配置文件已有值；最终仍为空 → `INVALID_ARGUMENT`。
- Token 来源（取第一个可用的）：`--token-stdin`（读 stdin 全部内容并去除首尾空白）> `POLARIS_CLI_TOKEN` > 交互式隐藏输入（仅 TTY）> 否则报 `INVALID_ARGUMENT`（提示使用 `--token-stdin`）。空 Token → `INVALID_ARGUMENT`。
- 校验：除非 `--skip-verify`，会用新配置访问一次 Skill 服务；校验失败**不保存配置**，直接返回错误（如 `AUTH_FAILED`、`NETWORK_ERROR`）。
- **只支持北极星 Token，不支持账号密码。**
- data：`{"skillAddress","discoverAddress","namespace","configPath","verified":bool}`；**不输出 Token**（人类模式显示为 `token: ****<后4位>`）。

```bash
echo "$POLARIS_TOKEN" | polaris-cli login --server polaris.example.com --token-stdin --json
```

```json
{"ok":true,"command":"login","data":{"skillAddress":"polaris.example.com:8094","discoverAddress":"polaris.example.com:8091","namespace":"default","configPath":"/home/me/.polaris-cli/config.yaml","verified":true}}
```

### search

```
polaris-cli search [keyword] [--tag t] [--limit 20] [--offset 0] [--sort downloads|updated] [--order desc|asc]
```

- 需要已登录（否则 `NOT_LOGGED_IN`，hint：`polaris-cli login`）。
- `--limit` 范围 1~100；`--sort downloads` 按下载量、`updated` 按更新时间；默认不排序。
- 人类模式输出表格 `NAME  VERSION  DOWNLOADS  DESCRIPTION`（描述截断到 60 字符），末行 `Showing a-b of N`；无结果输出 `No skills found.`。
- data：`{"total":N,"items":[...]}`，每个 item 含 `namespace`、`name`、`description`、`tags`、`activeVersion`、`latestVersion`、`owner`、`scope`、`downloadCount`、`modifyTime`。

```json
{"ok":true,"command":"search","data":{"total":1,"items":[{"namespace":"default","name":"pdf-tools","description":"PDF utilities","activeVersion":"1.0.0","downloadCount":42}]}}
```

### install

```
polaris-cli install <name> --version <v|latest> [--dir path] [--force]
```

- `--version` **必填**：具体版本或 `latest`（由 Registry 解析为当前 activeVersion；本地清单只记录具体版本）。缺失 → `INVALID_ARGUMENT`。
- 需要已登录。
- 本地已安装同 namespace + name + 同版本且文件未被修改、未加 `--force` → 不下载，`status` 为 `unchanged`。
- `--force`：覆盖本地修改，或接管被占用的目标目录。
- data：`{"namespace","name","version","requestedVersion","previousVersion","path","status":"installed|updated|unchanged","packageDigest"}`。

```json
{"ok":true,"command":"install","data":{"namespace":"default","name":"pdf-tools","version":"1.0.0","requestedVersion":"latest","previousVersion":"","path":"/home/me/.skills/pdf-tools","status":"installed","packageDigest":"..."}}
```

### list --installed

```
polaris-cli list --installed [--dir path]
```

- `--installed` 必须显式给出（否则 `INVALID_ARGUMENT`；当前只支持本地列表，远端列表请用 `search`）。
- **不需要登录、不访问网络。**
- 清单不存在时返回空列表（成功）。
- `status`：`ok`（与安装时一致）/ `modified`（本地文件被改动）/ `missing`（目录不存在）。
- data：`{"skillsDir":"...","items":[{namespace,name,version,path,installedAt,status}]}`。

```json
{"ok":true,"command":"list","data":{"skillsDir":"/home/me/.skills","items":[{"namespace":"default","name":"pdf-tools","version":"1.0.0","path":"/home/me/.skills/pdf-tools","installedAt":"2026-12-10T08:00:00Z","status":"ok"}]}}
```

### update

```
polaris-cli update <name>... | --all  [--version <v|latest>] [--dir path] [--force] [--dry-run]
```

- 必须给出 name 或 `--all`（二者互斥）；`--version` 仅在单个 name 时允许，默认 `latest`。
- 对每个目标：
  - 本地清单无记录 → 该项 `NOT_FOUND`；
  - 目标版本与本地相同且文件未修改 → `unchanged`；
  - 本地文件被修改且未加 `--force` → `skipped`（reason `locally modified`）；
  - 否则下载并安装 → `updated`。
- `--dry-run`：只解析版本不下载，status 为 `would-update` / `unchanged` / `skipped`。
- data：`{"items":[{name,namespace,fromVersion,toVersion,status,error?}]}`。
- 全部成功退出 0；单个目标失败直接返回该项错误码；多个目标中任一失败 → `PARTIAL_FAILURE`（退出码 1），同时输出逐项 data。

```json
{"ok":true,"command":"update","data":{"items":[{"name":"pdf-tools","namespace":"default","fromVersion":"1.0.0","toVersion":"1.1.0","status":"updated"}]}}
```

### uninstall

```
polaris-cli uninstall <name>... [--dir path] [--yes]
```

- 不需要登录。
- 交互模式下未加 `--yes` 会提示确认 `[y/N]`；非交互（或 `--json`）必须加 `--yes`，否则 `INVALID_ARGUMENT`。
- 只删除本地清单中记录的目录；无记录 → `NOT_FOUND`。
- data：`{"items":[{name,version,path}]}`。

```json
{"ok":true,"command":"uninstall","data":{"items":[{"name":"pdf-tools","version":"1.1.0","path":"/home/me/.skills/pdf-tools"}]}}
```

---

## JSON 输出

加 `--json` 时 stdout 只输出**一个** JSON 对象（以换行结尾），日志与提示仍写 stderr。

成功：

```json
{"ok":true,"command":"<command>","data":{...}}
```

失败：

```json
{"ok":false,"command":"<command>","error":{"code":"AUTH_FAILED","message":"...","sdkCode":"2007","hint":"..."}}
```

- `error.code`：稳定错误码，见下表；
- `error.sdkCode`：polaris-go 错误码（数字字符串），无则省略；
- `error.hint`：下一步建议，无则省略；
- 批量操作部分失败（`update`）时 `data` 与 `error` 同时出现。

### 退出码

| 退出码 | 错误码 | 含义 |
|---|---|---|
| 0 | — | 成功 |
| 1 | `INTERNAL` / `SERVER_ERROR` / `PARTIAL_FAILURE` | 未分类错误 / 服务端返回其它错误 / 批量操作部分失败 |
| 2 | `INVALID_ARGUMENT` | 参数错误（含非交互环境下需要输入或确认） |
| 3 | `NOT_LOGGED_IN` / `AUTH_FAILED` | 未登录（缺少地址或 Token）/ Token 无效或无权限 |
| 4 | `NOT_FOUND` | Skill/版本不存在或未发布，或本地未安装 |
| 5 | `NETWORK_ERROR` | 连接失败、超时 |
| 6 | `PACKAGE_INVALID` | 包不合法（SDK 校验失败、缺少 SKILL.md 等） |
| 7 | `CONFLICT` / `LOCKED` / `DISK_ERROR` | 目标目录被非本 CLI 管理的内容占用或跨 namespace 同名 / 另一个 polaris-cli 进程持有目录锁 / 本地文件读写失败 |

---

## 配置与环境变量

### 目录布局

```
~/.polaris-cli/                 配置目录（POLARIS_CLI_HOME 可覆盖），权限 0700
  config.yaml                  配置文件，权限 0600
  cache/                       SDK 下载缓存（SkillAPI.Install 的 CacheDir）
  sdk/{skill,backup,config}    SDK 持久化目录
  logs/                        SDK 日志
<skillsDir>/                   Agent 读取的 Skills 目录（默认 ~/.skills）
  <name>/SKILL.md ...
  .polaris-cli-manifest.json    本地安装清单
  .polaris-cli.lock             并发锁
```

### config.yaml

```yaml
version: 1
skillAddress: polaris.example.com:8094
discoverAddress: polaris.example.com:8091
token: "xxxx"          # 明文，依赖 0600 权限
namespace: default
skillsDir: ""          # 可选
# 可选超时，零值使用 SDK 默认（connect 1s / message 5s / download 30s）
# connectTimeout: 1s
# messageTimeout: 5s
# downloadTimeout: 30s
```

配置由 `polaris-cli login` 写入（原子写：临时文件 + rename）。若检测到配置文件权限宽于 0600，会在 stderr 告警。

### 环境变量

| 变量 | 说明 |
|---|---|
| `POLARIS_CLI_HOME` | 配置目录，默认 `~/.polaris-cli` |
| `POLARIS_CLI_TOKEN` | 北极星 Token，优先于配置文件 |
| `POLARIS_CLI_NAMESPACE` | 命名空间 |
| `POLARIS_CLI_SKILLS_DIR` | Skills 安装目录 |
| `POLARIS_CLI_SKILL_ADDR` | Skill gRPC 地址 `host:port` |
| `POLARIS_CLI_DISCOVER_ADDR` | 北极星 discover gRPC 地址 `host:port` |

### 优先级（高 → 低）

| 配置项 | 优先级 |
|---|---|
| 服务地址 | `--skill-addr` / `--discover-addr` > `POLARIS_CLI_SKILL_ADDR` / `POLARIS_CLI_DISCOVER_ADDR` > 配置文件 |
| Token | `POLARIS_CLI_TOKEN` > 配置文件（无命令行参数） |
| namespace | `--namespace` > `POLARIS_CLI_NAMESPACE` > 配置文件 > `default` |
| skillsDir | `--dir` > `POLARIS_CLI_SKILLS_DIR` > 配置文件 `skillsDir` > `~/.skills` |

---

## 安全说明

- **Token 存储**：Token 以明文保存在 `~/.polaris-cli/config.yaml`，依赖文件权限 0600 与目录权限 0700 保护；共享机器或 CI 中建议改用 `POLARIS_CLI_TOKEN` 环境变量（CI secret 注入），不落盘。
- **Token 不出现在输出中**：任何命令的 stdout/stderr、JSON 输出与安装清单都不包含 Token 原文；`login` 只显示后 4 位。
- **不提供 `--token` 参数**：避免 Token 进入 shell 历史与 `ps` 进程列表；请使用 `--token-stdin` 或 `POLARIS_CLI_TOKEN`。
- **gRPC 明文传输**：当前 polaris-go SDK 与 Skill 服务之间为明文 gRPC（insecure），Token 随请求 metadata 发送。生产环境请仅在**内网**使用，或在服务端前部署 **TLS 网关**。
- **包完整性**：下载包由 SDK 校验并解压；CLI 安装时拒绝符号链接、非常规文件与路径穿越，并以原子方式替换目录，失败自动回滚。

---

## 从源码构建

需要 Go 1.24.x：

```bash
make build      # 输出 ./dist/polaris-cli（注入版本信息）
make test       # go test -race ./...
make lint       # gofmt + go vet + golangci-lint（未安装时跳过）
make snapshot   # goreleaser build --snapshot --clean（需要 goreleaser）
make cross      # 不依赖 goreleaser，交叉编译 6 个平台到 dist/
make clean
```

发布：推送 `v*` tag 后由 GitHub Actions 运行 goreleaser，生成各平台压缩包与 `checksums.txt` 并发布到 GitHub Release。
