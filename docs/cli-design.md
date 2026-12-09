# AI Registry CLI 方案设计（v0.1 草案）

> 对应需求：【产品需求】低代码 Agent 的 Skill 动态管理：支持 CLI 分发 Skill（TAPD 1020373952139508679，迭代 2.2.2）
> 对应矩阵：《AI Registry 客户端支持矩阵》Skill 管理相关行
> 状态：待评审

---

## 1. 背景与目标

低代码 / 成品 Agent（CodeBuddy、WorkBuddy 等）运行时代码不可改，无法集成 SDK，但仍需要从 Registry 拿到 Skill。现状是人工 `curl` 下载压缩包再解压，导致版本失控、无法追溯、无法把「已上线且过审」的门禁带到端侧。

CLI 的定位是**一个无状态的包分发与本地版本管理工具**：

- 不常驻、不连长连接、不接管 Agent Runtime；
- 只保证「目标目录里的内容是某个确定版本、校验通过、可追溯」；
- 谁触发加载、何时重新加载，由 Agent Runtime 自己决定。

一句话目标：**Agent 用一条命令，把 Registry 上某个指定版本的 Skill 安全地装进它自己能读到的目录，并且事后查得到装了什么。**

## 2. 范围

### 2.1 本期（P0）

| # | 能力 | 归属 |
|---|------|------|
| C1 | CLI 交付、`login`、全局参数、非交互模式 | CLI |
| C2 | `search` 按关键词 / Tags / 命名空间检索，`--json` | CLI + 检索接口 |
| C3 | `install` 按 Skill + 具体版本安装，包校验、原子替换 | CLI |
| C4 | `list --installed`、`update`、`uninstall`，本地清单 | CLI |
| C5 | 凭证：云 AK/SK（含 STS 临时凭证）签名，命名空间权限 | CLI + 服务端 |
| C6 | 审核 / 上下线门禁：默认只装已上线且过审版本 | 服务端 + CLI 判断 |
| C7 | 操作审计：install / update / uninstall 进事件中心 | 服务端 |
| C8 | 控制台 Skill 详情页「CLI 分发」命令速查 + 临时凭证签发 + 安装统计 | 控制台 |
| C9 | 接入文档 + 一份 Agent 可运行示例 | 文档 |

### 2.2 不做（本期明确排除）

| 不做 | 原因 |
|------|------|
| Skill 上传 / 提交审核 / 发布 / 上下线 | 写操作走控制台与 OpenAPI；CLI 本期只消费 |
| SkillHub 公共市场的浏览、上架、下架 | 与「按权限检索安装」是两件事，接入范围待确认 |
| 语义检索 | 先做关键词 + Tags，语义检索放 P1 |
| 依赖解析、语义化版本区间（`^1.2`） | Skill 之间没有依赖模型，只接受精确版本 |
| 常驻同步 / 订阅推送 / Webhook | 与「CLI 不常驻」的定位冲突，放 P2 |
| Agent 热加载、会话刷新、心跳上报 | Agent Runtime 职责 |
| `published / mounted / names` 多来源合并规则 | 属于 SDK 自动加载语义，CLI 由调用方显式指定来源与版本 |
| Agent 注册、A2A 调用、MCP 连接池 / Tool 调用 | 运行时能力，不是分发能力（矩阵中长期可增加只读目录查询，另立需求） |

## 3. 关键设计决策

| # | 决策 | 理由 |
|---|------|------|
| D1 | **单二进制（Go）**，同时提供 npm 包作为分发外壳 | 无运行时依赖，能在 TCS 私有化、离线、跳板机环境直接跑；Agent 环境不保证有 Node/Python。npm 仅是安装渠道，不是实现 |
| D2 | **命令用 `registry skill <verb>` 两级结构**，同时保留 PRD 里的 `search_skill` / `install_skill` 作为别名 | PRD 里 `search_skill`、`install_skill` 是下划线，`list/update/uninstall` 是短横线风格，混用会长期困扰文档与 Agent 提示词。别名保证已写好的提示词不失效 |
| D3 | **`login` 不等于「登录换 Token」**，它只做「配置 + 校验凭证」 | 鉴权走云 AK/SK 签名，没有会话 Token。PRD 里的 `--token` 参数改为 `--credential-file` / 环境变量来源 |
| D4 | **签名为可插拔 `Signer`**：`cam`（腾讯云 API 3.0 TC3-HMAC-SHA256）为默认，另有 `static-token`、`none` | 私有化/内网可能不接 CAM；抽象后不用改命令层 |
| D5 | **包体走对象存储直链下载**，不经 API 网关转发 | API 只返回短时效预签名 URL + checksum；大包不占网关带宽，也避免长连接超时 |
| D6 | **安装到 Agent 自己的 skills 目录，不引入版本子目录** | Agent 按目录名发现 Skill；版本信息进清单与缓存，不改变目录结构 |
| D7 | **只按精确版本安装，显式拒绝 `latest` 跟随** | 端侧要可复现、可回滚；「生效版本」只影响不指定版本的其它下载方 |
| D8 | **默认非交互**：stdin 非 TTY 时任何需要确认的动作都以明确错误退出 | Agent 调用不能卡在提示符上 |
| D9 | **默认零密钥落盘**：配置里只存凭证来源，不存 `SecretKey` | 密钥泄漏面最小化；确实要存时走独立 0600 文件 |

## 4. 整体架构

```
┌────────────────────────── Agent Runtime ──────────────────────────┐
│  加载 <skills-dir>/*/SKILL.md（发现机制由 Runtime 决定）            │
└───────────────▲───────────────────────────────────────────────────┘
                │ 文件写入
┌───────────────┴───────────────────────────────────────────────────┐
│                         registry CLI                              │
│  ┌────────────┐ ┌───────────┐ ┌──────────┐ ┌────────┐ ┌────────┐  │
│  │ command    │ │ config    │ │ auth     │ │ remote │ │ local  │  │
│  │ layer      │→│ (profile) │→│ (Signer) │→│ client │→│ store  │  │
│  └────────────┘ └───────────┘ └──────────┘ └───┬────┘ └────────┘  │
│                                               │        manifest   │
└───────────────────────────────────────────────┼───────────────────┘
                                                │ HTTPS + TC3 签名
                        ┌───────────────────────▼────────────────────┐
                        │  AI Registry OpenAPI（airegistry.<region>）│
                        │  DescribeSkills / DescribeSkillVersions /  │
                        │  DescribeSkillPackage                      │
                        └───────┬──────────────────────┬─────────────┘
                                │ 鉴权、审核、权限   │ 签发短时效 URL
                        ┌───────▼──────┐      ┌────────▼─────────┐
                        │ CAM / 鉴权   │      │ COS / 包存储     │
                        └──────────────┘      └──────────────────┘
```

分层职责：

| 层 | 职责 | 不做什么 |
|---|---|---|
| command | 参数解析、输出格式、退出码 | 不拼 HTTP、不碰文件系统语义 |
| config | profile 读写、优先级合并、权限位校验 | 不存明文密钥（除非显式指定） |
| auth | 凭证解析、签名、STS 刷新 | 不做重试策略 |
| remote | 请求构造、重试、错误码映射、下载 | 不做包校验 |
| local | 锁、解包、校验、原子替换、清单 | 不做网络请求 |

## 5. 认证与凭证

### 5.1 模式

```yaml
auth:
  mode: cam            # cam | static-token | none
```

- **cam（默认）**：腾讯云 API 3.0 签名，`TC3-HMAC-SHA256`。请求头 `Authorization`、`X-TC-Action`、`X-TC-Version`、`X-TC-Timestamp`、`X-TC-Region`，临时凭证额外带 `X-TC-Token`。
- **static-token**：内网网关场景，`Authorization: Bearer <token>`。
- **none**：仅允许在显式 `--insecure-auth` 下使用，并对每次命令打印告警。

### 5.2 凭证来源优先级（高 → 低）

1. 命令行参数 `--secret-id/--secret-key/--token-value`（**仅排障用**，会出现在 `ps`，命令启动即打印警告）
2. 环境变量 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY`、`TENCENTCLOUD_TOKEN`（**Agent 场景推荐**，由部署环境注入）
3. `--credential-file` 指定的文件（INI 或 JSON，权限必须是 0600，否则拒绝读取）
4. profile 中 `credentialSource` 指向的文件
5. 实例角色 / CAM 角色（CVM、TKE 环境走元数据，零配置）
6. 未找到 → `AUTH_MISSING_CREDENTIAL`，错误信息里给出三种配置方式

### 5.3 STS 临时凭证

- 检测到 `TENCENTCLOUD_TOKEN` 存在时，自动按临时凭证签名，`SecretId/SecretKey` 使用 `TmpSecretId/TmpSecretKey`。
- 凭证自带 `expiredTime`（来自凭证文件或控制台签发响应）。到期前 **5 分钟** 触发刷新；`cam` 模式下返回 401/`AuthFailure.TokenExpired` 时强制刷新并重试一次。
- 刷新来源：`--credential-file` 重新读取；若来源是元数据则重新调用元数据；若来源是控制台签发的一次性凭证，则直接报错 `AUTH_TOKEN_EXPIRED` 并提示重新签发（不内置长期密钥去换）。

### 5.4 权限模型

- 身份 → CAM 子账号 / 角色；资源 → `namespace` + `skill`，动作 → `search` / `download`。
- CLI 只负责签名与传递 `--namespace`，**命名空间边界必须由服务端校验**，不能信任客户端参数。
- 跨命名空间返回 403，且响应体不带 Skill 名称、版本等元信息（避免探测）。

### 5.5 为什么不用长期 Token

端侧 Agent 环境一旦泄漏长期密钥，等于把整个命名空间的 Skill 分发权限交出去。因此：

- CLI 不内置「用户名密码换 Token」；
- 控制台签发的是**一套 STS 临时凭证**（`TmpSecretId` + `TmpSecretKey` + `Token` + `ExpiredTime`），不是单值 Token；
- 推荐 TTL 1 小时，绑定单命名空间、仅 search/download 两个动作。

## 6. 命令规范

### 6.1 全局参数

| 参数 | 说明 |
|---|---|
| `--profile <name>` | 加载 `~/.airegistry/<name>.yaml`，默认 `default` |
| `--endpoint <url>` | 覆盖 API Endpoint（私有化必用） |
| `--region <region>` | 覆盖地域 |
| `--namespace <ns>` | 覆盖命名空间 |
| `--json` | 结构化输出（stdout 单个 JSON 对象） |
| `--quiet` | 只输出关键结果 |
| `--no-color` | 关闭颜色（自动检测 `NO_COLOR`、非 TTY） |
| `--timeout <dur>` | 单请求超时，默认 30s；下载单独 300s |
| `--verbose` | 调试日志到 stderr，**不打印密钥** |
| `--version` / `--help` | 版本、帮助 |

### 6.2 命令清单

#### `registry login`

配置连接与凭证来源，并做一次连通性 + 鉴权校验。

```bash
registry login \
  --endpoint https://airegistry.tencentcloudapi.com \
  --region ap-guangzhou \
  --namespace Production \
  --profile default
# 凭证从环境变量或 credential-file 读取，不在此处输入 SecretKey
```

| 参数 | 必填 | 说明 |
|---|---|---|
| `--endpoint` | 是（私有化） | API 地址 |
| `--region` | 是 | 地域 |
| `--namespace` | 否 | 默认命名空间；不填则每次命令显式传 |
| `--credential-file` | 否 | 凭证文件路径 |
| `--auth-mode` | 否 | `cam` / `static-token` / `none` |
| `--insecure` | 否 | 跳过 TLS 校验（仅自签证书私有化，打印告警） |

行为：

1. 写入 profile（0600），字段见 8.1；
2. 调用 `DescribeSkillNamespaces`（轻量只读）验证凭证与命名空间可达；
3. 成功输出 `{"ok":true,"identity":"qcs::cam::uin/xxx:subaccount/yyy","namespace":"Production"}`；
4. 失败按错误码退出，**不保存不可用的配置**。

`registry logout --profile <name>`：删除 profile 中的凭证引用（不删缓存与已装 Skill）。

#### `registry skill search`

```bash
registry skill search "TAPD 需求查询" --scope mine --tags tapd,query --limit 20 --json
registry search_skill "TAPD" --json          # PRD 别名
```

| 参数 | 说明 |
|---|---|
| `<keyword>` | 位置参数，可选；为空则按其它条件列 |
| `--tags a,b` | 业务标签过滤，AND 语义 |
| `--scope mine\|hub` | `mine` 默认（当前命名空间有权限的 Skill）；`hub` 待接入范围确认 |
| `--namespace` | 覆盖命名空间 |
| `--limit` / `--page` | 分页，默认 20 / 1，上限 100 |
| `--json` | 机器可读 |

输出（`--json`）：

```json
{
  "schemaVersion": 1,
  "total": 2,
  "page": 1,
  "items": [
    {
      "skillId": "sk-tapd001",
      "name": "tapd-requirement-query",
      "displayName": "TAPD 需求查询",
      "description": "按迭代/负责人查询 TAPD 需求",
      "namespace": "Production",
      "tags": ["tapd", "query"],
      "owner": "raywchen",
      "updatedAt": "2026-11-28T10:12:00Z",
      "versions": [
        {"version": "1.2.0", "onlineStatus": "online", "auditStatus": "approved", "publishedAt": "2026-11-20T02:00:00Z", "sizeBytes": 18342},
        {"version": "1.3.0", "onlineStatus": "online", "auditStatus": "pending", "publishedAt": "2026-11-27T09:00:00Z", "sizeBytes": 19001}
      ]
    }
  ]
}
```

要点：**每个版本都带 `onlineStatus` 与 `auditStatus`**，Agent 不需要再查一次才能判断能不能装。无结果时返回 `total:0` 且 `hint` 字段给出放宽条件的建议，不以非零退出。

#### `registry skill install`

```bash
registry skill install sk-tapd001 --version 1.2.0
registry skill install tapd-requirement-query --version 1.2.0 --dir ~/.codebuddy/skills
registry install_skill sk-tapd001 --version 1.2.0     # PRD 别名
```

| 参数 | 必填 | 说明 |
|---|---|---|
| `<skill>` | 是 | Skill ID 或名称；名称在同一命名空间内必须唯一，否则要求用 ID |
| `--version` | **是** | 精确版本；给 `latest` 直接报错 `VERSION_REQUIRED` |
| `--dir` | 否 | 目标 skills 目录；优先级 `--dir` > profile `skillsDir` > 运行时约定默认 |
| `--allow-unaudited` | 否 | 允许安装「已上线但未过审」版本，必须同时打印风险提示 |
| `--force` | 否 | 目标目录已存在同名非本 CLI 托管的 Skill 时覆盖 |
| `--offline` | 否 | 只允许命中本地缓存，不发起网络请求 |

门禁顺序（任一不满足即失败，**先判后下**，避免白下载）：

1. 版本存在且未删除；
2. `onlineStatus == online`；
3. `auditStatus == approved`，否则需要 `--allow-unaudited`；
4. 当前凭证对该命名空间 + Skill 有 download 权限；
5. 目标目录可写、无同名冲突（或 `--force`）。

输出：

```json
{
  "schemaVersion": 1,
  "status": "installed",
  "skillId": "sk-tapd001",
  "name": "tapd-requirement-query",
  "version": "1.2.0",
  "namespace": "Production",
  "path": "/Users/x/.codebuddy/skills/tapd-requirement-query",
  "sha256": "9f2c...",
  "auditStatus": "approved",
  "fileCount": 7,
  "bytes": 18342,
  "replacedVersion": "1.1.0"
}
```

`status` 取值：`installed` / `already-installed`（同版本、校验一致，未联网）/ `updated`。

#### `registry skill list --installed`

```bash
registry skill list --installed --json
registry list --installed          # PRD 别名
```

```json
{
  "schemaVersion": 1,
  "skillsDir": "/Users/x/.codebuddy/skills",
  "items": [
    {
      "skillId": "sk-tapd001",
      "name": "tapd-requirement-query",
      "version": "1.2.0",
      "namespace": "Production",
      "region": "ap-guangzhou",
      "auditStatus": "approved",
      "installedAt": "2026-12-01T08:00:00Z",
      "sha256": "9f2c...",
      "integrity": "ok",
      "filesModified": false
    }
  ]
}
```

`integrity` = `ok` / `modified`（本地文件被改过，按清单记录的文件哈希比对）/ `missing`（目录被手工删除）。`--installed` 缺省时**不列远端**，避免歧义；要在同一个命令里看远端，用 `search`。

#### `registry skill update`

```bash
registry skill update sk-tapd001 --version 1.3.0
registry update sk-tapd001 --version 1.3.0   # PRD 别名
```

- 语义与 `install` 相同（本期没有「自动找最新版本」，`--version` 必填），差异在输出与前置检查：
- 若本地版本 == 目标版本 → `status: "up-to-date"`，退出码 0；
- 若本地目录有本地改动（`filesModified: true`）→ 拒绝，除非 `--force`，并提示先 `--diff` 查看（`--diff` 本期只输出改动文件列表）；
- 安装失败保留旧版本，输出 `status: "failed-kept-old-version"`，退出码非 0。

#### `registry skill uninstall`

```bash
registry skill uninstall sk-tapd001
registry uninstall sk-tapd001 --yes          # 非 TTY 下必须带 --yes
```

- 删除 `<skills-dir>/<name>/` 并更新清单；
- **纯本地操作，不请求网络**；离线可用；
- 审计事件在下次联网命令时补报（见 11.2）；
- 若目录被外部修改，仍删除，但输出 `warning: local files were modified`。

### 6.3 退出码

| 码 | 含义 |
|---|---|
| 0 | 成功（含 `already-installed`、`up-to-date`） |
| 2 | 参数错误 / 用法错误 |
| 3 | 认证失败（缺凭证、签名错、过期） |
| 4 | 权限或策略拒绝（403、跨命名空间、未过审） |
| 5 | 资源不存在或状态不允许（版本不存在、已删除、已下线） |
| 6 | 网络 / 超时 / 服务端 5xx |
| 7 | 本地 IO（锁超时、磁盘满、清单损坏） |
| 8 | 完整性校验失败（checksum、ZIP 结构） |

`--json` 时失败也输出单个 JSON 对象到 **stdout**（stderr 只放人类可读摘要），便于 Agent 统一解析：

```json
{"schemaVersion":1,"ok":false,"error":{"code":"AUDIT_REQUIRED","message":"version 1.3.0 is online but not approved by security review","hint":"re-run with --allow-unaudited to accept the risk"}}
```

## 7. 服务端接口约定

CLI 依赖三个只读 Action（命名待后端确认）：

| Action | 用途 | 关键入参 | 关键出参 |
|---|---|---|---|
| `DescribeSkillNamespaces` | `login` 校验 | — | 命名空间列表、身份标识 |
| `DescribeSkills` | 搜索 | `Keyword`、`Tags[]`、`Namespace`、`Scope`、`Limit`、`Offset` | Skill 列表 + 每个版本的 `OnlineStatus` / `AuditStatus` |
| `DescribeSkillVersions` | 安装前门禁 | `Namespace`、`SkillId` | 版本、状态、`Sha256`、`SizeBytes`、`PackageUrl`、`PackageUrlExpireAt` |
| `DescribeSkillPackage` | 取包 | `Namespace`、`SkillId`、`Version` | `Url`（预签名，TTL ≤ 10min）、`Sha256`、`SizeBytes`、`ExpiresAt` |

约定：

- 所有 Action 走 POST + JSON，`Content-Type: application/json; charset=utf-8`；
- 响应带 `X-Client-Source: airegistry-cli/<ver>` 供后端标记来源，但**审计主体必须取自签名身份**，不能取自 header；
- `Artifact` 直链必须是对象存储预签名 URL，支持 HTTP Range（为后续断点续传留口）；
- 分页用 `Offset/Limit`，返回 `TotalCount`；单页上限 100。

## 8. 本地布局与清单

### 8.1 配置

`~/.airegistry/config.yaml`（权限 0600；Windows 用 ACL 限制当前用户）：

```yaml
version: 1
defaultProfile: default
profiles:
  default:
    endpoint: https://airegistry.tencentcloudapi.com
    region: ap-guangzhou
    namespace: Production
    auth:
      mode: cam
      credentialFile: ""        # 空表示走环境变量 / 实例角色
    skillsDir: ""               # 空表示按运行时约定默认
    tls:
      insecure: false
```

**不存 SecretKey。** 如确有需要，只能通过 `credentialFile` 指向独立文件，且 CLI 启动时校验权限位。

优先级：命令行 > `--profile` 指定文件 > `AIREGISTRY_*` 环境变量 > 默认值。

| 环境变量 | 对应 |
|---|---|
| `AIREGISTRY_ENDPOINT` / `AIREGISTRY_REGION` / `AIREGISTRY_NAMESPACE` | 连接 |
| `AIREGISTRY_SKILLS_DIR` | 目标目录 |
| `TENCENTCLOUD_SECRET_ID` / `_SECRET_KEY` / `_TOKEN` | 凭证 |
| `HTTPS_PROXY` / `NO_PROXY` | 代理 |

### 8.2 目录

```
<skills-dir>/                          # Agent 读取目录，由 --dir 指定
  tapd-requirement-query/
    SKILL.md
    prompts/...
  .registry-manifest.json              # CLI 维护，0600
  .registry.lock                       # 安装锁

~/.airegistry/                         # CLI 自身状态，与 Agent 目录解耦
  config.yaml
  cache/<sha256>.zip                   # 内容寻址的包缓存，离线重放/回滚用
  cache/index.json                     # sha256 → {skillId, version, namespace, size}
  logs/registry.log                    # 轮转，默认不记密钥
  audit/queue.jsonl                    # 离线待补报的审计事件
```

设计取舍：缓存与清单**放在 Agent 目录旁**（`.registry-manifest.json`）而不是只放 `~/.airegistry`，这样同一台机器上多个 Agent 目录各自独立，且拷贝目录时清单跟着走；缓存放 `~/.airegistry` 是因为它可能很大且可重建。

### 8.3 清单 Schema

```json
{
  "version": 1,
  "skillsDir": "/Users/x/.codebuddy/skills",
  "updatedAt": "2026-12-01T08:00:00Z",
  "skills": {
    "tapd-requirement-query": {
      "skillId": "sk-tapd001",
      "version": "1.2.0",
      "namespace": "Production",
      "region": "ap-guangzhou",
      "endpoint": "https://airegistry.tencentcloudapi.com",
      "auditStatus": "approved",
      "sha256": "9f2c...",
      "installedAt": "2026-12-01T08:00:00Z",
      "installedBy": "qcs::cam::uin/xxx:subaccount/yyy",
      "cliVersion": "0.1.0",
      "files": [
        {"path": "SKILL.md", "size": 2311, "sha256": "aa11..."},
        {"path": "prompts/main.md", "size": 890, "sha256": "bb22..."}
      ]
    }
  }
}
```

- 主键用**目录名**（Agent 的发现单位），`skillId` 作为稳定标识参与权限与审计；
- `files[]` 是全量文件哈希，用于 `integrity: modified` 检测与幂等校验；
- 清单损坏时：备份为 `.registry-manifest.json.corrupt-<ts>`，扫描目录重建（只恢复目录名与 `SKILL.md` 能解析出的字段），并提示 `MANIFEST_REBUILT`。

## 9. 安装流程

### 9.1 主流程

```
1  解析配置与凭证
2  preflight：目标目录存在/可写、磁盘余量 ≥ 包大小 × 3
3  取锁 <skills-dir>/.registry.lock（flock / LockFileEx，超时 30s）
4  读取清单；若同名同版本且 sha256 与文件哈希全一致 → already-installed，退出
5  解析 Skill + 版本（名称 → ID；ID 校验）
6  DescribeSkillVersions：判存在 / 上线 / 过审 / 权限 / 拿 sha256 与 size
7  缓存命中 sha256 → 跳过下载；否则 DescribeSkillPackage 取短链
8  下载到 <cache>/tmp/<uuid>.part，边下边算 sha256，带 3 次指数退避重试
9  校验 size 与 sha256；不符 → CHECKSUM_MISMATCH，删除临时文件，不动本地
10 移入 <cache>/<sha256>.zip（原子 rename）
11 解包到 <skills-dir>/.tmp/<uuid>/，逐条做 ZIP 安全检查（见 10）
12 写清单前替换：旧目录 → .tmp/<uuid>.old；新目录 → <name>；失败则回滚
13 原子写清单（tmp → fsync → rename）
14 释放锁
15 审计事件入队 / 上报
```

### 9.2 原子性与失败矩阵

| 失败点 | 本地状态 | 结果 |
|---|---|---|
| 3 拿不到锁 | 不变 | `LOCK_TIMEOUT` (exit 7) |
| 6 门禁不过 | 不变 | exit 4/5，**不下载** |
| 8 下载中断 | 缓存留 `.part` 清理 | `NETWORK` (exit 6) |
| 9 校验失败 | 不变 | `CHECKSUM_MISMATCH` (exit 8) |
| 11 结构非法 | 临时目录清空，旧目录不动 | `PACKAGE_INVALID` (exit 8) |
| 12 rename 中途失败 | 回滚到旧目录 | `LOCAL_IO` (exit 7) |
| 13 清单写失败 | 目录已换新但清单旧 | 退出非 0，下次命令以目录为准做修复并提示 |

关键：**任何失败都不能让已安装版本不可用**。因此「先解到临时目录 → rename 切换」是硬要求，不做原地覆盖（这也是与 Nacos `ExtractSkillZip` 的差异点，它直接覆盖，失败会留半成品）。

### 9.3 幂等与离线

- **幂等**：同 Skill + 同版本重复安装，命中清单与文件哈希后**不发任何请求**，返回 `already-installed`；
- **离线重放**：`--offline` 时只用缓存 + 清单，行为与首次一致（除无法感知远端下线）；
- **并发**：同一 skills 目录安装串行化（文件锁）；不同目录互不影响。锁文件写 `pid` + `startedAt`，超过 10 分钟的锁视为陈旧并可抢占，同时打印告警。

### 9.4 目录命名

- 安装目录名 = Skill 的 `name`（`^[a-z0-9][a-z0-9-]{0,62}$`），与 `SKILL.md` frontmatter `name` 必须一致，否则 `PACKAGE_INVALID`；
- 大小写冲突（macOS 默认大小写不敏感）按规范化后比较，冲突直接拒绝；
- 目标已存在但**不在清单里**（别人手工放的）→ 默认拒绝，提示加 `--force`，避免误删人工维护的 Skill。

## 10. ZIP 包校验规则

| 规则 | 阈值 / 处理 |
|---|---|
| 路径穿越 | 任何 entry 含 `..`、以 `/` 开头、Windows 盘符或 UNC → 拒绝 |
| 链接与特殊类型 | symlink / hardlink / device / FIFO → 拒绝 |
| 重复项 | 大小写折叠后重名 → 拒绝 |
| 项数上限 | 默认 5000，超限拒绝 |
| 单文件大小 | 默认 20 MiB |
| 解压总大小 | 默认 200 MiB（防压缩炸弹，按实际写出字节计数，不信 entry 声明） |
| 压缩比 | 单文件 > 200:1 且 > 1 MiB 时告警并拒绝 |
| 根结构 | 要么根目录直接有 `SKILL.md`，要么只有一个顶层目录且其下有 `SKILL.md`；后者解包时剥掉一层 |
| 权限位 | 统一 0644 / 目录 0755，忽略包内权限（避免 0777） |
| 文件名 | 拒绝控制字符、`:`、`*`、`?`、`"`、`<`、`>`、`|`（Windows 兼容）；路径长度按平台上限校验 |
| 签名（P1） | 若服务端提供 JWS / sigstore 签名，可选校验；本期只做 sha256 + 结构校验 |

所有校验在**解包过程中**逐条执行，不是先解完再扫，避免磁盘被写满。

## 11. 可观测与审计

### 11.1 客户端指标（best-effort）

每个命令结束上报一条：`command`、`cliVersion`、`os/arch`、`durationMs`、`result`、`errorCode`、`skillId`、`version`、`namespace`、`region`、`retryCount`、`cacheHit`、`bytes`。

- 异步批量，失败静默（不阻塞主流程，最多在 `--verbose` 打印）；
- 不采集：凭证、完整文件路径（只上报路径的 sha256 前 8 位用于问题定位）、Skill 内容。

### 11.2 审计事件

`install` / `update` / `uninstall` 生成事件：`{action, skillId, version, namespace, actor, clientSource, occurredAt, result, fromVersion}`。上报策略：

1. 服务端在同一 Action 的响应里记录也可，但**不依赖客户端自报**作为唯一来源——以服务端签名身份 + Action 审计为准；
2. CLI 侧只补报**无法在服务端产生日志的动作**：`uninstall`（纯本地）与 `--offline` 安装；
3. 补报走 `audit/queue.jsonl`，下次联网命令批量提交，成功后清空，最多保留 7 天。

## 12. 控制台配套（F7）

不新增菜单、不新建页面，只在既有 Skill 管理页与详情页补充：

| 位置 | 内容 |
|---|---|
| Skill 详情页 · 「CLI 分发」卡片 | 按当前命名空间生成可复制命令：`registry skill install <id> --version <ver>`；版本下拉切换 |
| 同上 · 凭证 | 「生成临时凭证」按钮：选 TTL（1h/4h/8h）→ 返回 `TmpSecretId` / `TmpSecretKey` / `Token` / `ExpiredTime`，**只展示一次**，提供「复制为环境变量」片段 |
| 同上 · 统计 | 近 7 天 CLI 安装次数、按版本分布、最近安装时间与安装者（脱敏） |
| 列表页 | 卡片增加「CLI 安装」小标识（有 CLI 安装记录时显示），不做新筛选项 |

## 13. 兼容性与工程约束

| 项 | 约束 |
|---|---|
| 平台 | macOS（arm64/x64）、Linux（x64/arm64）、Windows（x64）；CI 三平台构建 |
| 后端兼容 | CLI 支持服务端版本 N 与 N-1 的 minor；`--json` 输出带 `schemaVersion`，新增字段不破坏旧消费方 |
| 私有化（TCS） | `--endpoint` 自定义、自签证书 `--insecure`、离线安装（不校验远程更新）、无外网时禁用指标上报 |
| 代理 | 尊重 `HTTPS_PROXY` / `NO_PROXY`；对象存储直链同样走代理 |
| 超时 | API 30s；下载连接 30s、总时长 300s（大包可通过 `--timeout` 放宽） |
| 重试 | 仅对网络错误、429、5xx 重试，3 次，指数退避 + 抖动（200ms/600ms/1.8s）；4xx 不重试 |
| 依赖 | 无 CGO；< 20 MB 二进制；签名优先复用官方 `tencentcloud-sdk-go` 的 common 包，锁定版本 |
| 安全 | 不落盘密钥；日志脱敏 `SecretId` 前 8 位 + `...`；`--insecure` 必须显式且每次告警 |

## 14. 测试策略

| 层次 | 覆盖 |
|---|---|
| 单元 | 签名（用官方文档测试向量校验 `Authorization` 逐字节一致）、凭证优先级、ZIP 校验器（每类恶意包一个 fixture：穿越、symlink、炸弹、大小写重名、双根目录）、清单读写与损坏恢复、锁与并发 |
| 集成 | mock 服务端：门禁组合（在线/离线/已删除/未过审/跨命名空间）、429 与 5xx 重试、预签名 URL 过期重取 |
| 端到端 | 真机装一个 3 版本 Skill：1.1.0 → 1.2.0 → 回滚 1.1.0；中途 kill -9 后目录仍可用；断网 `--offline` 重放；Windows 路径与锁 |
| 兼容 | 老版本服务端不返回 `AuditStatus` 时的降级（按未过审处理并提示） |
| 破坏性 | 手工改 SKILL.md → `integrity: modified`；清单删除后重建；并发两个 install |

## 15. 里程碑

| 阶段 | 内容 | 出口标准 |
|---|---|---|
| M1（1 周） | 骨架、config/profile、`login`、Signer、错误码框架 | `login` 在真环境校验通过；单测覆盖签名 |
| M2（1.5 周） | `search`、`install`（下载 + 校验 + 原子替换 + 清单） | 门禁 5 种组合全部按预期；中断不破坏旧版本 |
| M3（1 周） | `list`、`update`、`uninstall`、锁、离线与幂等 | 端到端回滚用例通过；并发安装不写坏 |
| M4（0.5 周） | 审计队列、指标、日志脱敏、控制台命令速查 | 审计可查；`--json` schema 冻结 |
| M5（0.5 周） | 三平台构建、私有化验证、接入文档 + Agent 示例 | TCS 环境跑通；文档含可复制示例 |

## 16. 待确认

| # | 问题 | 影响 | 建议 |
|---|---|---|---|
| Q1 | 搜索/下载的云 API 产品名、Action、`Version` 日期 | 直接阻塞联调 | 后端给出接口表后冻结 7 节的出参字段 |
| Q2 | CAM 能否按 `namespace` 授权；不能的话服务端如何补校验 | 决定权限边界 | 服务端强制校验，CLI 参数仅作提示 |
| Q3 | 包体是否走 COS 预签名直链 | 决定下载实现与私有化方案 | 走直链；私有化给内网存储地址 |
| Q4 | 公共 SkillHub 的 `--scope hub` 是否进本期 | 影响 F2 验收范围 | 先按「可检索、可安装、只读」实现，接入范围单独确认 |
| Q5 | Agent 各自默认 skills 目录约定 | 决定 `--dir` 默认值 | 首版不猜：未配置时要求显式 `--dir`，文档给三种 Agent 的路径 |
| Q6 | CLI 名称与发布渠道 | 影响安装脚本与文档 | 暂用 `registry`；npm 包名与二进制名待定 |
| Q7 | 临时凭证 TTL 与刷新方式 | 影响长任务稳定性 | 1h + 到期前 5 分钟刷新；不可刷新的场景要求重新签发 |

## 17. 风险

| 风险 | 影响 | 缓解 |
|---|---|---|
| 端侧凭证泄漏 | 全命名空间 Skill 可被下载 | 只用 STS 短期凭证 + 最小动作；支持按命名空间收紧 |
| 目标目录被 Agent 自己改写 | 清单与实际不一致 | `integrity` 检测 + 重建流程；不主动删除用户文件 |
| Windows 原子 rename 语义差异 | 替换中途失败 | 同卷临时目录 + 重试；失败回滚并保留旧目录 |
| 包格式与 SDK 加载器不一致 | 装上了但 Agent 读不到 | 以 `SKILL.md` frontmatter 校验为准；提供 `registry skill verify <name>` 自检 |
| 服务端门禁字段缺失（老版本） | 误装未过审版本 | 缺字段按「未过审」处理，要求显式 `--allow-unaudited` |

---

## 附：与 Nacos CLI 的取舍对照

| 维度 | Nacos CLI | 本方案 | 原因 |
|---|---|---|---|
| 认证 | 用户名密码 / 阿里云 AK-SK / STS / Bearer | 云 AK/SK（含 STS）+ 可插拔 Signer | 对接腾讯云 CAM |
| 配置 | profile YAML，密钥 AES-GCM 加密落盘 | profile 只存凭证来源，不存密钥 | 端侧减少泄漏面 |
| 下载 | 直接覆盖解压，无校验、非原子 | 临时目录 + 校验 + rename 原子替换 | 失败不能破坏已装版本 |
| 版本 | `version` 可选，缺省 `latest` | `--version` 必填 | 端侧可复现、可回滚 |
| 本地清单 | `skills-lock.json` | `.registry-manifest.json`（含逐文件哈希） | 支持篡改检测与离线幂等 |
| 上传/发布 | 支持完整生命周期 | 本期不做 | 写操作走控制台，缩小攻击面 |
| 常驻同步 | `skill-sync` | 不做 | 与「不常驻」定位冲突 |
