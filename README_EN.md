# Aegiss

[简体中文](README.md) · [Release notes (v1.0.4)](CHANGELOG.md) · [Docs index](docs/README.md) · [Deployment guide](docs/Aegiss/15-Deployment.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

Aegiss is a self-hosted ReAct workbench. Organize tasks by domain, follow the planner and workers in their sessions, and review goals, evidence and files. The single binary embeds the static web application with least-privilege isolation and encrypted secret storage by default.

## Key Capabilities

- **ReAct Tasks & Multi-Turn Collaboration**: Track the Planner and concurrent Workers (with color-coded status badges distinguishing running, done, paused, blocked, exhausted, stopped, and related states), inspect the intent DAG, send `/btw` side questions (in a wide responsive dialog with a pinned prompt bar, dedicated scrollable answer list, and full-width Markdown/table/code block display), and verify goal evidence (when an independent review records multiple passing facts, proving a goal accepts citing multiple supporting facts from that latest review together with its final verdict fact, and reports specific review-gap reasons on failure); all secondary and detail views across the workbench (ReAct task details, continuous research overview/history/results, new research creation branches, memory recall guide, and settings domain details) share a prominent top-left **Back** button (`BackButton` with bordered secondary fill, primary hover highlight, and left-shifting arrow feedback). Chat with the built-in `@auto` technical expert, `@research_planner` research planning agent, or custom [domain agents](docs/Aegiss/11-WebUI.md#独立对话与技术专家) under **Conversations**. The sidebar shows a live spinning indicator next to **ReAct Tasks** or **Conversations** whenever any task or conversation is running (positioned on the top-right corner of the icon when collapsed). Both task sessions and standalone conversations scroll inside fixed-height panels, load the most recent records by default, fetch earlier history on scroll-up, and provide a live Todo button in the session header that opens a dialog with each agent's current `TodoWrite` checklist and completion progress. Standalone conversations also expose **Session files** for browsing and downloading that chat's workspace. When the UI locale is set to Simplified Chinese, Agent responses and exploration graph nodes default to Simplified Chinese without constraining internal reasoning, while the English UI matches the user's input language.
- **Domain Library & Knowledge Graph**: Domain materials and the artifact library are merged into a single Domain Library (`/artifacts/`). Manual uploads and task publications default to published and support inline edit (wide responsive modal; content edits create a new version), preview, download, and delete. A new `wallet` artifact kind (`.bgwkey` binary envelope) supports manual creation/import in the library or Worker creation in task workspaces followed by human-confirmed publishing; UI and LLM contexts expose public alias and EVM/SOL receiving addresses only (never private keys/mnemonics), and all wallet actions are recorded in 2 MiB sharded JSONL audit logs (`GET /api/v1/projects/{project}/wallet-audit`, viewable in the **Wallet audit log** modal). All active files in the Domain Library are automatically read-only visible across every task and domain chat (compact prompt index plus read-only `/library` mount with atomic `latest/` updates and immutable `by-id/<id>/` versions, directly readable/executable via `Read`/`Grep`/`Bash` without manual pinning or importing). Each task workspace (`/workspace`) remains strictly private—the task Files tab shows only that private workspace (keeping the "Import from library" toolbar action while removing the obsolete pin/unpin/dependency/batch-import UI from the artifact library)—until files are explicitly published to the Domain Library. Verify facts and conventions in **Memory & knowledge graph** and recall reviewed entries by domain and applicability. Both the task Memory tab and **Memory & knowledge graph** share an enhanced paginated memory list (configurable 10/20/40 items per page, continuous cross-batch page numbers, direct page jumps, scroll-to-top on page change, and pagination for the task memory usage table); list cards highlight entity-relation headers and core statements while collapsing secondary details (evidence, conditions, aliases, and sources) by default for faster scanning; viewing a historical or specific memory version displays a prominent **Back to list** banner at the top of the list and scrolls into view. On a finished task's Memory tab, "Batch review" lets the memory agent draft forms for pending candidates in bulk (progress counts only successfully drafted entries and displays failed entries separately); check them, then select and save together. The memory and research planning agents can disable or enable thinking in role models; thinking is off by default.
- **Continuous Research**: Browse research series in a paged list (showing period count, latest period status, baseline, and creation date, 10 per page), open a series to inspect period summary and recurring schedules (running new periods either via **Run now** or on schedule; per-period call, token, cost, and runtime limits all support `0` for unlimited, and when a model API succeeds without returning `input_tokens`/`output_tokens`, usage automatically falls back to local UTF-8 estimation so reservations settle and release cleanly; ended recurring research periods cannot be restarted in place and return a clear message directing users to trigger a new run from the recurring plan), delete a series from its detail page (switching domains while that series, its history, or its results comparison is open returns to the new domain list), and navigate via separate **Research history** and **Review and compare results** entries, where **Read report** renders the Markdown preview by default and exports the Markdown report directly (with a namespaced key on the report disclosure so switching comparison versions never duplicates the report toggle; **Compared changes** cards highlight subject/metric titles, semantic change-type badges, and value/delta changes, format semicolon-delimited long values as bulleted lists, collapse source checks by default, and move secondary details such as timestamps, statuses, reasons, sources, and receipts into a details dialog). After clicking **New research series**, choose between two options: (1) use **Conversations → Research planning agent (`@research_planner`)**, which inspects the domain overview, published artifacts, existing research series, and full task details (graph, deliveries, receipts, worker traces, and UTF-8 boundary-safe chunked workspace file reading), dry-run checks specs with `validate_research_series`, returns structured field-level validation issues, enforces a per-turn creation guard to prevent duplicate or placeholder series, confirms every detail with you in chat, and automatically creates the continuous research series (with subject/metric names up to 160 characters and instructions up to 6,000 characters); or (2) create from a template or manually.
- **Global Skills & MCP Services**: Manage `SKILL.md` skills and inspect call history under **Skills & MCP → Skills**; three independent built-in Web3 skills are bundled **disabled by default**: `tether-wdk` (dedicated image `docker build -f Dockerfile.sandbox.wdk -t aegiss-sandbox-wdk:local .`, powered by Tether WDK SDK and `wdk-wallet` CLI with no API key required across Ethereum/Base/Arbitrum/Optimism/Polygon/BSC standard RPCs, supporting BIP-39 wallets, balances, quote-first transfers, Velora swaps, USD₮0 cross-chain bridges, contract calls, and EIP-191 signing with in-memory key handling, shared `.bgwkey` envelopes, and 2 MiB sharded audit logs, configurable via `AEGISS_WDK_SANDBOX_IMAGE`), `bitget-wallet` (dedicated image `docker build -f Dockerfile.sandbox.wallet -t aegiss-sandbox-wallet:local .`), and `polymarket` (powered by the official `Polymarket/ts-sdk` `@polymarket/client` with **two-step per-agent layered authorization**: link the `polymarket` skill to an agent first, then selectively enable `polymarket_market` for public read-only market research via Go with zero key access [on by default once linked], `polymarket_portfolio` for read-only EOA positions/orders/previews [default off], and `polymarket_trade` for approval-gated trading and on-chain CTF writes [default off]; uses Polygon EOA `.bgwkey` self-custody and logs all `pm_*` actions to 2 MiB sharded audit logs, with portfolio/trade runner image `docker build -f Dockerfile.sandbox.polymarket -t aegiss-sandbox-polymarket:local .` configurable via `AEGISS_POLYMARKET_SANDBOX_IMAGE`), and `kalshi` (**pure Go native runtime with no extra Docker sandbox image**, enforcing Kalshi read/trading host separation and V2 event-market order endpoints `/portfolio/events/orders*` across both **Production** and **Demo sandbox**; mirrors the three-layer per-agent authorization model with `kalshi_market` for public read-only market research [zero credentials, on by default once linked, with derived implied YES/NO asks and spread], `kalshi_portfolio` for read-only balances/positions/orders/fills/settlements and VWAP/fee order previews [default off], and `kalshi_trade` for approval-gated place/batch/amend/decrease/cancel operations [default off, clearly labeled `[KALSHI DEMO]`/`[KALSHI PROD]`]; stores `{env, api_key_id, private_key_pem}` in the project credential vault under `kalshi.api_key`, signs with Ed25519 or RSA-PSS in memory only, and logs redacted `kalshi_*` events to 2 MiB sharded audit logs). Agents granted `tether-wdk` or `bitget-wallet` (`worker`, `planner`, `mainagent`, `chat`) automatically switch to its dedicated sandbox image and receive strict priority-first guidance (must try `tether-wdk` / `wdk-wallet` first and fall back to alternatives only when invalid or failing; `wdk-wallet` resolves symlinked entrypoints via `realpathSync`). Configure global or domain-scoped `stdio`, `http`, and `sse` [MCP services](docs/Aegiss/15-Deployment.md#mcp-服务) and authorize roles under **Models & roles → Role models** or [domain agents](docs/Aegiss/11-WebUI.md#agent-工具).
- **Sandbox Isolation & Approval Governance**: Enforce global tool approval rules with optional Jev model review; run Docker sandboxes through the least-privilege `docker-proxy` with `CAP_NET_RAW` disabled by default; protect domain credentials, LLM API keys, MCP env secrets, and instance settings with AES-256-GCM encryption and redaction.

## Quick start

These commands target macOS and Linux. ReAct tasks require a configured model. Choose one setup, then open the [local workbench](http://127.0.0.1:8585/).

| Environment | Setup |
| --- | --- |
| PostgreSQL is already running | [Native](#native) with a prebuilt ZIP or source |
| Start PostgreSQL and Aegiss together | [Docker Compose](#docker-compose) with the repository's Compose file |

To build from source, start in the Aegiss source directory containing `cmd/aegiss`. Install Bash, Go 1.26.12 or later, Node.js (24 recommended), npm, and rsync. `./build.sh` statically exports the ReAct workbench, embeds it into the single binary, and compiles the recovery tool. `./install.sh` and `./update.sh` manage Docker/local installation, snapshot upgrades, and rollbacks.

### Native

This example assumes your current user can connect to a local PostgreSQL server (tested with 16) and create a database.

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

If port 8585 is busy, change `AEGISS_PORT` in `.env` and run `docker compose up -d` again. For minimal deployments without Docker sandboxes, `./install.sh --no-sandbox` or `AEGISS_SANDBOX_MODE=local` is supported, **but note that the container image omits `bubblewrap`, so Agent `Bash` and local `stdio` MCP will fail in `local` mode**. To use `Bash` in Docker deployments, keep `AEGISS_SANDBOX_MODE=docker`, `docker-proxy` (which defaults to `AEGISS_DOCKER_PROXY_USER=0:0` in Compose so Linux hosts can access `/var/run/docker.sock`), and an absolute host path for `AEGISS_HOST_DATA_DIR`.

## Run your first task

Open the [workbench](http://127.0.0.1:8585/). You can also run `curl -fsS http://127.0.0.1:8585/api/health` in another terminal. Look for `"status":"ready"` and, before account setup, `"setup_required":true`. Adjust the URL if you changed the port.

1. Set an administrator password of at least 10 characters and no more than 72 UTF-8 bytes. Create a domain from the sidebar.
2. In **System → Models & roles → Model catalog**, add and test a model. Models configured by environment variables appear automatically with the **Imported from environment** label. Drag models under **Fallback order** or disable individual models with the switch. The first available model is the default. Environment keys stay on the host.
3. In **ReAct Tasks**, select **New task**. Try “Create hello.txt containing hello world in the task workspace and read it back to verify.” Set the optional worker limit and deadline, then select **Create and start**.
4. Follow the sessions, review the task overview (featuring a goal-focused final summary synthesized from achieved goals and findings, revision-grouped delivery snapshots deduplicated by filename and SHA-256 with merged goal links, delivery timestamps, file sizes, and older distinct-content versions collapsed under the latest version, plus **Revisions and execution** moved to the bottom for troubleshooting), and check the delivered file. See the [workbench guide](docs/Aegiss/11-WebUI.md).

## Optional configuration

Sign in and open [System Settings](http://127.0.0.1:8585/settings/). Search by feature or environment variable name. **Save & apply** updates new requests and newly claimed work. Nonempty environment overrides lock the corresponding fields. See [settings and backups](docs/Aegiss/15-Deployment.md#web-系统设置).

| Feature | Setup |
| --- | --- |
| Chat and model planning | Under `/api/v1/llm/profiles` or **Models & roles → Model catalog**, add a model, select the provider (streaming SSE and SDK retries enabled by default), fetch upstream `/models` via `/api/v1/llm/models/fetch`, or run unsaved connectivity checks via `/api/v1/llm/test-draft` before saving. Supports PostgreSQL-backed failover pools, circuit-breaker health (`/api/v1/llm/health`, with prominent red/amber alert banners and badges in **Model catalog** highlighting failures, trip counts, and active fallback takeover when a model trips or fails over; upstream content-policy rejections such as `1301`/`content_filter` fail over for the single request without tripping the healthy primary breaker), read-only call and planning policies (`GET /api/v1/llm/retry-policy`), and optional request and response recording that may contain sensitive content (`/api/v1/llm/records`). Choose any primary model, reorder fallbacks or exclude profiles from automatic fallback. Optional input and output prices enable cost estimates. |
| Browser automation | Run `./scripts/ensure-browser-worker.sh` on the native host and restart the service; the Worker is granted access to the built-in `playwright-cli` skill by default. The v3 image supports screenshots, PDF, tabs, viewport changes, console output, video and traces. Agents can open public HTTPS URLs directly. If a local proxy uses Fake-IP (`198.18.0.0/15`), configure the global proxy under **Settings → Execution → Network proxy** or set `AEGISS_PUBLIC_DNS_FALLBACK=google` when launching natively (`./update-restart.sh` enables it by default); the public browser relay sends a standard browser `User-Agent`, surfaces Fake-IP blocks, and stops repeated retries on consecutive action failures. See [Playwright CLI](docs/Aegiss/15-Deployment.md#playwright-cli). |
| File steps and task sandbox | All seven predefined file operations run in process. Configure ReAct and chat command sandboxes under Settings → Execution → Task sandbox. Docker Compose enables `docker-proxy` + `Dockerfile.sandbox` by default (`AEGISS_SANDBOX_MODE=docker`, `AEGISS_SANDBOX_TRANSPARENT=false`) and shares workspaces via `AEGISS_HOST_DATA_DIR` (Agent/Planner prompts and sandbox `Bash`/MCP spill paths consistently expose `/workspace` and block cross-session/cross-task paths); sandboxes preserve standard DNS/outbound internet access by default, automatically inherit the global outbound proxy when `AEGISS_SANDBOX_PROXY_URL` is unset (rewriting loopback hosts to `host.docker.internal`, with `docker-proxy` permitting `host.docker.internal:host-gateway`), and optionally accept explicit `AEGISS_SANDBOX_PROXY_URL` / `AEGISS_SANDBOX_DNS` overrides. Workers clone repositories in their own working directories as needed. |
| Global outbound proxy | Configure one shared outbound proxy for all Agent network egresses under **Settings → Execution → Network proxy** or via `AEGISS_GLOBAL_PROXY` (`http://`, `https://`, `socks5://`, `socks5h://`) and `AEGISS_NO_PROXY`. Covers `WebFetch`, `web_search`, `playwright_cli` public browser relay, public page fetch, remote & local/sandbox MCP servers, local & Docker sandbox `Bash`, and embeddings (LLM models, Jev reviewers, and system self-update keep their own isolated proxy fields). Changes hot-reload immediately on save and support one-click **Test saved connection** without confirmation dialogs. Loopback hosts (`localhost`, `127.0.0.1`, `::1`) bypass the proxy automatically; proxy URL fields display in plain text unless embedded `user:pass@` credentials are present; `AEGISS_WEBFETCH_PROXY` and `AEGISS_SANDBOX_PROXY_URL` inherit the global proxy when blank; in Docker deployments use `http://host.docker.internal:<port>` and enable Allow LAN on your host proxy, or clear the proxy and set `AEGISS_PUBLIC_DNS_FALLBACK=google` for pure TUN Fake-IP (`198.18.0.0/15`) mode. |
| Web search & page fetch | Built-in `web_search` and `WebFetch` tools: configure Tavily, Brave Search, Serper, or self-hosted SearXNG independently under **Settings → Execution → Web search** or via `AEGISS_WEBSEARCH_TAVILY_*`, `AEGISS_WEBSEARCH_BRAVE_*`, `AEGISS_WEBSEARCH_SERPER_*`, and `AEGISS_WEBSEARCH_SEARXNG_*` (SearXNG needs only a base URL with no API key, and Compose includes an optional `docker compose --profile searxng up -d` service at `http://searxng:8080` with Allow LAN HTTP; DuckDuckGo requires zero configuration), while `auto` mode selects and automatically falls back across `Tavily → Brave → Serper → SearXNG → DuckDuckGo` on timeout, rate-limit, auth, or network errors (explicit provider pinning and per-card connection tests do not fall back; each configured card supports direct one-click connection testing without confirmation dialogs, approval rules, and displays each provider's default official endpoint URL for troubleshooting when Base URL is blank); web search uses **Global outbound proxy** directly; `WebFetch` blocks loopback/private/metadata IP ranges by default (`AEGISS_WEBFETCH_ALLOW_PRIVATE=1` overrides on trusted labs) and resolves proxies via `AEGISS_WEBFETCH_PROXY → Global proxy → HTTPS_PROXY`, bypassing Fake-IP DNS errors when proxied. |
| MCP connections | Configure live `stdio` (local or sandbox), `http`, or `sse` MCP servers under `/api/v1/mcp-servers` or **Skills & MCP → MCP services**. Enabled services with empty tool lists are probed automatically. Use `POST /api/v1/mcp-servers/{id}/discover` to refresh manually. Pair with `Skill` + `DeferredTools` progressive unlocking (including ReAct Skill usage stats and inline `/skills/*/content` `SKILL.md` editing). |
| Sandbox isolation | Bash commands run inside `toolguard` resource bounds (Planner keeps `Bash`/`Write` access but caps per-call `Bash` timeout via `AEGISS_PLANNER_TOOL_TIMEOUT_S`, default 30s, and blocks compound `sleep > 5s` / loop-polling waits so long collection and receipt-producing calls are delegated to Workers) and confined `/api/v1/sandbox/*` workspaces (`local` or `dockerproxy`-isolated Docker containers with `AEGISS_SANDBOX_ALLOW_NET_RAW=false` and `no-new-privileges:true` by default), with safe workspace file browsing, editing, and download under `/api/v1/{projects,explorations,conversations}/{id}/files*`, including ZIP download for directories. Continuous research periods automatically authorize `domain_library(source_task=...)` access to prior reports in the same series to reuse verified collection methods. |
| Multi-turn ReAct runtime & live SSE | Run event-driven explorations via `/api/v1/explorations` (800ms-debounced `Planner`, 10-minute default heartbeat & thinking-only steering retry, startup `RecoverOpen`, two-stage timeout wrapup, in-place restart of cancelled/failed/achieved tasks via `POST /api/v1/explorations/{id}/restart`, dynamic `Worker` pool, budgeted `graph_overview`/`node_detail`/`prove_goal` & isolated trace tools, intent `pause`/`resume`/`rerun`, `coldgraph` compaction, async `MainAgent` for task revision, restart and planner wake-up + `/chat/stop`, zero-poll SSE) and async multi-turn chats via `/api/v1/conversations` (`/stop` cancellation, per-chat `llm_profile_id`, `norma/transcript` resume, and role-isolated `/btw` via `/side-questions`); live server logs stream at `/api/v1/logs/stream`. |
| Approvals | Under **System → Approvals**, configure one set of rules for all domains and inspect decisions and execution results. Resolve requests in tasks, conversations or the approval queue; the task **Approvals** tab displays the task's pending approval queue and approval history directly, and highlights the single execution context when opened from the global queue. See [tool approvals](docs/Aegiss/08-PermissionsAndIsolation.md#工具审批). |
| Optional Jev review | Under **Approvals → Global review settings**, add a Jev instance, test the connection and save the instance. Select the instance under **Reviewer**. You can [simulate the policy](docs/Aegiss/08-PermissionsAndIsolation.md#jev-策略模拟) before enabling **Review unmatched calls with a model**. Save global settings to apply the selection. Instances are encrypted separately and changes apply to the next review without a restart. |
| Deployment, upgrade & rollback | Automated Docker & local setup via `./install.sh` and `./update.sh` (port `8585`, Docker deployments enable `docker-proxy` sandbox by default with `--no-sandbox` fallback, timezone-aware `zh`/`en` prompts, pre-upgrade snapshots with `pg_dump`, auto-rollback on failed health checks, verified by `scripts/deploy_test.sh`); set `AEGISS_TRUST_PROXY=1` behind a trusted HTTPS reverse proxy (`X-Forwarded-Proto`); authentication, webhook, and MCP endpoints enforce per-IP rate limiting and HTTP responses include `X-Frame-Options`, `Referrer-Policy`, and `Content-Security-Policy` headers; plus live runtime metrics & Web self-update orchestration via `/api/v1/system/metrics` and `/api/v1/system/update/*`. |
| Web console | `/tasks/` (restart/stop/delete and pause/resume controls in both the task list and top-right task header, ReAct transcript, inline approval cards, DAG graph, `Steer/Kill`, intent controls, `/btw` dialog, workspace file explorer/editor, task sandbox `reset/remove`), `/chat/` (async conversations + `/stop` + profile picker + rename/`/btw` dialogs + session file browser/download), `/materials/` (domain materials with PDF/Office text extraction, one-time PDFium WASM compilation cache, and per-document 30s timeout isolation), `/artifacts/` (artifact library), `/knowledge/` (memory and knowledge graph), `/skills/` (global skills, MCP services and agent calls), `/approvals/` (approval history, guard rules, model review), and `/settings/` (global role models, domain management, instance settings, LLM pool + model fetch + draft test, wire record modal, sandbox override persistence, live logs SSE & system metrics/self-update dashboard). All form input, create/edit, selection, and side-question flows use modal dialogs that do not auto-dismiss on outside clicks so unsaved input is preserved. |
| Domain credentials and the Aegiss MCP server | New domains have external MCP access disabled by default. Enable **Allow external MCP clients** under **Domain management → Domain profile**. Configure global tokens under **System Settings → External MCP server → Server settings**. With a global token, pass `project_id` to each domain tool. First startup generates a vault key by default to encrypt domain credentials, stored LLM API keys (`llm_profiles.api_key`), and MCP environment secrets (`mcp_servers.env`) at rest with AES-256-GCM. Back up `.credential-key` in the data directory separately from the database. Check the key source under **System Settings → Access → Encryption keys**. Manage credentials under **Domain management → Domain credentials**. Under **External MCP server**, use **API tokens** to issue and revoke tokens and **MCP audit log** to review external tool calls. Create scoped Bearer tokens via `/api/v1/tokens`, and inspect audit logs at `/api/v1/mcp/audit` for external `POST /api/v1/mcp` calls. `list_tasks` and `spawn_task` operate on ReAct workbench tasks, while `list_project_tasks` lists built-in file workflow tasks. See [tools and scopes](docs/Aegiss/10-APIDesign.md#mcp). |
| Recovery and backups | Use the bundled `aegiss-recovery` to [encrypt instance or domain backups](docs/Aegiss/15-Deployment.md#一致性恢复演练) and restore into a new database and data directory. See the [build, upgrade and rollback procedures](docs/Aegiss/15-Deployment.md#构建与更新). |

Compose stores Web settings on the host directory mounted at `AEGISS_HOST_DATA_DIR`. To pin a setting, pass the variable in `services.aegiss.environment` in the [Compose file](docker-compose.yml) and run `docker compose up -d` again.

If `npm ci` stalls during the sharp Homebrew check on macOS, retry with `SHARP_IGNORE_GLOBAL_LIBVIPS=1 ./build.sh`. Keep the same `--target` argument for a container build.

## Manual GitHub Release

Maintainers can manually publish any semver version (such as `v1.0.4` or `v1.0.0-rc.1`; the latest stable release is `v1.0.4`) to GitHub Releases using either method below. Release notes automatically extract the matching `## [version]` section from [CHANGELOG.md](CHANGELOG.md).

1. **Local CLI (`./release.sh`)**: Requires GitHub CLI (`gh auth login`) and the target commit pushed to `origin` (or pass `--push`).

   ```bash
   # Run checks, cross-build 5 platform ZIPs locally, verify SHA256SUMS, and publish atomically
   ./release.sh v0.1.0

   # Create a draft release without updating :latest, or update an existing release
   ./release.sh v0.1.0 --draft
   ./release.sh v0.1.0 --overwrite

   # Dispatch GitHub Actions Release workflow (binaries + multi-arch GHCR images) and watch
   ./release.sh v0.1.0 --ci --watch
   ```

   Supports `--dry-run`, `--target <REF>`, `--prerelease`/`--no-prerelease`, `--skip-build`, `--skip-tests`, and `--no-docker`. Run `./release.sh --help` or see [build and update procedures](docs/Aegiss/15-Deployment.md#构建与更新).

2. **GitHub Actions Web UI (`workflow_dispatch`)**: Open **Actions → Release → Run workflow**, enter `tag` (e.g. `v0.1.0`), and optionally configure `target_ref` (defaults to the existing tag or selected branch HEAD), `draft`, `prerelease` (`auto` detects `-` suffixes), `publish_docker`, and `overwrite_release`. The workflow verifies backend/frontend builds, publishes multi-arch GHCR images when enabled, uploads all `.zip` archives and `SHA256SUMS` to a draft release, and atomically finalizes it.

## Documentation and license

[Docs index](docs/README.md) · [Scripts guide](scripts/README.md) · [Architecture](docs/Aegiss/00-Overview.md) · [Contributing](CONTRIBUTING.md) · [Code of Conduct](CODE_OF_CONDUCT.md) · [Security](SECURITY.md)

Aegiss builds on general-purpose infrastructure from ARTEX. See the Git history for prior contributions and [LICENSE](LICENSE) (GNU AGPL-3.0) for the applicable terms.
