# Aegiss Scripts Guide

本目录包含构建、部署辅助以及端到端功能回归脚本。

## 一、构建与部署辅助脚本

- `build-output.sh`：供根目录 `build.sh`、`release.sh` 与发布辅助脚本使用的多语言终端输出辅助库
- `release-notes.sh`：提取 `CHANGELOG.md` 指定版本段落并生成带包清单与容器镜像指引的 GitHub Release 说明（配合根目录 `./release.sh` 与 `.github/workflows/release.yml` 使用）
- `release_test.sh`：手动发布工具链自动化回归测试（语法检查、Release Notes 提取、`SHA256SUMS` 版本隔离、`release.sh` 本地/CI 模式端到端演练）
- `deploy-lib.sh`：供根目录 `install.sh` / `update.sh` 使用的 Docker Compose 部署、快照备份与自动回滚核心库
- `deploy_test.sh`：部署脚本自动化回归测试（语法检查、`.env` 生成、`--tag` 更新、快照与自动回滚演练）
- `ensure-browser-worker.sh`：检测并构建/校验本地 `playwright-cli` 浏览器工作镜像（`aegiss-playwright:v3`）
- `compose-update.py`：Docker Compose 编排与更新辅助脚本

## 二、端到端冒烟与回归脚本

用于本地连同真实 PostgreSQL / 浏览器 / 运行时进行端到端功能回归（需配合相应环境变量与服务实例）：

- `smoke-react-runtime.py` / `smoke-agent-runtime.py`：ReAct 多轮探索、规划、并发 Worker 与停止/恢复回归
- `smoke-domains.py` / `smoke-domain-upgrade.py`：领域管理、资料上传与运行时回归
- `smoke-knowledge.py` / `smoke-memory.py`：长期记忆提取、质量审计与知识图谱召回回归
- `smoke-file-runtime.py` / `smoke-project-workbench.py`：受控文件运行与工作台流程验证
- `smoke-browser-cli.py` / `smoke-browser-recovery.py` / `smoke-public-browser.py`：Playwright CLI 沙箱与公开 HTTPS 浏览器检查
- `smoke-builtin-skill.py` / `smoke-planner-profiles.py` / `smoke-planner-tools.py` / `smoke-planning-recovery.py`：内置技能、规划配置与工具调用回归
- `smoke-recovery.py` / `smoke-recovery-inventory.py` / `smoke-updates.py`：备份恢复清单、状态核验与自升级路径测试
- `smoke-review-research.py` / `smoke-public-comparison.py` / `audit-auto-runtime.py`：证据验收与公开资料对比回归

## 三、辅助与专项脚本

- `build-recovery37.py`：恢复工具专项测试构建辅助脚本
- `domain-preflight.sql`：数据库领域状态预检 SQL 辅助脚本
- `freeze-tragent-experiment.py`：离线实验快照冻结辅助脚本
- `soak-p12.py`：长稳运行压测与观测脚本

### 单领域文件预检

从仓库根目录运行。需要当前 Aegiss 数据库、对应的数据根、psql 和支持目录文件描述符的 Python 3.10+（macOS 或 Linux）。使用现有 PostgreSQL 连接配置。示例中的领域编号和数据根请按实际环境替换。

```bash
set -o pipefail
psql -XqAt -v project=42 -f scripts/domain-scan.sql |
  python3 scripts/scan-domain.py --data ./data --hash-required
```

Docker 可将管道左侧换成 `docker compose exec -T postgres psql -XqAt -U aegiss -d aegiss -v project=42 < scripts/domain-scan.sql`，右侧使用宿主机的数据根。SQL 在只读快照中查询，输出含路径等私有元数据，仅直接传给扫描器。扫描器会核对实例标识，不打印路径、正文、摘要值或实例标识。输出包含领域及任务编号，建议私下保管。

- 默认只统计工作区元数据。`--hash-required` 对入选普通文件分块计算摘要，与数据库登记的摘要去重。大文件会产生相应的磁盘读取量。扫描不锁工作区。
- 自动识别 `tasks` 和 `explorations`，同一任务在两处均有目录时须用 `--layout tasks` 或 `--layout explorations` 指定。可重复传入 `--keep task:12:inputs`、`--keep chat:5:result.pdf` 或 `--keep project:42:notes` 模拟保留文件或目录。标记只对本次扫描生效。
- `estimated_unique_file_bytes` 估算入选文件的去重字节数。各 `scenarios` 分别在默认范围上增加工具读写文件、其中的代码和文档、按类型推测的代码和文档、至多 8 MiB 的文件或全部可选文件。候选之间有交集，各方案不能相加。`upper_bytes` 未去重新增候选，也不含业务记录、加密和压缩开销。
- `by_owner` 中 `edited_copies` 为已修改副本，`recoverable_missing` 表示对应摘要仍在入选的数据库文件中。核对 `missing_required`、`blocked_required`、`unmatched_original`、`unmatched_pins`、`scan_errors`、`unreadable_or_changed` 及各类 `*_refs`。未出现的计数为零。
- 仅评估工作台任务、领域资料、独立对话工作区和成果文件。旧工作流的 `legacy_tasks`、`legacy_uploads` 只计数。工具记录、文件名和目录启发式规则无法推断所有运行依赖或识别全部敏感内容。会话工作文件默认供补选。此工具不生成迁移包。

离线回归使用 `python3 scripts/test-domain-scan.py`。
