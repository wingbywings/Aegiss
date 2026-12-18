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
