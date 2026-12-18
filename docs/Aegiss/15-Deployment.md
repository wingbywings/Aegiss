# 15 · 部署、配置、备份与恢复

首次安装请参阅 [快速安装与运行](../../README.md#快速安装与运行)。本章涵盖部署拓扑、系统配置、隔离沙箱、MCP 与浏览器配置，以及备份恢复与更新流程。

## 产品身份与部署拓扑

| 项目 | 目标值 |
|---|---|
| 模块与命令 | `github.com/wingbywings/Aegiss`、`cmd/aegiss`、`aegiss` |
| 前端 | `aegiss-web`，保留静态导出与 Go 嵌入方案 |
| 主服务与沙箱 | `ghcr.io/wingbywings/aegiss`、`ghcr.io/wingbywings/aegiss-sandbox`，发行时固定版本和镜像摘要 |
| 数据 | 独立 PostgreSQL 数据库 `aegiss` 与私有数据目录。pgvector 可用时启用语义索引 |
| 配置与发行 | `AEGISS_*`，更新指向 `wingbywings/Aegiss` 独立发行源，未配置有效源时关闭更新 |
| 许可证与源码 | 基于 GNU AGPL-3.0 开源发布，保存现有 LICENSE、作者版权和来源说明；在工作台界面展示对应法律声明 |

| 部署 | 主服务 | 执行与验证 |
|---|---|---|
| macOS 原生优先 | 本地二进制 + 原生或容器数据库 | 原生开发工具、Docker。验证 Apple Silicon、本机路径、钥匙串及进程回收 |
| Linux 原生 | 二进制 + 独立数据根 | 验证服务重启、权限、资源上限和信号处理 |
| Docker Compose | 主服务、PostgreSQL、最小化容器控制接口（`docker-proxy`）与默认隔离沙箱 | 服务内网与沙箱执行网络分开，通过 `AEGISS_HOST_DATA_DIR` 共享工作区 |

保留现有多平台构建能力。优先验收 macOS arm64、Linux amd64/arm64 与 Compose。其他平台分别记录可编译、可启动、适配器实测状态。Windows 原生和 Intel Mac 等平台以实际验收矩阵为准。

## 初次安装与启动顺序

1. 预检可用端口、数据根、卷归属、数据库身份和运行器。原生服务默认监听 `127.0.0.1:8585`，可通过 `AEGISS_LISTEN` 或 `-addr` 指定以逗号分隔的监听地址，例如 `127.0.0.1:8585,192.0.2.10:8585`。请替换为实际局域网 IP。所有地址共用一个服务实例，任一地址绑定失败时释放其余端口并退出。域名通过 DNS 或转发入口指向监听地址即可。反向代理需保留原始 Host（含端口），浏览器写请求仍执行同源检查；若由受信任反向代理终结 HTTPS，请设置 `AEGISS_TRUST_PROXY=1` 并透传 `X-Forwarded-Proto: https`。Compose 默认把容器的 `8585` 映射到宿主 `127.0.0.1:8585`，可用 `AEGISS_PORT` 指定宿主端口。手机访问通过用户配置的受控 HTTPS 入口。数据库和执行控制接口只对必要服务开放。
2. `AEGISS_PG_DSN` 优先于新配置文件的 `database.dsn` 和分项配置。其余建议键为 `AEGISS_DATA_DIR`、`AEGISS_LISTEN`、`AEGISS_SANDBOX_IMAGE`、`AEGISS_KEY_PROVIDER`。配置诊断仅显示来源和非敏感值。
3. 建立新库与产品标识。取得迁移锁，应用校验后的脚本及通用种子。检查数据目录与库中的实例标识匹配。遇到旧库或版本异常时停止启动并显示原因。
4. 创建本人账户和会话密钥，连接模型，显示可用的执行节点与权限。容器执行只透过受限控制接口创建受管沙箱（默认 `AEGISS_SANDBOX_ALLOW_NET_RAW=false` 并强制 `no-new-privileges:true`）。沙箱无数据库密钥、模型密钥或宿主 Docker 控制套接字权限。
5. 恢复未决操作，重算任务租约和持续目标游标。人工暂停保持。完成自检后开放领取。健康检查区分进程存活、服务就绪、模型和各执行器可用性。未配置模型时允许登录与配置。
6. 首次创建任务并验证上传、计划、执行、验收、下载和重启追溯；Compose 部署可另测容器重建后卷内状态一致性。


## Web 系统设置

登录工作台后，打开「系统配置」或进入 `/settings/`。可以搜索功能、连接字段和环境变量。非空的环境变量覆盖 Web 值并锁定该字段。取消部署覆盖后重启，原有 Web 值会重新生效。启动参数仍优先于环境变量。

- **系统 → 模型与角色 → 模型管理**统一列出「环境配置导入」和「Web 配置」的模型。启动时自动加入已启用的连接，并保持已保存的主模型、顺序、禁用和手动使用设置，新连接排在已有回退模型之后。名称冲突时自动为导入项加上来源标识。单价均填 0 表示免费，留空表示未定价。
- **编辑**可修改配置名称、限流、计价、流式输出及手动使用设置。环境变量控制的字段只读。使用环境密钥时，协议、地址和代理也由部署端管理。主模型支持 `AEGISS_LLM_API_KEY`，用环境变量指定协议时兼容原供应商密钥。变更环境变量后重启服务，使用 Compose 时重新创建服务容器。
- **来源停用与手动模式**。模型池保存配置标识和管理参数，模型 API Key 由 Vault 静态加密存储在数据库，环境密钥保留在部署端不复制进数据库。移除部署连接后，对应记录会显示「来源已停用」。如需保留连接但不自动调用，可在非主模型的高级设置中勾选「仅手动使用」。
- **新增模型**支持 OpenAI Chat Completions、OpenAI Responses、Anthropic 和 Gemini。可设置 Base URL、HTTP、HTTPS 或 SOCKS5 代理、思考模式、推理强度、限流和计价。修改协议、地址或代理后需重填密钥。「测试草稿」会发出一次请求，可能计费，不保存配置。
- **回退排序**从上到下依次尝试，首个可用模型为主模型。拖动左侧手柄或点击上下箭头即可调整顺序，自动保存。关闭行内开关会禁用模型，后续选模和手动选择都会跳过它。重新启用后沿用原位置。锁定到已禁用模型的角色需重新绑定或启用该模型。
- 全局角色绑定在「模型与角色 → 角色模型」维护，在「模型与角色 → 调用与规划策略」查看系统固定的重试、熔断、时限和巡检间隔。
- **执行与资源**管理任务沙箱、全局代理、联网搜索与向量服务。其中「全局代理」通过 `AEGISS_GLOBAL_PROXY`（支持 `http://`、`https://`、`socks5://`、`socks5h://`）与 `AEGISS_NO_PROXY` 为 Agent 所有网络出口（`WebFetch`、`web_search`、公开浏览器中继、公开网页读取、MCP 服务、本地/沙箱 `Bash` 与向量服务）提供统一出站代理，保存后立即热生效并支持一键连通性测试（回环地址自动绕过，沙箱容器内自动将回环代理映射为 `host.docker.internal`；LLM 模型、Jev 审批与系统升级保留独立代理配置）。「联网搜索」支持为 Tavily（`AEGISS_WEBSEARCH_TAVILY_API_KEY` / `BASE_URL`）、Brave Search（`AEGISS_WEBSEARCH_BRAVE_API_KEY` / `BASE_URL`）、Serper（`AEGISS_WEBSEARCH_SERPER_API_KEY` / `BASE_URL`）与自托管 SearXNG（仅需 `AEGISS_WEBSEARCH_SEARXNG_BASE_URL` / `ALLOW_HTTP`，免 API 密钥；Compose 支持 `docker compose --profile searxng up -d` 一键启动本地实例 `http://searxng:8080`）独立配置，DuckDuckGo 免密钥无需配置；`auto` 默认按 `Tavily → Brave → Serper → SearXNG → DuckDuckGo` 优先级选择并在超时、限流、认证或网络异常时顺序回退（可通过 `AEGISS_WEBSEARCH_PROVIDER` 指定单一引擎不回退或 `disabled` 停用，出站代理统一由「全局代理」控制；设置页代理地址默认明文显示，仅在包含 `user:pass@` 凭据时自动掩码；Docker 部署访问宿主机代理请填写 `http://host.docker.internal:<端口>` 并在宿主机开启「允许局域网连接」，`docker-compose.yml` 已自动映射 `host.docker.internal:host-gateway`；若宿主机使用纯 TUN Fake-IP `198.18.0.0/15` 且未监听 HTTP 代理端口，请留空全局代理并设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`），各引擎卡片均支持保存后独立执行连通性测试。Web 选择的 CA 文件须为服务端已有的绝对路径，位于 `AEGISS_SETTINGS_ROOT` 下，默认为程序旁的 `resources/`。请只放置允许工作台选择的资源。
- **凭据与接入 → 密钥管理**显示凭据主密钥的来源与锁定状态，也可设置独立的领域归档密钥。新实例默认自动初始化凭据库。可在「领域管理 → 领域凭据」创建凭据，在 MCP 连接中选择后自动固定版本。轮换和撤销立即生效。轮换后检查引用并确认更新，环境变量锁定的版本需在部署端另行修改。主数据库、数据目录、监听地址、配置文件路径、自动换装、资源根由部署端指定。
- 「保存并应用」统一校验各分类的修改，再写入数据目录并切换 HTTP 服务与后台调度配置。已领取的工作继续使用原配置。保存失败保留原配置。可选资源初始化异常时，已保存的配置仍会生效，异常资源需单独修复。多窗口编辑遇到冲突时需重新加载。恢复和升级只读模式下不开放设置。

首次保存会生成 `.settings.enc` 与 `.settings-key`，权限为 0600。设置使用 AES-256-GCM 加密并绑定数据库实例标识。能读取两个文件的人也能解密设置，请限制数据目录访问，分开保管备份。`aegiss-recovery` 的文件清单不含这两个文件。恢复到新实例时重新配置服务，并复用原凭据主密钥以读取原凭据。如果宿主资源失效导致服务无法启动，停机后可将 `.settings.enc` 移至受保护位置，检查部署配置后启动并重新配置。

[审批管理中的 Jev 实例](08-PermissionsAndIsolation.md#模型复核与数据边界)单独保存在数据目录的 `.approval-jev.enc`。文件使用同一把 `.settings-key`，并绑定实例标识和独立的用途标识。首次保存 Jev 实例也可以生成密钥。备份时另存该加密文件，分开保管密钥。恢复同一实例时需同时恢复这两项，或重新创建实例并在审批设置中选择。审批记录会保留调用时的实例 ID 和配置版本。

## 在开发环境验证文件运行

先在独立且空的 PostgreSQL 数据库配置 `AEGISS_PG_DSN`。执行 `./build.sh` 编译嵌入 Web 的程序，使用新目录作为 `AEGISS_DATA_DIR`，并启动编译产物。从本机 HTTP 首页进入工作台。默认使用内置文件执行器。它只处理传入的数据和明确支持的文件操作。

ReAct 命令和脚本使用任务沙箱。浏览器和 MCP 容器仍可调用 Docker，不需要部署文件 Worker。

可选模型通过 `AEGISS_LLM_PROVIDER`、`AEGISS_LLM_MODEL` 及对应提供方的密钥启用。

升级到数据库版本 66 时，系统将永久删除旧临时空间及其数据，已有正式领域保留原有对外 MCP 访问权限。新领域默认关闭，可在「领域管理 → 领域信息」中开启「允许外部 MCP 客户端访问」。

所有领域共用一个对外 MCP 服务 `POST /api/v1/mcp`。在「系统配置 → 对外 MCP 服务 → 服务配置」设置全局只读或控制令牌，或通过环境变量 `AEGISS_MCP_READ_TOKEN` 和 `AEGISS_MCP_WRITE_TOKEN` 配置。令牌长度至少 32 字节，两者必须不同。全局客户端先用 `list_projects` 查询领域，再为其他工具传入字符串形式的 `project_id`。

「API 令牌」统一管理所有客户端，签发时默认只读，可选择全部领域或限定一个领域。「MCP 审计日志」显示最近 100 条通过 API 令牌发起的工具调用。默认显示全部领域，包括未关联领域的调用，也可按领域筛选。吊销令牌会保留日志，删除令牌会一并删除关联日志。

将 `AEGISS_HTTP_TEST_DSN` 指向另一个全新的测试数据库，运行 `python3 scripts/smoke-file-runtime.py <二进制路径> --workbench`。

本地 Compose 验证使用 `./build.sh --target linux/arm64` 或 `--target linux/amd64` 编译对应架构，然后运行 `docker build -t aegiss:local .` 与 `docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .`。参考 `.env.example` 配置数据库密码、宿主机绝对路径 `AEGISS_HOST_DATA_DIR` 与 `AEGISS_DOCKER_PROXY_TOKEN`（或直接运行 `./install.sh --docker --skip-pull`），并用 `docker compose up -d` 启动。Docker 模式默认启用隔离沙箱（`AEGISS_SANDBOX_MODE=docker`、`AEGISS_SANDBOX_TRANSPARENT=false`），`docker-proxy` 在 Compose 中默认以 `AEGISS_DOCKER_PROXY_USER=0:0` 运行以便 Linux 宿主机访问 `/var/run/docker.sock`（可按需覆写为 `65532:<docker_gid>`），沙箱保留标准 DNS 与外网出站能力，按需可设 `AEGISS_SANDBOX_PROXY_URL` 与 `AEGISS_SANDBOX_DNS`。注意：Docker 容器内若改为 `AEGISS_SANDBOX_MODE=local`，因主镜像不含 `bubblewrap` 且非特权容器无法嵌套用户命名空间，Agent `Bash` 与本地 `stdio` MCP 将不可用。

本机发布包使用 `AEGISS_PACKAGE=1 ./build.sh` 生成。构建默认使用 Git 版本描述，可用 `AEGISS_BUILD_VERSION` 指定构建版本。进入输出目录执行 `shasum -a 256 -c SHA256SUMS`，解包后在程序目录用 `./aegiss -version` 和 `./aegiss -schema-version` 查看程序与迁移版本。可将解包后的二进制直接交给文件运行验证脚本。

启动时按顺序使用非空环境变量 `AEGISS_CREDENTIAL_KEY`、已保存在 Web 设置中的主密钥、数据目录中的 `.credential-key`。如果三者都不存在且数据库中没有凭据、脱敏记录或已加密的模型/MCP 密钥，系统会随机生成 32 字节的主密钥，按标准 Base64 编码写入 `.credential-key`，文件权限为 `0600`。重启会沿用同一密钥。自行管理密钥时，可在首次启动前用 `openssl rand -base64 32` 生成并通过环境变量提供。升级探针不会创建密钥。

**请将主密钥与数据库分开备份。** `aegiss-recovery` 不包含 `.credential-key`。整库恢复时，将原文件放回目标数据目录并限制为仅服务用户可读写，或通过环境变量提供原值。已有凭据或加密密钥但缺少主密钥时，系统不会生成新密钥，仍可在「密钥管理」填入原主密钥恢复，保存后锁定。文件损坏或提供的密钥与已有记录不符时，请先恢复原密钥再启动。

凭据轮换通过领域 API 替换指定版本的值。领域保存带密钥的脱敏指纹，使已轮换或撤销的凭据仍可在对外资料中遮蔽。

### Worker 独立克隆

在任务中给出获授权的仓库地址和目标版本，避免在地址中携带密钥。所有 ReAct Worker 都按需通过 Bash 在自己的工作目录中[独立克隆](05-ExecutionAndRunner.md#react-worker-独立克隆)。标准 `Dockerfile.sandbox` 已包含 Git。自定义环境需要安装 Git，并允许访问目标仓库。

### Webhook 事件

在「系统配置 → 凭据与接入 → 外部接入」选择要查看的领域。每个领域可以启用一个独立令牌。切换领域只查看配置，已有草稿时会先询问是否放弃。

点击「生成令牌」或输入 32–8192 字节的随机值。先复制令牌，再点「保存并启用」。配置文件加密保存新令牌的 SHA-256 摘要，保存后无法查看原文。复制接收地址，调用方通过 Bearer 令牌访问 `POST /api/v1/webhooks/projects/{project}`。更换或撤销后该领域的旧令牌立即失效，其他领域不受影响。可通过 `AEGISS_WEBHOOK_PROJECT` 和 `AEGISS_WEBHOOK_TOKEN` 为指定领域锁定环境变量令牌。

### Playwright CLI

原生服务默认查找本机的 `aegiss-browser-worker:local`，检查 CLI 协议版本和镜像挂载声明，按不可变镜像 ID 启动。v3 镜像预装 `playwright-cli`、Chromium 和 FFmpeg。启动时未找到兼容镜像仍可使用 Skill 指南。更新镜像后重启服务或重新应用设置，可用 `GET /api/v1/skills?project_id=1` 查看领域 1 的浏览器运行模式。

从源码用 `./dev.sh` 启动时，如果 Docker 可用，脚本会准备本地浏览器镜像。使用原生二进制部署时可单独在服务主机执行下列命令。服务进程需要能运行 Docker CLI 并连接对应的 Docker 引擎。

```sh
./scripts/ensure-browser-worker.sh
docker run --rm --network none --read-only --entrypoint playwright-cli aegiss-browser-worker:local --version
python3 scripts/smoke-browser-cli.py aegiss-browser-worker:local
python3 scripts/smoke-public-browser.py 'https://example.com/?page=1'
```

- 默认为 Worker 授权内置的 `playwright-cli` 技能，可在「技能管理」或「角色模型」调整各角色授权与领域工具配置。
- v3 镜像下，技能列表中 `playwright-cli` 的 `browser_exports` 为真时，ReAct Worker 可切换桌面和移动视口、管理最多三个标签页、读取控制台警告和错误、保存视口或元素截图和 PDF。按需开启单标签页录像或追踪，停止后生成 WebM 或 ZIP。每次导出上限 4 MiB，工具返回任务工作区相对路径。文件可能包含网页正文和请求信息，分享前请检查内容。
- 默认模式不需要配置所属领域或起始页。Agent 在 `open` 中指定任务相关的公开 HTTPS 网址。支持查询参数、分步跳转、跨域静态资源和只读的动态数据请求。宿主仅向通过公网地址检查的目标发出 HTTPS GET，按原域名验证证书，不携带宿主凭据和 Cookie。浏览器不会继承用户登录状态。依赖登录、提交请求或其他受限资源的页面可能无法完整显示。
- 部署端可通过 `AEGISS_PLAYWRIGHT_PROJECT` 和 `AEGISS_PLAYWRIGHT_IMAGE_ID` 限定领域和本地不可变镜像 ID。固定站点另设 `AEGISS_PLAYWRIGHT_URL`、`AEGISS_PLAYWRIGHT_PATHS`（逗号分隔的同域页面和资源路径）及可选的 `AEGISS_PLAYWRIGHT_CA_FILE`。固定站点初始化失败时禁用浏览器，不回退到公开模式。
- 每个 Agent 决策循环独占无网络、无宿主挂载、根文件系统只读的容器。会话最长 3 分钟，最多 24 条命令。默认模式最多 256 个资源请求、32 MiB 响应体，固定站点为 64 个请求、8 MiB。页面快照会进入模型上下文。可通过领域工具和技能授权限制使用。拒绝任意命令行、脚本求值、宿主文件和外部浏览器连接。

## MCP 服务

1. 在「技能与MCP → MCP 服务」新建连接，填写全局唯一的名称。新服务默认未分配给任何 Agent。
2. 在「模型与角色 → 角色模型」中点击「配置工具」旁的「MCP 服务」。为该角色勾选服务并保存。内置角色跨领域共用授权。自定义 Agent 在「领域管理 → 领域 Agent」的对应行选择服务。
3. 勾选整个服务会包含以后新增的工具。需要限制范围时，等待服务页自动探测完成或点击「探测工具」，再在角色的服务列表中展开并逐项勾选。服务和内置工具的选择分别保存。
4. 在 MCP 服务的「可用范围」中可限定一个或多个领域，仅指定领域时全局对话无法调用；限定到单个领域且启用 HTTPS TLS 校验后，可选用该领域的 `http.bearer` 凭据，并可按需启用自动保存文本快照（单次上限 32 MiB，保存到调用所属领域的成果库；敏感服务建议关闭）。
5. 停用服务会拦截所有 Agent 的后续调用，重新启用会保留授权。修改连接会使旧连接失效并清除工具缓存。删除服务会解除所有绑定。已发出的请求可能继续完成。

Streamable HTTP 和 SSE 填写完整地址，可选 Bearer 令牌及自定义请求头。建议使用 HTTPS 并保持证书验证开启。HTTP 重定向和 SSE 消息地址须与配置地址同源，跨域服务请直接填写最终地址。stdio 填写可执行文件名或路径，按顺序逐项添加参数，环境变量逐行填写（数据库中使用 Vault AES-256-GCM 静态加密）。也可展开「从 JSON 快速填入」，粘贴单个服务对象或只含一个服务的 `mcpServers` 对象。示例中的地址需要替换为自己的服务地址。

```json
{"mcpServers":{"docs":{"url":"https://example.org/mcp","headers":{"X-Team":"docs"}}}}
```

「测试连接」会实际连接远端或在临时工作区启动命令并读取工具清单，不保存配置。实例启动、保存或启用服务时，会在后台依次探测已启用且工具缓存为空的连接。即使尚未授权 Agent，探测也会连接远端或启动配置的 stdio 命令。请先核对命令和凭据。单次探测限时 90 秒，探测失败、清单为空或远端工具有变化时，可点击「探测工具」手动刷新。探测不会自动授予 Agent 权限。编辑时默认保留连接和凭据，可选择整组替换请求头或环境变量。更换地址或命令时须重新填写凭据。列表只显示远端地址的协议和主机，不返回命令、参数、令牌和环境变量。

管理 API 使用 `/api/v1/mcp-servers` 维护连接，使用[角色或模板接口](10-APIDesign.md)维护授权。对外的 `/api/v1/mcp` 使用统一全局配置。

本地命令、脚本和 stdio 子进程使用受限环境。macOS 需要 `sandbox-exec`，Linux 需要 `bwrap`（`bubblewrap`）和可用的用户命名空间。无法建立边界时本地执行失败。Docker 部署必须启用 `AEGISS_SANDBOX_MODE=docker`、配套 `docker-proxy` 与宿主机绝对路径 `AEGISS_HOST_DATA_DIR` 才能使用 `Bash` 与本地 `stdio` MCP。部署前验证所选后端，可选用现有 Docker 沙箱。

### 其他资源

向量服务可在「系统配置 → 执行与资源 → 向量服务」设置，也可通过 `AEGISS_EMBEDDING_URL`、`AEGISS_EMBEDDING_MODEL`、`AEGISS_EMBEDDING_DIMENSIONS` 和可选的 `AEGISS_EMBEDDING_API_KEY`、`AEGISS_EMBEDDING_CA_FILE` 配置。根地址和 `/v1` 自动补全到 `/v1/embeddings`，其他路径按完整接口处理，不跟随重定向。填写服务实际返回的维度。默认要求 HTTPS。只在可信网络中启用「允许局域网 HTTP」或设置 `AEGISS_EMBEDDING_ALLOW_HTTP=1`，仅支持私网或回环 IP，密钥和文本将明文传输。修改地址或 CA 时需同时重新输入或清除密钥。

数据库管理员在应用库执行 `CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA public;` 后，重新保存配置或重启。用「测试已保存连接」检查模型、鉴权及向量维度。未启用扩展时仍可测试模型连接，但无法建立语义索引。

领域可下载脱敏 JSON 摘要，或在配置独立的 `AEGISS_PROJECT_ARCHIVE_KEY` 后下载加密摘要归档。归档密钥使用随机 32 字节的标准 Base64 编码。归档格式头为 `AEGISS-PROJECT-SUMMARY\0v1\0`，随后是 Go 标准库的带随机 nonce 的 AES-256-GCM 密文，格式头参与认证。归档内容是领域及其最近的任务、运行和使用过的技能元数据。整机数据库与文件的恢复演练见下方[一致性恢复演练](#一致性恢复演练)。 [Go AES-GCM 随机 nonce 接口](https://pkg.go.dev/crypto/cipher#NewGCMWithRandomNonce)

同架构版本替换演练使用 `python3 scripts/smoke-file-runtime.py <原版二进制> --workbench --candidate <候选二进制>`。脚本在全新测试库创建成果，依次切换到候选版本和原版，核对运行状态、事件位置和成果内容。此演练要求两个二进制支持同一数据库结构。

可在主向量配置之外使用 `AEGISS_EMBEDDING_STANDBY_` 前缀配置第二套备用实例向量服务及维度，用于无中断重建语义索引。缺少扩展或服务时自动使用基础全文与知识图谱检索。数据库是领域记忆的权威存储，`projects/<id>/memory/memory.md` 和 `facts/` 可通过工作台重建。

## 公开资料来源

在 `AEGISS_DATA_DIR/public-sources.json` 中按领域 ID 登记可公开获取的固定 HTTPS 页面。文件由实例管理员维护，使用仅本人可写的权限。标签应使用网页正文中出现的产品原名。配置不需要重启，移除来源会阻止后续的相关读取与核验。仅登记无需登录且可信的公开静态页面。不得填入密码、令牌、内部资源、任意代理或含查询参数的地址。运行时不跟随跳转，不执行页面脚本，单页限制 3 MiB。动态页面或正文不足会等待处理。

目录授权与数据库分开保存。备份时单独保留目录，恢复到新实例时逐项核对领域映射后重新登记。该目录在数据根下，避免把它放入领域上传路径。完成的任务保留带时间、页面摘要的文本摘录。

## 长期目标与模型链

在「系统 → 模型与角色 → 角色模型」配置全局模型，在 `/approvals/` 配置工具拦截规则和模型复核。分层计划可指定子目标结构或让指定子角色为其生成文件步骤。单个 Run 的子规划最多两层、最多八个子会话、最多两个并发模型调用。Worker 同 Run 最多同时领取两个文件步骤。

定时使用 IANA 时区和当地时间。默认窗口 60 分钟，错过时默认补最近一次，最长记录 31 天内的待补时隙。窗口控制新 Run 入队，关闭或暂停目标会停止其新增 Run，已在途运行仍可使用现有运行控制。目标固定一个任务修订，任务改版后可按新修订创建目标。事件目标支持领域输入事件、Webhook 和上游完成。相同内容摘要只产生一个目标事件。

外部 Webhook 按接收地址中的领域 ID 校验该领域的 Bearer 令牌。详见 [Webhook 事件](#webhook-事件)。事件只携带来源、事件键和版本元数据。实际执行由事先创建的目标及其固定任务修订决定。

「模型与角色 → 调用与规划策略」仅供查看。模型池在连接失败时最多重试 3 次，依次等待 0.5、1、2 秒。支持空响应重试的接口最多重试 2 次，依次等待 0.5、1 秒。回退后仍遇到可重试的临时故障，意图最多重试 2 次，每次等待 3 秒。连续 3 次临时故障触发熔断，冷却依次为 1、5、30 分钟，后续保持 30 分钟。明确的密钥无效和余额不足会立即触发熔断。成功后重置计数。

实例和模型池连接测试均限 30 秒。非流式规划单次限 120 秒，流式规划不设固定总时限，仍受任务截止时间约束。上一轮结束后无事件时，Planner 每 10 分钟巡检一次。Worker 回报会提前唤醒 Planner，同一批通知合并 800 毫秒。

运行模型可通过 `AEGISS_LLM_*`、`AEGISS_LLM_FALLBACK_*`、`AEGISS_LLM_ALTERNATE_*` 配置，可为每项配置 `PROVIDER`、`BASE_URL`、`MODEL`、`API_KEY` 和可选代理。Web 列表可新增更多模型。首次初始化空模型池时，主模型、回退顺序和排除名单分别读取 `AEGISS_LLM_PRIMARY`、`AEGISS_LLM_FALLBACK_ORDER`、`AEGISS_LLM_EXCLUDED`。所有模型名须不同。锁定角色模型时，仅使用该模型。每路模型可选配一对 `INPUT_MICROS`、`OUTPUT_MICROS`，单位为每 token 的整数微美元。

模型调用记录包含用量和可选的费用估算。未填写单价也可以运行。服务不会按费用暂停任务，模型提供方仍可能收取费用。Chat 可选保存领域会话，Plan 预览不写入计划。更换模型只影响后续已授权的规划请求。

## 证据验收与市场研究

当前工作台在「模型与角色」或「领域管理」中[配置 Agent 工具](11-WebUI.md#agent-工具)。交付证据审核与[工具审批](08-PermissionsAndIsolation.md#工具审批)分开。验收复用 Planner 的模型配置，`evaluation.judge` 可启用独立证据评审，通过后自动完成；缺配置、超时或无效引用会阻止自动通过。

使用市场研究时，把包含合约规则版本、资料时点、可执行报价及深度、费用和概率区间的 JSON 登记为领域资料。报告根据固定快照计算每份合约的预期净值与回报率区间。结算资料另行上传并引用已完成的预测 Run，生成独立复盘和样本校准。

## 构建与更新

- `build.sh` 负责前端构建、静态资源同步到 `server/runtime/webui/dist`、多平台 Go 编译、版本注入与 ZIP/SHA256SUMS 打包（支持 `--version <TAG>`，且 `SHA256SUMS` 按当前 `AEGISS_BUILD_VERSION` 精确匹配产物，避免混入旧版本压缩包）。
- 手动发布到 GitHub Release 可使用根目录 `./release.sh` 或 GitHub Actions `Release` 工作流（`.github/workflows/release.yml`）：
  - **本地直传（`./release.sh <VERSION> --local`，默认）**：执行 `go vet`/`go test` 与前端静态检查，调用 `./build.sh --release --version <TAG>` 输出至隔离目录 `dist/releases/<TAG>/`，校验 `SHA256SUMS` 与本机 `-version` 后，通过 `gh release create --draft` 上传全量 `.zip` 与 `SHA256SUMS`，再原子调用 `gh release edit --draft=false` 正式对外可见（兼容 `selfupdate` 自升级的 `SHA256SUMS` 与 `aegiss-<版本>-<os>-<arch>.zip` 命名约定）。支持 `--draft`、`--prerelease`/`--no-prerelease`、`--overwrite`、`--push`、`--dry-run`、`--skip-build`、`--skip-tests` 与 `--notes-file`。
  - **远程调度与网页触发（`./release.sh <VERSION> --ci` 或 Actions `workflow_dispatch`）**：支持新旧 Tag（未预先推送 Tag 时自动基于 `target_ref` 或当前分支创建发布）、`draft`、`prerelease`（`auto`/`true`/`false`）、`publish_docker`（按需推送 `ghcr.io/<owner>/aegiss` 与 `ghcr.io/<owner>/aegiss-sandbox`，草稿或预发布不会移动 `:latest`）及 `overwrite_release`。当通过 `push` tag 触发时，若对应版本已正式发布则自动跳过重复构建。
  - **发布说明生成（`scripts/release-notes.sh`）**：自动从 `CHANGELOG.md` 提取对应版本段落并附带预编译包校验指引与 GHCR 镜像说明。
- 更新前检查发行清单与 SHA-256 校验和、磁盘空间和数据库兼容性。停止新增工作，待在途步骤结算后制作同水位备份。原生更新保留上一个二进制，Compose 部署由 `./update.sh` 创建快照并在健康检查失败时自动回滚。
- 启动新实例时，程序自动执行缺失的数据库迁移并核验版本、静态前端、登录与健康状态。

原生自动换装采用显式启用。停止服务并制作恢复点后，以审阅过的 Aegiss 候选文件 SHA-256 调用 `aegiss-recovery stage-update -data <数据目录> -current <已安装程序> -candidate <候选程序> -sha256 <摘要>`，并由守护进程以 `AEGISS_SELFUPDATE=1` 启动。换装及回退以退出码 75 请求重启。候选启动后的前 30 秒处于只读，连续三次启动失败时回退。自动换装要求两端二进制与数据库迁移版本一致。

Compose 同结构更新也可使用 `./update.sh --upgrade`（或 `scripts/compose-update.py`）。涉及迁移变更时，建议先保留恢复点并在独立副本验证，再执行更新。

## 数据生命周期

| 类别 | 默认策略 | 保护要求 |
|---|---|---|
| 核心配置、任务概要、验收、决定、长期知识与最终成果 | 长期保留 | 有明确删除请求时先做影响分析 |
| 完整活动与会话 | 90 天后归档 | 归档含索引、时间、摘要及恢复入口 |
| 模型原始请求响应 | 按需开启，启用后默认 14 天 | 写前脱敏，按领域隔离，普通遥测只留元数据 |
| 尝试目录与临时工作区 | 结束 7 天后清理 | 先登记交付物并确认无活跃租约与引用 |
| 失败实验中间文件 | 30 天后清理 | 长期保存协议、参数、结果、失败原因和必要复现引用 |
| 系统日志 | 按时间与总量滚动 | 审计和未决操作单独保留 |
| 备份 | 每日加密备份，建议 7 日、4 周、3 月分层 | 最近一次验证可用的恢复点受保护 |

后台清理过程先输出预估清单，检查领域锁、归档、检查点、实验、成果、能力来源和未决回执。标记后在真正删除前重新核验，记录审计。仅回收 Aegiss 管理的副本，外部仓库和用户原目录始终由用户管理。磁盘不足时优先告警、限制新实验和大文件写入，确保仍能记录执行回执。

已实现的清理入口为 `aegiss-recovery prune -data <数据目录>`。以最近租约截止时间为年龄下界，最少保留七天。审阅清单后用同一参数加 `-apply <清单 SHA-256>` 执行，清单发生变化时重新预览。`retention-lock -project <ID> -reason <原因>` 为领域设置保留锁，`-remove` 用于释放。清理阶段以暂存日志续接中断，数据库历史和已引用文件供核查。其他周期归档和分层留存可按部署维护流程安排。

## 一致性恢复演练

先用 `go build ./cmd/aegiss-recovery` 构建恢复工具。配置 `AEGISS_PG_DSN` 后，运行 `./aegiss-recovery inventory -data <数据目录>` 生成系统文件清单，加 `-project <ID>` 可限定到单个领域。命令在只读事务中记录数据库水位，检查数据根实例标识、领域作用域、文件大小和 SHA-256。检查通过时输出 JSON 清单。使用新测试库运行 `python3 scripts/smoke-recovery-inventory.py ./aegiss ./aegiss-recovery` 可复测。

生成保存在独立位置的密钥，用 `keygen -output` 的标准输出作为备份公钥。备份、恢复、实际清理和升级暂存使用维护锁，先停止对应 Aegiss 服务。备份流以 age 加密，文件校验与数据库导出共享同一个快照。pgvector 索引和记忆投影可重建，外部连接需重新核对。整机恢复保留数据库实例标识与账户，单领域恢复分配新的实例标识并要求重新初始化本人账户。单领域内部保留引用 ID，因此应恢复到独立新库和新数据目录。 [age Go 加密库](https://pkg.go.dev/filippo.io/age)

```sh
recipient=$(./aegiss-recovery keygen -output "$identity_file")
./aegiss-recovery backup -data "$data_dir" -output "$archive" -recipient "$recipient"
AEGISS_PG_DSN="$empty_database_dsn" ./aegiss-recovery restore \
  -input "$archive" -identity "$identity_file" -data "$new_data_dir"
```

加 `backup -project <ID>` 生成单领域归档。启动恢复实例可登录核对成果和未决记录，HTTP 健康响应含 `X-Aegiss-Recovery: read-only`。审阅后停止该实例，使用 `activate -data <恢复目录> -backup-id <归档 ID>` 确认激活。已恢复的调度和在途运行需要逐项恢复。待确认的外部写入在重新连接后按原操作键对账。

1. 阻止新派发和清理，等待已确认的写操作收尾。锁定数据库快照与文件引用水位，记录在途未知操作。数据库导出和不可变文件清单共享恢复点 ID。外部数据库、在线服务和原仓库单列为外部依赖。
2. 备份包含清单、迁移版本、数据导出、受管文件、能力版本包和校验摘要。整体加密并分开保管解锁材料。单领域导出默认剔除密钥、会话、审批票据及其他领域数据，附上需重新连接的资源列表。
3. 恢复到隔离目录和新数据库，关闭定时触发与自动进化。核对产品标识、架构版本、全部摘要、引用完整性和越域检查。单领域使用独立的实例标识和数据根，保留领域内 ID、外键及路径。已有目标库继续独立运行。
4. 重建可派生索引和记忆文件，核对节点与凭据引用。重新检查触发游标、未决回执以及恢复点之后已经发生的外部写入。无法判定的领域保持阻塞。抽取一个完整 Run 验证来源和成果下载。
5. 校验通过后在维护窗口切换服务与数据根，保留前一恢复点。重新授权外部连接后逐项开启自动化。记录实际恢复时长、备份水位与可能缺口。损坏包、密钥不可用、版本不兼容任一失败时保持当前实例运行或维护状态。

## 上线观测

按领域展示队列延迟、活跃租约、等待原因、事件积压、未决写入、工作区与磁盘、数据库连接、模型费用、失败比例和能力退化。出现副作用结果未知、隔离异常或恢复校验失败时先切断对应范围的新派发，再按操作 ID 和水位核查。每个版本形成一份可复查的安装、升级、失败回退和恢复报告。

[返回总览](00-Overview.md) · [文档索引](../README.md)

### 开放目标直接读取官网

用户在普通 Auto 任务的目标、描述或有效主会话纯文字消息中提供的完整 HTTPS 地址可直接读取，无需加入领域目录。仅使用公网域名和默认 HTTPS 端口，不接受含账号、查询参数、片段或自定义端口的链接。只读所给页面，不跟随重定向，不使用登录凭据，不运行脚本。单页最多 3 MiB，每轮连同领域目录最多六页。网址会显示在任务记录中，切勿提交含敏感信息的链接。选择固定来源的专用对比模板仍按原领域目录校验。

若本机网络代理将域名全部解析为 198.18.0.0/15 内的虚拟地址，可在服务进程环境中设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`。默认关闭。开启后，仅在所给域名的本机解析结果全部属于该地址段时，向 Google Public DNS 的 HTTPS 接口查询域名的 A 记录。查询不包含路径或任务正文。连接器只拨号到检查过的公网地址，按原域名验证证书。服务重启时需保留该环境变量。
