# Security Policy

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues, pull requests, or discussions.

Instead, report vulnerabilities privately through **GitHub Security Advisories** ("Report a vulnerability" under the **Security** tab of `wingbywings/Aegiss`).

Please include as much of the following information as possible:
- A description of the vulnerability and affected component (e.g., `server/runtime`, `internal/webfetch`, `internal/dockerproxy`, `db/runstore`).
- Steps to reproduce or a minimal proof-of-concept.
- Potential impact and any suggested mitigation.

We aim to acknowledge new reports within **3 business days** and provide an assessment or remediation plan within **7 business days**.

---

## Security Architecture & Deployment Hardening

Aegiss is a self-hosted agent workbench capable of executing sandboxed commands, invoking MCP servers, and storing domain credentials. When deploying in production or on a shared network, follow these rules:

1. **Bind localhost by default / Use HTTPS behind a trusted proxy**
   - Keep `AEGISS_LISTEN=127.0.0.1:8585` (or Compose's `127.0.0.1:8585:8585` port mapping) when terminating TLS at a reverse proxy (Nginx, Caddy, Traefik, Cloudflare Tunnel).
   - Complete the initial `/api/v1/setup` administrator password setup before exposing the service through any external tunnel or LAN address.
   - Set `AEGISS_TRUST_PROXY=1` **only** when running behind a trusted reverse proxy that strips client-supplied `X-Forwarded-Proto` / `X-Forwarded-For` headers and re-sets them accurately.
2. **Back up `.credential-key` separately from PostgreSQL**
   - Domain credentials and settings are encrypted using AES-256-GCM. Store `.credential-key` (or `AEGISS_CREDENTIAL_KEY`) and `.settings-key` outside the database dump so a leaked `pg_dump` does not compromise vault secrets.
3. **Keep `docker-proxy` least-privilege isolation enabled for Docker sandboxes**
   - Never mount `/var/run/docker.sock` directly into the `aegiss` application container. Use the `sandbox` Compose profile (`docker-proxy`) with a unique `AEGISS_DOCKER_PROXY_TOKEN`.
4. **Outbound network guards**
   - `WebFetch` blocks loopback, private, link-local, and cloud metadata IP ranges (`169.254.169.254`, `127.0.0.0/8`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, etc.) by default. Only set `AEGISS_WEBFETCH_ALLOW_PRIVATE=1` in isolated trusted lab networks.
5. **Authentication rate limiting**
   - Login, setup, webhook, and external MCP token endpoints enforce per-IP rate limiting and temporary lockouts against brute-force attempts.
6. **Sandbox hardening against counter-exploitation lures**
   - Docker sandboxes enforce `ReadonlyRootfs: true`, `nosuid,nodev` tmpfs on `/tmp` and `/var/tmp`, non-root users, and remove writable `/home/sandbox/.local/bin` from `PATH`.
   - Both Docker and local sandboxes inject `PYTHONPYCACHEPREFIX` (ignoring pre-seeded workspace `__pycache__/*.pyc`), `PYTHONDONTWRITEBYTECODE=1`, and hardened Git config overrides (`core.hooksPath=/dev/null`, `core.fsmonitor=false`, `protocol.file.allow=user`).
   - The HTTP control plane rejects requests originating from sandbox bridge subnets (`IsSandboxSourceIP`, checking `RemoteAddr`). On macOS native deployments (`local` mode), `sandbox-exec` blocks outbound loopback connections to Aegiss listeners and local PostgreSQL ports as well as `/tmp` Unix sockets. On Linux native deployments, never configure passwordless `trust` authentication for PostgreSQL on `127.0.0.1` (`bwrap` shares the host network stack unless isolated via Docker).

---

## 安全漏洞反馈与部署安全建议

请**不要**通过公开 GitHub Issue 或 PR 披露安全漏洞。请使用仓库 **Security → Advisories** 通道私密提交复现步骤、受影响模块及潜在影响。

生产部署请务必遵守：
- 保持默认 `127.0.0.1:8585` 监听并完成首次管理员密码设置后，再通过受信任的 HTTPS 反向代理对外暴露（启用 `AEGISS_TRUST_PROXY=1` 时须确保反代覆盖 `X-Forwarded-Proto` 与 `X-Forwarded-For`）。
- 将数据目录中的 `.credential-key` 与数据库备份分开保管。
- 容器沙箱始终通过内置受限 `docker-proxy` 访问 Docker，切勿将宿主机 `docker.sock` 直接挂载给主服务容器。
- 沙箱默认开启只读根文件系统（`ReadonlyRootfs: true`）、隔离 `/tmp` 与 `/var/tmp` tmpfs、移除可写 `/home/sandbox/.local/bin` `PATH` 前缀，并统一注入 `PYTHONPYCACHEPREFIX`、`PYTHONDONTWRITEBYTECODE=1` 与 Git 安全基线以防预置字节码与恶意仓库配置投毒；控制面自动拒绝来自沙箱网桥子网（`IsSandboxSourceIP`）的请求。macOS 原生 `local` 沙箱自动封禁本机 Aegiss 与 PostgreSQL 端口直连；Linux 原生运行请勿对本机 `127.0.0.1` PostgreSQL 启用无密码 `trust` 认证，接触外部不可信目标时强烈建议启用 Docker 沙箱。
