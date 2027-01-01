# Aegiss

[简体中文](README.md) · [Release notes (v1.2.0)](CHANGELOG.md) · [Docs index](docs/README.md) · [Deployment guide](docs/Aegiss/15-Deployment.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

Aegiss is a self-hosted task workbench. Organize one-off and continuous long-running tasks by domain, follow the planner and workers in their sessions, and review goals, evidence and files. The single binary embeds the static web application with least-privilege isolation and encrypted secret storage by default.

## Key Capabilities

Organize tasks, conversations, artifacts and memory by domain. The sidebar opens **Tasks**, **Conversations**, **Artifact library**, and **Memory & knowledge graph**.

![Task list](assets/readme/en/tasks-list.png)

![Workbench layout](assets/readme/en/flow-workbench.png)

### Tasks & Continuous Execution

Standard tasks and continuous research are unified into a single **Task** model capable of tracking any one-off or long-running objective (product tracking, cross-platform arbitrage pursuit, ongoing penetration testing, etc.). The Planner splits goals and dispatches Workers; sessions show live progress, evidence, and side questions.

When creating a task (or anytime later under **Continuity & history**), you can configure:

- **Four trigger modes**: `manual` (push a next run with optional extra instructions), `continuous` (auto-follow-up after each achieved run with a configurable cooldown and optional max-run cap until `goal_fulfilled=true` or a run pauses/fails/cancels), `schedule` (weekly or every N days/hours with timezone), and `event` (triggered by domain extension HTTP/MCP events).
- **Cross-run continuity**: defaults to advancing a new revision **in place on the original task** (`workspace_mode="in_place"`; legacy `"inherit"` maps to `in_place`), reusing the complete task workspace with zero copying (preserving scripts, caches, and large datasets without truncation or redundant rebuilds) while keeping isolated per-run `research_fires` budgets, approval notices, archived run history restricted to actual executions (`exploration_revisions.run_archived`), delivery snapshots (`exploration_deliveries(exploration_id, revision)`), and `ExecutionDiff` comparisons by `id:rev` (deleting an archived in-place run detaches linked knowledge provenance while preserving confirmed knowledge and withdrawing entries backed by non-confirmed sources). You can still switch to `clean` mode to launch an isolated fresh task and empty workspace each run. `[Continuous Task Context]` (prior `handoff`, per-run `extra_instructions`, and event payloads) is injected dynamically at runtime without mutating the root task `description`, paired with a guard that pauses for operator confirmation instead of silently rebuilding unexpectedly missing deliverables. Upgrades accept both the earlier production and `main` `000101` migration checksums, automatically migrate valid historical continuous-research report bodies into the artifact library and rewrite their `report_index`, and Planner persists structured handoff state via `save_continuity_state` (`progress_summary`, `persistent_state` JSON, `next_actions`, and `goal_fulfilled`).
- **Unified conversational planning**: `@research_planner` has been merged into the built-in domain expert `@auto`, which can inspect the domain and create or configure continuous tasks directly.

Tasks also support restricted writes or Turbo mode, and legacy `/research/` links automatically redirect to `/tasks/`. Worker timeouts use a **tiered auto-recovery policy** by default: read-only operations and local workspace writes/sandbox `Bash` (`Write`/`Edit`/`MultiEdit`/`Delete`/`NotebookEdit`/`Bash`) stay open on timeout so the Planner can inspect the workspace and recover automatically, while high-risk external writes (trading, wallet, external MCP) still trigger a protective pause for operator review (set `AEGISS_STRICT_TIMEOUT_PAUSE=1` to pause on any non-read-only unconfirmed receipt). Consecutive timeouts without new confirmed facts pause automatically at `AEGISS_WORKER_TIMEOUT_STREAK_LIMIT` (default `3`, `0` disables) to prevent infinite retry loops. On graceful shutdown or restart, Aegiss shuts down active runtimes with the `server_shutdown` cause before cancelling the background context so unfinished intents return to `open` and resume after restart instead of being marked `stopped`.

![Task session](assets/readme/en/task-session.png)

![Task execution](assets/readme/en/flow-task.png)

### Artifacts, memory and skills

The artifact library holds uploads and task publications, with preview, edit and Git history. Published files are read-only for tasks in the same domain and mount at `/library` in the sandbox. Wallet artifacts show only the alias and receiving addresses. Memory and the knowledge graph store conventions and facts, then recall reviewed entries by domain.

![Artifact library](assets/readme/en/artifacts.png)

Built-in `playwright-cli` is enabled by default. `tether-wdk`, `bitget-wallet`, `polymarket`, `kalshi` and `prediction-arbitrage` start disabled and can be turned on when needed.

![Skills and MCP](assets/readme/en/skills.png)

### Approvals and isolation

All domains share one set of approval rules. Turbo lets already granted native trading tools skip per-call confirmation and writes an audit record. Hard deny always wins, and Bash still uses the normal approval path. Commands run in a local or Docker sandbox. Signing operations use a dedicated temporary container.

![Approval rules](assets/readme/en/approvals-rules.png)

![Approvals and isolation](assets/readme/en/flow-sandbox.png)

## Quick start

These commands target macOS and Linux. Tasks require a configured model. Choose one setup and a sandbox, then open the [local workbench](http://127.0.0.1:8585/).

| Environment | Setup |
| --- | --- |
| PostgreSQL is already running | [Native](#native) with a prebuilt ZIP or source |
| Start PostgreSQL and Aegiss together | [Docker Compose](#docker-compose) with the repository's Compose file |

To build from source, start in the Aegiss source directory containing `cmd/aegiss`. Install Bash, Go 1.26.12 or later, Node.js (24 recommended), npm, and rsync, and make sure the service account can run `git` (the artifact library uses a local Git history). `./build.sh` statically exports the workbench, embeds it into the single binary, and compiles the recovery tool. `./install.sh` and `./update.sh` manage Docker/local installation, snapshot upgrades, and rollbacks.

### Sandbox choices

Task commands, standalone conversations, and signing operations use different sandboxes. Pick a backend for the deployment, then prepare the images required by the skills you enable.

| Scenario | Sandbox | Notes |
| --- | --- | --- |
| Native (default) | Local sandbox `AEGISS_SANDBOX_MODE=local` | macOS uses `sandbox-exec`; Linux uses `bwrap` (bubblewrap) |
| Native with Docker sandboxes | `AEGISS_SANDBOX_MODE=docker` | Needs a local Docker engine and the standard sandbox image |
| Docker Compose (default) | `docker-proxy` + standard sandbox image | `AEGISS_SANDBOX_MODE=docker`, workspaces shared through `AEGISS_HOST_DATA_DIR` |
| Enable `bitget-wallet` | Wallet sandbox image | `Dockerfile.sandbox.wallet`, set `AEGISS_WALLET_SANDBOX_IMAGE` |
| Enable `tether-wdk` | WDK signing sandbox image | `Dockerfile.sandbox.wdk`; signing runs in a dedicated temporary container, set `AEGISS_WDK_SANDBOX_IMAGE` |
| Enable Polymarket account or trade | Polymarket sandbox image | `Dockerfile.sandbox.polymarket`, set `AEGISS_POLYMARKET_SANDBOX_IMAGE`; public read-only market tools run in the main process |
| Enable `kalshi` | Native tools in the main process | Uses the domain credential `kalshi.api_key` |
| Browser automation | Browser worker image | Run `./scripts/ensure-browser-worker.sh` to build `aegiss-browser-worker:local` |
| Sign-in and configuration only | `--no-sandbox` | The Compose app image does not include `bubblewrap`, so Agent `Bash` and local `stdio` MCP are unavailable |

The standard task sandbox image is built from `Dockerfile.sandbox` and selected with `AEGISS_SANDBOX_IMAGE`. Wallet, WDK, and Polymarket write operations need Docker sandboxes plus the matching dedicated image.

### Native

This example assumes your current user can connect to a local PostgreSQL server (tested with 16) and create a database. Local sandboxes need `sandbox-exec` on macOS and `bubblewrap` on Linux.

1. **Prepare the binaries.** If you have a ZIP for your platform, verify its SHA-256 against the supplied checksum, extract it, and enter the directory containing `aegiss` and `aegiss-recovery`. Skip to step 2. For a source build, run the following commands.

   ```bash
   ./build.sh
   cd "dist/aegiss-$(go env GOOS)-$(go env GOARCH)"
   ```

2. **Create the database once and start the service.** Aegiss applies migrations and pairs the database with the data directory on first startup.

   ```bash
   createdb aegiss
   export AEGISS_PG_DSN='dbname=aegiss'
   export AEGISS_DATA_DIR="$HOME/.aegiss/data"
   ./aegiss
   ```

   If you already have a dedicated empty database, skip `createdb` and set `AEGISS_PG_DSN` to its connection string, such as `postgresql://aegiss:YOUR_PASSWORD@127.0.0.1:5432/aegiss?sslmode=disable`. You can also use `config.example.json` to create `config.json` beside the binary. The environment variable takes precedence.

Stop with `Ctrl+C`. To restart in a new shell, set the same database and data directory variables and run `./aegiss`. To change the port, run `./aegiss -addr 127.0.0.1:8686`.

Native deployments use the local sandbox by default. To use Docker sandboxes instead, build the standard image and set:

```bash
docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .
export AEGISS_SANDBOX_MODE=docker
export AEGISS_SANDBOX_IMAGE=aegiss-sandbox:local
```

If you need wallet, WDK, or Polymarket capabilities, build the matching dedicated images from [Sandbox choices](#sandbox-choices).

For local, tunnel and LAN access together, run `./aegiss -addr "127.0.0.1:8585,192.0.2.10:8585"`, replacing the second IP with your LAN address. You can also set `AEGISS_LISTEN` to the same list. Point DNS or a forwarding endpoint at either listener. Use plain HTTP only on trusted networks; when running behind a trusted HTTPS reverse proxy, set `AEGISS_TRUST_PROXY=1`.

### Docker Compose

Install Docker, Compose, and OpenSSL. The included stack runs PostgreSQL 16, the least-privilege `docker-proxy`, and Aegiss with isolated Docker sandboxes enabled by default (`AEGISS_SANDBOX_MODE=docker`, `AEGISS_SANDBOX_TRANSPARENT=false`) so standalone chats and task Workers have working `Bash` and internet access out of the box. You can run `./install.sh --docker` directly, or run the command below once from the repository root to populate a random database password, `AEGISS_DOCKER_PROXY_TOKEN`, and an absolute `AEGISS_HOST_DATA_DIR` without overwriting an existing `.env`.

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

If you have an image archive for your architecture, load it with `docker load -i filename.tar.gz`, set `AEGISS_IMAGE` in `.env` to the loaded image name and version tag, and skip the build below.

For a source build, compile a Linux binary for the Docker engine's architecture, then build both the main image and the standardized sandbox image (`aegiss-sandbox:local`):

```bash
./build.sh --target "linux/$(docker version --format '{{.Server.Arch}}')"
docker build -t aegiss:local .
docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .
```

Build dedicated sandbox images for the skills you enable (skip unused images):

```bash
docker build -f Dockerfile.sandbox.wallet -t aegiss-sandbox-wallet:local .
docker build -f Dockerfile.sandbox.wdk -t aegiss-sandbox-wdk:local .
docker build -f Dockerfile.sandbox.polymarket -t aegiss-sandbox-polymarket:local .
```

Create the isolated sandbox bridge network once if it does not exist yet (`./install.sh` / `./update.sh` create it automatically):

```bash
docker network create --driver bridge --opt com.docker.network.bridge.enable_icc=false --label aegiss.managed=true aegiss-sandbox
```

Start the stack and wait for the database health check.

```bash
docker compose up -d
docker compose ps
```

Use `docker compose logs -f aegiss` to inspect logs, `docker compose stop` to stop, and `docker compose up -d` to start again. Keep `.env`, the `postgres_data` volume, and the host `AEGISS_HOST_DATA_DIR` directory (`docker compose down -v` deletes database volumes). When upgrading from an older deployment that used the legacy `aegiss_data` named volume, copy its contents into `AEGISS_HOST_DATA_DIR` while stopped:

```bash
docker run --rm -v aegiss_aegiss_data:/from -v "$(pwd)/data:/to" alpine sh -c 'cp -a /from/. /to/'
```

If port 8585 is busy, change `AEGISS_PORT` in `.env` and run `docker compose up -d` again. For sign-in and configuration without running commands, `./install.sh --no-sandbox` or `AEGISS_SANDBOX_MODE=local` is supported. To use `Bash` in Docker deployments, keep `AEGISS_SANDBOX_MODE=docker`, `docker-proxy` (which defaults to `AEGISS_DOCKER_PROXY_USER=0:0` in Compose so Linux hosts can access `/var/run/docker.sock`), and an absolute host path for `AEGISS_HOST_DATA_DIR`.

## Run your first task

Open the [workbench](http://127.0.0.1:8585/). You can also run `curl -fsS http://127.0.0.1:8585/api/health` in another terminal. Look for `"status":"ready"` and, before account setup, `"setup_required":true`. Adjust the URL if you changed the port.

1. Set an administrator password of at least 10 characters and no more than 72 UTF-8 bytes. Create a domain from the sidebar.
2. In **System → Models & roles → Model catalog**, add and test a model. Models configured by environment variables appear automatically with the **Imported from environment** label. Drag models under **Fallback order** or disable individual models with the switch. The first available model is the default. Environment keys stay on the host.
3. In **Tasks**, select **New task**. Try “Create hello.txt containing hello world in the task workspace and read it back to verify.” Set the optional worker limit and deadline, then select **Create and start**.
4. Follow the sessions, review the task overview (featuring a goal-focused final summary synthesized from achieved goals and findings in plain, human-friendly language with all process/intermediate data omitted and only final decision-useful data retained, revision-grouped delivery snapshots deduplicated by filename and SHA-256 with merged goal links, delivery timestamps, file sizes, and older distinct-content versions collapsed under the latest version), and check the delivered file. See the [workbench guide](docs/Aegiss/11-WebUI.md) and the [V3 user guide](docs/Aegiss/V3-User-Guide.md).

## Optional configuration

Sign in and open [System Settings](http://127.0.0.1:8585/settings/). Search by feature or environment variable name. **Save & apply** updates new requests and newly claimed work. Nonempty environment overrides lock the corresponding fields. See [settings and backups](docs/Aegiss/15-Deployment.md#web-系统设置).

| Feature | Setup |
| --- | --- |
| Chat and model planning | Under `/api/v1/llm/profiles` or **Models & roles → Model catalog**, add a model, select the provider (streaming SSE and SDK retries enabled by default), fetch upstream `/models` via `/api/v1/llm/models/fetch`, or run unsaved connectivity checks via `/api/v1/llm/test-draft` before saving. Supports PostgreSQL-backed failover pools, circuit-breaker health (`/api/v1/llm/health`, with prominent red/amber alert banners and badges in **Model catalog** highlighting failures, trip counts, and active fallback takeover when a model trips or fails over; upstream content-policy rejections such as `1301`/`content_filter` fail over for the single request without tripping the healthy primary breaker), read-only call and planning policies (`GET /api/v1/llm/retry-policy`), and optional request and response recording that may contain sensitive content (`/api/v1/llm/records`). Choose any primary model, reorder fallbacks or exclude profiles from automatic fallback. Optional input and output prices enable cost estimates. |
| Browser automation | Run `./scripts/ensure-browser-worker.sh` on the native host and restart the service; the Worker is granted access to the built-in `playwright-cli` skill by default. The v3 image supports screenshots, PDF, tabs, viewport changes, console output, video and traces. Agents can open public HTTPS URLs directly. If a local proxy uses Fake-IP (`198.18.0.0/15`), configure the global proxy under **Settings → Execution → Network proxy** or set `AEGISS_PUBLIC_DNS_FALLBACK=google` when launching natively (`./update-restart.sh` enables it by default); the public browser relay sends a standard browser `User-Agent`, surfaces Fake-IP blocks, and stops repeated retries on consecutive action failures. See [Playwright CLI](docs/Aegiss/15-Deployment.md#playwright-cli). |
| File steps and task sandbox | All seven predefined file operations run in process. Configure task and chat command sandboxes under Settings → Execution → Task sandbox. Docker Compose enables `docker-proxy` + `Dockerfile.sandbox` by default (`AEGISS_SANDBOX_MODE=docker`, `AEGISS_SANDBOX_TRANSPARENT=false`) and shares workspaces via `AEGISS_HOST_DATA_DIR` (Agent/Planner prompts and sandbox `Bash`/MCP spill paths consistently expose `/workspace` and block cross-session/cross-task paths); sandboxes preserve standard DNS/outbound internet access by default, automatically inherit the global outbound proxy when `AEGISS_SANDBOX_PROXY_URL` is unset (rewriting loopback hosts to `host.docker.internal`, with `docker-proxy` permitting `host.docker.internal:host-gateway`), and optionally accept explicit `AEGISS_SANDBOX_PROXY_URL` / `AEGISS_SANDBOX_DNS` overrides. Wallet, WDK, and Polymarket use their dedicated sandbox images. Workers clone repositories in their own working directories as needed. |
| Global outbound proxy | Configure one shared outbound proxy for all Agent network egresses under **Settings → Execution → Network proxy** or via `AEGISS_GLOBAL_PROXY` (`http://`, `https://`, `socks5://`, `socks5h://`) and `AEGISS_NO_PROXY`. Covers `WebFetch`, `web_search`, `playwright_cli` public browser relay, public page fetch, remote & local/sandbox MCP servers, local & Docker sandbox `Bash`, and embeddings (LLM models, Jev reviewers, and system self-update keep their own isolated proxy fields). Changes hot-reload immediately on save and support one-click **Test saved connection** without confirmation dialogs. Loopback hosts (`localhost`, `127.0.0.1`, `::1`) bypass the proxy automatically; proxy URL fields display in plain text unless embedded `user:pass@` credentials are present; `AEGISS_WEBFETCH_PROXY` and `AEGISS_SANDBOX_PROXY_URL` inherit the global proxy when blank; in Docker deployments use `http://host.docker.internal:<port>` and enable Allow LAN on your host proxy, or clear the proxy and set `AEGISS_PUBLIC_DNS_FALLBACK=google` for pure TUN Fake-IP (`198.18.0.0/15`) mode. |
| Web search & page fetch | Built-in `web_search` and `WebFetch` tools: configure Tavily, Brave Search, Serper, or self-hosted SearXNG independently under **Settings → Execution → Web search** or via `AEGISS_WEBSEARCH_TAVILY_*`, `AEGISS_WEBSEARCH_BRAVE_*`, `AEGISS_WEBSEARCH_SERPER_*`, and `AEGISS_WEBSEARCH_SEARXNG_*` (SearXNG needs only a base URL with no API key, and Compose includes an optional `docker compose --profile searxng up -d` service at `http://searxng:8080` with Allow LAN HTTP; DuckDuckGo requires zero configuration), while `auto` mode selects and automatically falls back across `Tavily → Brave → Serper → SearXNG → DuckDuckGo` on timeout, rate-limit, auth, or network errors (explicit provider pinning and per-card connection tests do not fall back; each configured card supports direct one-click connection testing without confirmation dialogs, approval rules, and displays each provider's default official endpoint URL for troubleshooting when Base URL is blank); web search uses **Global outbound proxy** directly; `WebFetch` blocks loopback/private/metadata IP ranges by default (`AEGISS_WEBFETCH_ALLOW_PRIVATE=1` overrides on trusted labs) and resolves proxies via `AEGISS_WEBFETCH_PROXY → Global proxy → HTTPS_PROXY`, bypassing Fake-IP DNS errors when proxied. |
| MCP connections | Configure live `stdio` (local or sandbox), `http`, or `sse` MCP servers under `/api/v1/mcp-servers` or **Skills & MCP → MCP services**. Enabled services with empty tool lists are probed automatically. Use `POST /api/v1/mcp-servers/{id}/discover` to refresh manually. Pair with `Skill` + `DeferredTools` progressive unlocking (including task Skill usage stats and inline `/skills/*/content` `SKILL.md` editing). |
| Sandbox isolation | Bash commands run inside `toolguard` resource bounds (Planner keeps `Bash`/`Write` access but caps per-call `Bash` timeout via `AEGISS_PLANNER_TOOL_TIMEOUT_S`, default 30s, and blocks compound `sleep > 5s` / loop-polling waits so long collection and receipt-producing calls are delegated to Workers) and confined `/api/v1/sandbox/*` workspaces (`local` or `dockerproxy`-isolated Docker containers with `AEGISS_SANDBOX_ALLOW_NET_RAW=false`, `no-new-privileges:true`, `ReadonlyRootfs: true`, `nosuid,nodev` tmpfs for `/tmp` and `/var/tmp`, and writable `/home/sandbox/.local/bin` removed from `PATH`; both Docker and local sandboxes inject `PYTHONPYCACHEPREFIX`, `PYTHONDONTWRITEBYTECODE=1`, and hardened Git defaults `core.hooksPath=/dev/null`, `core.fsmonitor=false`, `protocol.file.allow=user`; the HTTP control plane rejects requests from sandbox subnets via `IsSandboxSourceIP`, and macOS `local` sandboxes block loopback connections to Aegiss listeners and local PostgreSQL ports), with safe workspace file browsing, editing, and download under `/api/v1/{projects,explorations,conversations}/{id}/files*`, including ZIP download for directories. Continuous tasks default to `in_place` revisions reusing the original task workspace with zero copying (keeping per-run budgets, approvals, and delivery snapshots isolated by `(exploration_id, revision)`), while `clean` mode spawns isolated fresh tasks and same-lineage child tasks automatically gain `domain_library(source_task=...)` read access to prior reports. |
| Multi-turn task runtime & live SSE | Run event-driven explorations via `/api/v1/explorations` (800ms-debounced `Planner`, 10-minute default heartbeat & thinking-only steering retry, startup `RecoverOpen`, two-stage timeout wrapup, in-place restart of cancelled/failed/achieved tasks via `POST /api/v1/explorations/{id}/restart`, dynamic `Worker` pool, budgeted `graph_overview`/`node_detail`/`prove_goal` & isolated trace tools, intent `pause`/`resume`/`rerun`, `coldgraph` compaction, async `MainAgent` for task revision, restart and planner wake-up + `/chat/stop`, zero-poll SSE) and async multi-turn chats via `/api/v1/conversations` (`/stop` cancellation, per-chat `llm_profile_id`, `norma/transcript` resume, and role-isolated `/btw` via `/side-questions`); live server logs stream at `/api/v1/logs/stream`. |
| Approvals | Under **System → Approvals**, configure one set of rules for all domains and inspect decisions and execution results. Resolve requests in tasks, conversations or the approval queue; the task **Approvals** tab displays the task's pending approval queue and approval history directly, and highlights the single execution context when opened from the global queue. See [tool approvals](docs/Aegiss/08-PermissionsAndIsolation.md#工具审批). |
| Optional Jev review | Under **Approvals → Global review settings**, add a Jev instance, test the connection and save the instance. Select the instance under **Reviewer**. You can [simulate the policy](docs/Aegiss/08-PermissionsAndIsolation.md#jev-策略模拟) before enabling **Review unmatched calls with a model**. Save global settings to apply the selection. Instances are encrypted separately and changes apply to the next review without a restart. |
| Deployment, upgrade & rollback | Automated Docker & local setup via `./install.sh` and `./update.sh` (port `8585`, Docker deployments enable `docker-proxy` sandbox by default with `--no-sandbox` fallback, timezone-aware `zh`/`en` prompts, pre-upgrade snapshots with `pg_dump`, auto-rollback on failed health checks, verified by `scripts/deploy_test.sh`); set `AEGISS_TRUST_PROXY=1` behind a trusted HTTPS reverse proxy (`X-Forwarded-Proto`); authentication, webhook, and MCP endpoints enforce per-IP rate limiting and HTTP responses include `X-Frame-Options`, `Referrer-Policy`, and `Content-Security-Policy` headers; plus live runtime metrics & Web self-update orchestration via `/api/v1/system/metrics` and `/api/v1/system/update/*`. |
| Web console | `/tasks/` (unified task list and details supporting one-off and continuous runs via manual, auto-follow-up, schedule, and event triggers, in-place revision continuity (`in_place`), and structured handoff state; restart/stop/delete and pause/resume controls, transcript, inline approval cards, DAG graph, `Steer/Kill`, intent controls, `/btw` dialog, workspace file explorer/editor, task sandbox `reset/remove`; legacy `/research/` redirects to `/tasks/`), `/chat/` (async conversations + `/stop` + profile picker + rename/`/btw` dialogs + session file browser/download; built-in `@auto` designs and manages continuous tasks), `/artifacts/` (artifact library with PDF/Office text extraction, one-time PDFium WASM compilation cache, and per-document 30s timeout isolation), `/knowledge/` (memory and knowledge graph), `/skills/` (global skills, MCP services and agent calls), `/approvals/` (approval history, guard rules, model review), and `/settings/` (global role models, domain management, instance settings, LLM pool + model fetch + draft test, wire record modal, sandbox override persistence, live logs SSE & system metrics/self-update dashboard). All form input, create/edit, selection, and side-question flows use modal dialogs that do not auto-dismiss on outside clicks so unsaved input is preserved. |
| Domain credentials and the Aegiss MCP server | New domains have external MCP access disabled by default. Enable **Allow external MCP clients** under **Domain management → Domain profile**. Configure global tokens under **System Settings → External MCP server → Server settings**. With a global token, pass `project_id` to each domain tool. First startup generates a vault key by default to encrypt domain credentials, stored LLM API keys (`llm_profiles.api_key`), and MCP environment secrets (`mcp_servers.env`) at rest with AES-256-GCM. Back up `.credential-key` in the data directory separately from the database. Check the key source under **System Settings → Access → Encryption keys**. Manage credentials under **Domain management → Domain credentials**. Under **External MCP server**, use **API tokens** to issue and revoke tokens and **MCP audit log** to review external tool calls. Create scoped Bearer tokens via `/api/v1/tokens`, and inspect audit logs at `/api/v1/mcp/audit` for external `POST /api/v1/mcp` calls. `list_tasks` and `spawn_task` operate on workbench tasks, while `list_project_tasks` lists built-in file workflow tasks. See [tools and scopes](docs/Aegiss/10-APIDesign.md#mcp). |
| Recovery and backups | Use the bundled `aegiss-recovery` to [encrypt instance or domain backups](docs/Aegiss/15-Deployment.md#一致性恢复演练) and restore into a new database and data directory, or use **Settings → Domain management** for [single-domain export and import](docs/Aegiss/Domain-Transfer-Plan.md) (file-explorer transfer pins, `age`-encrypted archives, resumable upload, and target-side preflight into a new isolated domain). See the [build, upgrade and rollback procedures](docs/Aegiss/15-Deployment.md#构建与更新). |

Compose stores Web settings on the host directory mounted at `AEGISS_HOST_DATA_DIR`. To pin a setting, pass the variable in `services.aegiss.environment` in the [Compose file](docker-compose.yml) and run `docker compose up -d` again.

If `npm ci` stalls during the sharp Homebrew check on macOS, retry with `SHARP_IGNORE_GLOBAL_LIBVIPS=1 ./build.sh`. Keep the same `--target` argument for a container build.

## Documentation and license

[Docs index](docs/README.md) · [Scripts guide](scripts/README.md) · [Architecture](docs/Aegiss/00-Overview.md) · [V3 user guide](docs/Aegiss/V3-User-Guide.md) · [Contributing](CONTRIBUTING.md) · [Code of Conduct](CODE_OF_CONDUCT.md) · [Security](SECURITY.md)

Aegiss builds on general-purpose infrastructure from ARTEX. See the Git history for prior contributions and [LICENSE](LICENSE) (GNU AGPL-3.0) for the applicable terms.
