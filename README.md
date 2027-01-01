# Aegiss

[English](README_EN.md) · [版本说明 (v1.2.0)](CHANGELOG.md) · [文档索引](docs/README.md) · [部署手册](docs/Aegiss/15-Deployment.md) · [参与贡献](CONTRIBUTING.md) · [安全策略](SECURITY.md)

Aegiss 是个人自托管的任务工作台。按领域管理单次与长期持续任务，在会话中跟踪 Planner 和 Worker 的工作，核对目标、证据和交付文件。前端静态导出并内嵌于单个可执行文件，默认以最小权限与加密存储设计运行。

## 核心能力

按领域管理任务、对话、成果和记忆。侧栏进入「任务」「独立对话」「成果库」和「长期记忆与知识图」。

![任务列表](assets/readme/zh/tasks-list.png)

![工作台结构](assets/readme/zh/flow-workbench.png)

### 任务与持续运行

Aegiss 已将原「普通任务」与「连续研究」完全合并为统一的 **「任务」** 模型，可支持任意单次或长期持续目标（包括但不限于产品分析跟踪、跨平台套利组合追求、目标持续渗透测试等）。Planner 拆解目标并调度 Worker，会话中可查看进度、证据和旁路问答。

创建任务时（或创建后在「持续运行与历史」中）可随时配置：

- **四种驱动方式**：手动推进（`manual`，支持补充当轮指令）、自动接续（`continuous`，上一轮达成且未标记 `goal_fulfilled` 时按冷却间隔自动推进下一轮，支持最大轮次上限与异常熔断）、定时周期（`schedule`，按周/天/小时与时区运行）以及外部事件触发（`event`，接收监控器/Webhook/MCP `emit_event` 事件驱动）。
- **跨轮次状态延续**：默认在**原任务上原地推进**新修订轮次（`workspace_mode="in_place"`，旧配置 `"inherit"` 自动映射为原地延续），直接复用原任务完整工作区（脚本、缓存、大体积矩阵/数据集等均零拷贝原地保留，彻底避免拷贝截断与重复重建），同时保留每轮独立的 `research_fires` 预算限额、审批通知、仅包含实际执行轮次的归档历史（`exploration_revisions.run_archived`）、交付物快照（`exploration_deliveries(exploration_id, revision)`）以及按 `id:rev` 对比的 `ExecutionDiff`（删除历史原地轮次时自动解绑关联的领域知识来源，保留有效知识并将失效来源知识置为 `withdrawn`）；也可按需切换为 `clean` 模式每轮新建独立任务与干净工作区。续跑上下文 `[Continuous Task Context]`（含上一轮 `handoff`、本轮 `extra_instructions` 与外部事件）在运行时动态注入而不污染根任务 `description`，并内置防盲目重建护栏（预期前置交付物意外缺失时先暂停交由操作员确认）。升级时兼容早期生产库与 `main` 已发布的 `000101` 迁移校验，自动将旧连续研究中有效的历史报告正文迁移至成果库并重写 `report_index` 保持可读，并通过 Planner 的 `save_continuity_state` 工具传递结构化交接状态（累计进展 `progress_summary`、状态账本 `persistent_state` JSON、下轮待办 `next_actions` 与终极目标完成标记 `goal_fulfilled`）。
- **统一对话规划**：原 `@research_planner` 已合并至领域内置技术专家 `@auto`，可在「独立对话」中调研领域上下文并直接创建或调整持续运行任务。

任务也支持勾选限制写入或开启 Turbo 模式，并保留旧 `/research/` 链接自动重定向至 `/tasks/`。Worker 超时默认采用**分层自恢复策略**：纯只读操作与本地工作区写入/普通沙箱 `Bash`（`Write`/`Edit`/`MultiEdit`/`Delete`/`NotebookEdit`/`Bash`）超时不暂停任务，交由 Planner 自检工作区后自动恢复；交易/钱包/外部 MCP 等高危外部写操作仍触发保护性暂停并等待人工确认（可通过 `AEGISS_STRICT_TIMEOUT_PAUSE=1` 启用严格全暂停模式）。连续无新确认事实进展的超时达到上限（`AEGISS_WORKER_TIMEOUT_STREAK_LIMIT`，默认 `3`，设为 `0` 关闭）时自动暂停防空转。服务优雅停机或重启时，先以 `server_shutdown` 原因中断运行中的 Worker 并把未完成 Intent 归还为 `open`，再取消后台审计与调度上下文，重启后可自动恢复执行而不会误标为 `stopped`。

![新建任务](assets/readme/zh/task-create.png)

![任务会话](assets/readme/zh/task-session.png)

![任务执行流程](assets/readme/zh/flow-task.png)

### 成果、记忆与技能

成果库统一管理上传文件和任务发布文件，支持预览、编辑和 Git 版本。已发布文件对本领域任务只读可见，并挂载到沙箱 `/library`。钱包成果只显示别名和收款地址。长期记忆与知识图记录约定和事实，核实后按领域召回。

![成果库](assets/readme/zh/artifacts.png)

内置 `playwright-cli` 默认启用。`tether-wdk`、`bitget-wallet`、`polymarket`、`kalshi` 和 `prediction-arbitrage` 默认停用，需要时再开启。

![技能与 MCP](assets/readme/zh/skills.png)

### 审批与隔离

所有领域共用一套审批规则。Turbo 仅让已授权的原生交易工具免逐笔询问，并写入审计；硬拒绝始终优先，Bash 仍走审批。命令在本地或 Docker 沙箱执行，签名操作使用独立临时容器。

![审批规则](assets/readme/zh/approvals-rules.png)

![审批与沙箱隔离](assets/readme/zh/flow-sandbox.png)

## 快速安装与运行

以下命令适用于 macOS 和 Linux。运行任务需要配置可用模型。请选择一种启动方式，并按需选择沙箱，启动后打开 [本机工作台](http://127.0.0.1:8585/)。

| 已有环境 | 选择 |
| --- | --- |
| 本机已有 PostgreSQL | [原生运行](#原生运行)，可用预编译 ZIP 或源码 |
| 希望一起启动数据库和工作台 | [Docker Compose](#docker-compose)，使用仓库中的编排文件 |

从源码构建时，请准备 Bash、Go 1.26.12 或更高版本、Node.js（推荐 24）、npm 和 rsync，并确保服务账号可以执行 `git`（成果库本地版本历史需要）。在含有 `cmd/aegiss` 的源码根目录执行命令。`./build.sh` 会构建并静态导出工作台，并将其嵌入单二进制主程序，同时编译恢复工具；部署、升级与回滚可使用 `./install.sh` 和 `./update.sh`。

### 沙箱选择

任务命令、独立对话和专用签名能力使用不同沙箱。按部署方式选择后端，再按启用的技能准备对应镜像。

| 场景 | 沙箱 | 说明 |
| --- | --- | --- |
| 原生运行（默认） | 本地沙箱 `AEGISS_SANDBOX_MODE=local` | macOS 使用 `sandbox-exec`，Linux 使用 `bwrap`（bubblewrap） |
| 原生运行并启用 Docker 沙箱 | `AEGISS_SANDBOX_MODE=docker` | 需要本机 Docker 引擎和标准沙箱镜像 |
| Docker Compose（默认） | `docker-proxy` + 标准沙箱镜像 | `AEGISS_SANDBOX_MODE=docker`，通过 `AEGISS_HOST_DATA_DIR` 共享工作区 |
| 启用 `bitget-wallet` | 钱包沙箱镜像 | `Dockerfile.sandbox.wallet`，配置 `AEGISS_WALLET_SANDBOX_IMAGE` |
| 启用 `tether-wdk` | WDK 签名沙箱镜像 | `Dockerfile.sandbox.wdk`，签名操作在独立临时容器执行，配置 `AEGISS_WDK_SANDBOX_IMAGE` |
| 启用 Polymarket 账户或交易 | Polymarket 沙箱镜像 | `Dockerfile.sandbox.polymarket`，配置 `AEGISS_POLYMARKET_SANDBOX_IMAGE`；公开行情只读工具在主程序内运行 |
| 启用 `kalshi` | 主程序原生工具 | 使用领域凭据 `kalshi.api_key` |
| 浏览器自动化 | 浏览器工作镜像 | 运行 `./scripts/ensure-browser-worker.sh` 构建 `aegiss-browser-worker:local` |
| 仅登录、配置或不执行命令 | `--no-sandbox` | Compose 主镜像不含 `bubblewrap`，此模式下 Agent 的 `Bash` 与本地 `stdio` MCP 不可用 |

标准任务沙箱镜像由 `Dockerfile.sandbox` 构建，环境变量为 `AEGISS_SANDBOX_IMAGE`。使用钱包、WDK 或 Polymarket 写能力时，请同时具备 Docker 沙箱和对应专用镜像。

### 原生运行

先准备正在运行的 PostgreSQL（已验证 16）。示例假设当前用户能直接连接本机 PostgreSQL 并创建数据库。本地沙箱在 macOS 需要系统自带的 `sandbox-exec`，在 Linux 需要安装 `bubblewrap`。

1. 已有匹配平台的 **ZIP** 时，核对随附的 SHA-256，解压后进入包含 `aegiss` 和 `aegiss-recovery` 的目录，直接执行第 2 步。使用**源码**时运行以下命令。

   ```bash
   ./build.sh
   cd "dist/aegiss-$(go env GOOS)-$(go env GOARCH)"
   ```

2. **仅首次安装时执行 `createdb`**，使用独立空库和新的数据目录。Aegiss 会自动建表和迁移，并将数据库与数据目录绑定。

   ```bash
   createdb aegiss
   export AEGISS_PG_DSN='dbname=aegiss'
   export AEGISS_DATA_DIR="$HOME/.aegiss/data"
   ./aegiss
   ```

   如果已分配专用空库，跳过建库，把 `AEGISS_PG_DSN` 改为实际连接串，例如 `postgresql://aegiss:YOUR_PASSWORD@127.0.0.1:5432/aegiss?sslmode=disable`。也可参照 `config.example.json` 填写程序旁的 `config.json`，环境变量优先。

按 `Ctrl+C` 停止服务。再次启动时沿用同一数据库和数据目录，在新终端中重新设置上述两个环境变量，再运行 `./aegiss`。如需更换端口，可运行 `./aegiss -addr 127.0.0.1:8686`。

原生部署默认使用本地沙箱。若改用 Docker 沙箱，先构建标准沙箱镜像并设置：

```bash
docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .
export AEGISS_SANDBOX_MODE=docker
export AEGISS_SANDBOX_IMAGE=aegiss-sandbox:local
```

需要钱包、WDK 或 Polymarket 能力时，再按 [沙箱选择](#沙箱选择) 构建对应专用镜像。

需要同时通过本机、隧道入口和局域网访问时，可运行 `./aegiss -addr "127.0.0.1:8585,192.0.2.10:8585"`，把第二个 IP 换成本机局域网地址。也可将相同列表写入 `AEGISS_LISTEN`。域名由 DNS 或转发入口映射到任一监听地址。仅在可信网络中使用明文 HTTP；若在受信任的 HTTPS 反向代理后运行，请设置 `AEGISS_TRUST_PROXY=1`。

### Docker Compose

准备 Docker、Compose 和 OpenSSL。编排文件会默认启动 PostgreSQL 16、最小权限 `docker-proxy` 与 Aegiss 主服务，并为独立对话及任务 Worker 默认启用 Docker 沙箱（`AEGISS_SANDBOX_MODE=docker`、`AEGISS_SANDBOX_TRANSPARENT=false`）以提供开箱可用的 Bash 与联网能力。推荐直接运行 `./install.sh --docker`，或按以下步骤手工生成配置（会填入随机数据库密码、`AEGISS_DOCKER_PROXY_TOKEN` 以及宿主机绝对路径 `AEGISS_HOST_DATA_DIR`），同时防止覆盖已有的 `.env`。

```bash
(
  umask 077
  set -C
  mkdir -p ./data
  password=$(openssl rand -hex 24) &&
    proxy_token=$(openssl rand -hex 32) &&
    host_data=$(pwd)/data &&
    sed \
      -e "s/replace_with_a_unique_password/$password/g" \
      -e "s/^AEGISS_DOCKER_PROXY_TOKEN=$/AEGISS_DOCKER_PROXY_TOKEN=$proxy_token/" \
      -e "s|^AEGISS_HOST_DATA_DIR=.*|AEGISS_HOST_DATA_DIR=$host_data|" \
      .env.example > .env
)
```

已有匹配架构的镜像归档时，用 `docker load -i 文件名.tar.gz` 载入，将 `.env` 中的 `AEGISS_IMAGE` 设为载入的镜像名和版本标签，跳过下面的构建步骤。

从源码构建时，先编译与 Docker 引擎架构对应的 Linux 程序，再构建本地主镜像与标准化沙箱镜像（`aegiss-sandbox:local`）：

```bash
./build.sh --target "linux/$(docker version --format '{{.Server.Arch}}')"
docker build -t aegiss:local .
docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .
```

按启用的技能构建专用沙箱镜像（可跳过未使用的项）：

```bash
docker build -f Dockerfile.sandbox.wallet -t aegiss-sandbox-wallet:local .
docker build -f Dockerfile.sandbox.wdk -t aegiss-sandbox-wdk:local .
docker build -f Dockerfile.sandbox.polymarket -t aegiss-sandbox-polymarket:local .
```

首次使用若尚未创建沙箱网桥，可执行一次（`./install.sh` / `./update.sh` 会自动创建）：

```bash
docker network create --driver bridge --opt com.docker.network.bridge.enable_icc=false --label aegiss.managed=true aegiss-sandbox
```

启动并查看状态，首次启动需等待数据库健康检查通过。

```bash
docker compose up -d
docker compose ps
```

用 `docker compose logs -f aegiss` 查看日志，`docker compose stop` 停止服务，`docker compose up -d` 再次启动。保留 `.env`、`postgres_data` 卷以及 `AEGISS_HOST_DATA_DIR` 宿主机数据目录（`docker compose down -v` 会删除数据库卷）。若从早期命名卷 `aegiss_data` 升级迁移，可先停机并将旧卷内容复制到 `AEGISS_HOST_DATA_DIR`：

```bash
docker run --rm -v aegiss_aegiss_data:/from -v "$(pwd)/data:/to" alpine sh -c 'cp -a /from/. /to/'
```

若 8585 已占用，在 `.env` 中修改 `AEGISS_PORT` 后重新启动。如仅用于登录与配置、不执行命令，可传 `./install.sh --no-sandbox` 或在 `.env` 中设 `AEGISS_SANDBOX_MODE=local`。要在 Docker 部署中正常使用 `Bash`，请保持 `AEGISS_SANDBOX_MODE=docker`、`docker-proxy`（Linux 下默认通过 `AEGISS_DOCKER_PROXY_USER=0:0` 访问 `/var/run/docker.sock`）以及宿主机绝对路径 `AEGISS_HOST_DATA_DIR`。

## 运行第一个任务

打开 [工作台](http://127.0.0.1:8585/)。也可在另一终端运行 `curl -fsS http://127.0.0.1:8585/api/health`。正常时返回 `"status":"ready"`，首次初始化前 `setup_required` 为 `true`。若换过端口，请同步修改访问地址。

1. 设置管理员密码（至少 10 个字符，最多 72 个 UTF-8 字节），点击「设置并进入」。在侧栏新建领域。
2. 打开「系统 → 模型与角色 → 模型管理」，添加并测试模型。通过环境变量配置的模型自动显示为「环境配置导入」，与「Web 配置」的模型一起管理。在「回退排序」中拖动调整顺序，或用行内开关禁用模型。首个可用模型为主模型，环境密钥保留在部署端。
3. 回到「任务」，点击「新建任务」。可以用“在任务工作区创建 hello.txt，写入 hello world，并读回验证”作为目标，按需填写描述、并发数和时限，再点击「创建并启动」。
4. 在「会话」查看规划和执行过程，在「概览」查看任务摘要（任务完成时按任务真实目的综合各已达成目标与结论自动生成，省略所有过程数据、只保留最终判定有用的数据与结论，并用通俗易懂的自然语言表达）、按修订分组的交付快照列表（按文件名与 SHA-256 去重合并关联目标，同名不同内容版本仅主显最新版并折叠早期版本，含交付时间与文件大小），并在「文件」查看交付。详见[工作台指南](docs/Aegiss/11-WebUI.md)与 [V3 用户手册](docs/Aegiss/V3-User-Guide.md)。

## 进一步配置

登录后打开 [系统配置](http://127.0.0.1:8585/settings/)，按功能或环境变量名搜索。点「保存并应用」后，新请求和新领取的工作使用新配置。非空环境变量优先，对应字段在页面中锁定。详见 [配置与备份](docs/Aegiss/15-Deployment.md#web-系统设置)。

| 需要的能力 | 配置入口 |
| --- | --- |
| 自由对话和模型规划 | 在 `/api/v1/llm/profiles` 或「模型管理」新增模型，选择协议（默认开启流式 SSE 与 SDK 重试），支持通过 `/api/v1/llm/models/fetch` 动态拉取上游模型列表与 `/api/v1/llm/test-draft` 未保存草稿连通性测试，支持 PostgreSQL 持久化模型池、熔断健康检查（`/api/v1/llm/health`，模型出现熔断或失败回退时在「模型管理」以醒目红/琥珀色告警条与徽章提示连续失败、熔断次数与当前接管回退模型；遇到 `1301`/`content_filter` 等上游内容风控拦截时自动对单次请求执行故障转移且不误熔断健康主模型）、只读的调用与规划策略（`GET /api/v1/llm/retry-policy`）和可选调用录制（可能含敏感正文）（`/api/v1/llm/records`）。可将任一模型设为主模型，调整回退顺序或排除自动回退。输入和输出单价可选，仅用于估算费用。 |
| 浏览器自动化 | 在原生服务主机运行 `./scripts/ensure-browser-worker.sh` 后重启服务，默认授权 Worker 使用内置 `playwright-cli`。v3 镜像支持截图、PDF、多标签页、视口切换、控制台、录像和追踪。Agent 可按任务打开公开 HTTPS 网页，无须预先绑定站点。若本机代理开启 Fake-IP（`198.18.0.0/15`），可在「系统配置 → 执行与资源 → 全局代理」配置全局代理，或在原生启动设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`（`./update-restart.sh` 已默认设置）；公开浏览器中继默认发送浏览器 `User-Agent`，并在遇到 Fake-IP 拦截或连续操作失败时透传原因并中止重复重试。参见 [Playwright CLI](docs/Aegiss/15-Deployment.md#playwright-cli)。 |
| 文件与任务沙箱 | 受控文件步骤统一在主程序内执行，无需选择执行器。任务与独立对话命令使用「系统配置 → 执行与资源 → 任务沙箱」。Docker Compose 默认启用 `docker-proxy` 与 `Dockerfile.sandbox` 隔离沙箱（`AEGISS_SANDBOX_MODE=docker`、`AEGISS_SANDBOX_TRANSPARENT=false`），并通过 `AEGISS_HOST_DATA_DIR` 共享工作区文件（Agent 提示词、Planner、`Bash` 与 MCP 溢写路径统一映射为容器内 `/workspace` 并拦截跨会话/跨任务越界路径）；沙箱默认保留标准 DNS 与外网出站能力，未单独设置 `AEGISS_SANDBOX_PROXY_URL` 时自动继承全局代理（并将回环地址映射为 `host.docker.internal`，`docker-proxy` 默认允许 `host.docker.internal:host-gateway`），也可按需单独配置 `AEGISS_SANDBOX_PROXY_URL` / `AEGISS_SANDBOX_DNS`。钱包、WDK 与 Polymarket 使用各自的专用沙箱镜像。需要 Git 的 Worker 在自己的工作目录独立克隆仓库。 |
| 全局出站代理 | 在「系统配置 → 执行与资源 → 全局代理」或通过 `AEGISS_GLOBAL_PROXY`（支持 `http://`、`https://`、`socks5://`、`socks5h://`）与 `AEGISS_NO_PROXY` 统一配置 Agent 所有网络出口的默认出站代理，覆盖 `WebFetch`、`web_search`、公开浏览器中继（`playwright_cli`）、公开网页读取、远程与本地/沙箱 MCP 服务、本地与沙箱 `Bash` 工具及向量服务（LLM 模型、Jev 审批与系统自升级仍各自独立配置），保存后立即热生效并支持免弹窗一键「测试已保存连接」。本机回环（`localhost`、`127.0.0.1`、`::1`）默认跳过代理；代理地址默认明文显示（仅在包含 `user:pass@` 凭据时自动掩码）；`AEGISS_WEBFETCH_PROXY` 与 `AEGISS_SANDBOX_PROXY_URL` 留空时自动继承全局代理，填写后仅覆盖对应模块；Docker 部署访问宿主机代理请填写 `http://host.docker.internal:<端口>` 并在宿主机代理开启「允许局域网连接」，纯 TUN Fake-IP（`198.18.0.0/15`）模式可清空代理并设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`。 |
| 联网搜索与网页读取 | 内置 `web_search` 与 `WebFetch` 工具：可在「系统配置 → 执行与资源 → 联网搜索」或通过 `AEGISS_WEBSEARCH_TAVILY_*`、`AEGISS_WEBSEARCH_BRAVE_*`、`AEGISS_WEBSEARCH_SERPER_*`、`AEGISS_WEBSEARCH_SEARXNG_*` 为每个引擎独立配置（SearXNG 仅需服务地址、无需 API 密钥，Compose 提供可选 `docker compose --profile searxng up -d` 本地实例：`http://searxng:8080` + 开启局域网 HTTP；DuckDuckGo 免密钥无需配置），默认 `auto` 按 `Tavily → Brave → Serper → SearXNG → DuckDuckGo` 自动选择并在超时、限流、认证或网络失败时顺序回退（显式指定单一引擎与单引擎卡片「测试已保存连接」不回退；各引擎均支持免弹窗直接检测并支持审批拦截；接口地址留空时卡片与输入框会反显各官方默认端点便于排查），联网搜索统一使用「全局代理」配置；`WebFetch` 默认拦截私网与回环地址（可信实验网络可设 `AEGISS_WEBFETCH_ALLOW_PRIVATE=1`），按 `AEGISS_WEBFETCH_PROXY → 全局代理 → HTTPS_PROXY` 解析代理并在使用代理时绕过 Fake-IP 直连拦截。 |
| MCP 服务 | 在 `/api/v1/mcp-servers` 或「技能与MCP → MCP 服务」配置真实可调用的 `stdio`（本地/沙盒容器）、`http` 或 `sse` 服务。已启用且工具清单为空的服务会自动探测，仍可通过 `POST /api/v1/mcp-servers/{id}/discover` 手动刷新。支持搭配 `Skill` 元工具（含任务调用频次统计与 `/skills/*/content` 在线 `SKILL.md` 编辑）与 `DeferredTools` 按需解锁工具。 |
| 沙盒执行 | Bash 命令通过 `toolguard` 限制资源和执行时间（Planner 角色保留 `Bash`/`Write` 等工具权限，但通过 `AEGISS_PLANNER_TOOL_TIMEOUT_S` 默认收紧单次 `Bash` 超时至 30s 并拦截复合命令中的 `sleep > 5s` 与循环轮询等待，提示耗时采集与回执生成交给 Worker）。可在 `/api/v1/sandbox/*` 配置本地或 Docker 沙箱（默认 `AEGISS_SANDBOX_ALLOW_NET_RAW=false`、`no-new-privileges:true`、`ReadonlyRootfs: true` 与 `/tmp`、`/var/tmp` 的 `nosuid,nodev` tmpfs，镜像移除可写 `/home/sandbox/.local/bin` 的 `PATH` 前缀；统一注入 `PYTHONPYCACHEPREFIX`、`PYTHONDONTWRITEBYTECODE=1` 与 Git 安全基线 `core.hooksPath=/dev/null`、`core.fsmonitor=false`、`protocol.file.allow=user`；HTTP 控制面入口自动拒绝来自沙箱网桥子网 `IsSandboxSourceIP` 的请求，macOS `local` 沙箱精确封禁本机监听端口与本地 PostgreSQL 端口直连），通过 `/api/v1/{projects,explorations,conversations}/{id}/files*` 浏览、编辑和下载工作区文件，目录可打包为 ZIP。同一持续任务默认通过 `in_place` 修订轮次在原任务工作区上原地延续（零拷贝保留全部大文件与缓存，并按 `(exploration_id, revision)` 隔离预算、审批与交付物快照），`clean` 模式仍支持新建独立干净任务，同血缘子任务自动授权通过 `domain_library(source_task=...)` 访问前序轮次报告。 |
| 自由对话与多轮任务运行时 | 支持 `/api/v1/explorations` 事件驱动探索（800ms 防抖 `Planner`、默认 10 分钟心跳与仅思考空转纠偏、启动 `RecoverOpen` 与两阶段超时收尾、已终止/失败/已完成任务 `POST /api/v1/explorations/{id}/restart` 原地重启、动态 `Worker` 池、预算化 `graph_overview`/`node_detail`/`prove_goal` 与隔离 Trace 查询、Intent `pause`/`resume`/`rerun`、`coldgraph` 压缩、异步 `MainAgent` 负责任务修订、重启与唤醒规划，`/chat/stop`、零轮询 SSE）与 `/api/v1/conversations` 异步多轮持久化对话（`/stop` 取消、模型覆盖、`norma/transcript` 断点续接与角色隔离 `/btw` `/side-questions`）；后台实时日志流见 `/api/v1/logs/stream`。 |
| 审批管理 | 在「系统 → 审批管理」统一配置所有领域的拦截规则，查看裁决与执行结果。可在任务、独立对话和审批队列处理待审批请求；任务详情页「审批」标签页会直接展示当前任务的待处理审批队列与历史审批记录，并在从全局审批队列跳转时高亮展示单条审批的执行现场。详见[工具审批](docs/Aegiss/08-PermissionsAndIsolation.md#工具审批)。 |
| Jev 模型复核（可选） | 在「审批管理 → 全局审查设置」新增 Jev 实例，测试连接并保存。在「审批模型」选择实例，可先[模拟策略](docs/Aegiss/08-PermissionsAndIsolation.md#jev-策略模拟)。勾选「未命中规则时启用模型审查」并保存全局设置。实例独立加密存储，下一次审查生效，无需重启。 |
| 部署、升级与回滚 | 支持 `./install.sh` 与 `./update.sh`（默认监听 `8585` 端口，Docker 模式默认启用 `docker-proxy` 沙箱，支持 `--no-sandbox` 回退本地模式、按时区切换中英文提示、升级前自动打快照及健康检查失败自动回滚；升级前空闲检查已适配 schema v101+ 统一任务触发器 `continuous`/`schedule`/`event`，不再查询已下线的 `research_plans`；回归脚本见 `scripts/deploy_test.sh`）；HTTPS 反向代理可设置 `AEGISS_TRUST_PROXY=1` 透传 `X-Forwarded-Proto`；登录、Webhook 与 MCP 入口内置按 IP 限流防爆破，HTTP 响应默认附带 `X-Frame-Options`、`Referrer-Policy` 与 `Content-Security-Policy`；原生运行时支持通过 `/api/v1/system/metrics` 与 `/api/v1/system/update/*` 在 Web 页面查看运行指标、检查更新与执行 `ExitRestart` 安全自升级。 |
| Web 控制台 | `/tasks/`（统一任务列表与详情，支持单次与长期持续运行、手动推进、自动接续、定时周期与事件触发，以及原任务原地延续（`in_place`）与 Handoff 状态交接；右上方提供重启/停止/删除及暂停/恢复控制按钮，探索轨迹、内联审批卡片、DAG 拓扑、`Steer/Kill`、Intent 控制、`/btw` 弹窗、任务概览「交付与摘要」交付快照文件宽屏弹窗预览与下载、工作区文件编辑器与任务沙箱 `reset/remove`；旧 `/research/` 自动重定向至 `/tasks/`）、`/chat/`（异步对话 + 停止 + 模型选择 + 重命名/旁路问答弹窗 + 会话文件浏览与下载，内置 `@auto` 支持直接规划并配置持续任务）、`/artifacts/`（成果库，支持 PDF/Office 文本提取及 PDFium WASM 首次编译缓存与单文档 30s 超时隔离）、`/knowledge/`（长期记忆与知识图）、`/skills/`（技能与MCP，含全局技能、MCP 服务与 Agent 调用记录）、`/approvals/`（审批记录、拦截规则与模型复核）、`/settings/`（全局角色模型、领域管理、实例配置、模型池/拉取/草稿测试、录制详情查看、沙箱覆写持久化、实时日志 SSE 与系统指标/自升级）。所有表单输入、创建/编辑、选择与旁路问答均统一使用模态弹窗交互，且默认禁用点击遮罩自动关闭以防止未提交内容丢失。 |
| 领域凭据与对外 MCP | 新领域默认关闭对外 MCP 访问。在「领域管理 → 领域信息」开启「允许外部 MCP 客户端访问」，再在「系统配置 → 对外 MCP 服务 → 服务配置」设置全局令牌。全局令牌调用领域工具时须传入 `project_id`。控制面 MCP 令牌在解析 `arguments` 前优先校验工具名称与权限，拒绝未知或越权工具（如领域扩展专用的 `emit_event`）并写入审计。首次启动默认自动生成凭据主密钥，用于 AES-256-GCM 静态加密领域凭据、模型 API Key（`llm_profiles.api_key`）及 MCP 环境变量（`mcp_servers.env`）。请单独备份数据目录中的 `.credential-key`，在「系统配置 → 凭据与接入 → 密钥管理」查看密钥来源，在「领域管理 → 领域凭据」创建、轮换或撤销凭据。在「系统配置 → 对外 MCP 服务」的「API 令牌」中签发令牌，在「MCP 审计日志」中查看调用记录。也可通过 `/api/v1/tokens` 签发带领域作用域与 `read`/`write`/`run_create`/`run_control` 权限的 Bearer 令牌，并通过 `/api/v1/mcp/audit` 查看外部 `POST /api/v1/mcp` 的审计日志。`list_tasks` 与 `spawn_task` 对应工作台任务，`list_project_tasks` 对应内置文件工作流。[工具与权限](docs/Aegiss/10-APIDesign.md#mcp)。 |
| 备份与恢复 | 用随包的 `aegiss-recovery` [备份整机或单领域](docs/Aegiss/15-Deployment.md#一致性恢复演练)，恢复到独立新库和新目录；也可在「设置 → 领域管理」执行[单领域导出与导入](docs/Aegiss/Domain-Transfer-Plan.md)（支持文件浏览器图钉保留、`age` 加密打包、断点续传与目标端解密预检，创建独立新领域）。部署更新与回退流程见 [构建与更新](docs/Aegiss/15-Deployment.md#构建与更新)。 |

Compose 的 Web 设置保存在 `AEGISS_HOST_DATA_DIR` 挂载的宿主机数据目录中。若需用环境变量固定配置，在 [编排文件](docker-compose.yml) 的 `services.aegiss.environment` 中显式传入，再执行 `docker compose up -d`。

如果 macOS 构建时 `npm ci` 长时间停在 sharp 的 Homebrew 检查，可用 `SHARP_IGNORE_GLOBAL_LIBVIPS=1 ./build.sh` 重试。构建容器镜像时保留原来的 `--target` 参数。

## 文档与许可

[文档索引](docs/README.md) · [脚本说明](scripts/README.md) · [架构总览](docs/Aegiss/00-Overview.md) · [V3 用户手册](docs/Aegiss/V3-User-Guide.md) · [参与贡献](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) · [安全策略](SECURITY.md)

Aegiss 延续了 ARTEX 项目的部分通用基础设施和相应授权。原项目及作者贡献见 Git 历史。许可证见 [LICENSE](LICENSE)（GNU AGPL-3.0）。
