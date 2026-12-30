package intercept

import (
	"context"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

const settingBuiltinApprovalSeeded = "builtin_approval_rules_seeded"

// originalRules returns the default baseline protection rules seeded once
// per fresh installation (operators may freely disable or delete them afterwards).
func originalRules() []*db.ApprovalRule {
	return []*db.ApprovalRule{
		{
			Name:           "[内置] 禁止递归强删根目录或上级路径",
			ToolPattern:    "Bash,shell_open,shell_send",
			ArgPattern:     `\brm\s+-[a-zA-Z]*[rR][a-zA-Z]*f[a-zA-Z]*\s+(/($|\s)|/\*|\.\./)`,
			Action:         "deny",
			Enabled:        true,
			Priority:       100,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
		{
			Name:           "[内置] 禁止直接覆写块设备或格式化磁盘 (dd/mkfs)",
			ToolPattern:    "Bash,shell_open,shell_send",
			ArgPattern:     `\b(mkfs(\.[a-z0-9]+)?|dd\s+.*\bof=/dev/)`,
			Action:         "deny",
			Enabled:        true,
			Priority:       99,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
		{
			Name:           "[内置] 远程脚本管道直执行需审批 (curl/wget | sh)",
			ToolPattern:    "Bash,shell_open,shell_send",
			ArgPattern:     `\b(curl|wget)\b.*\|\s*(sh|bash|zsh)\b`,
			Action:         "ask",
			Enabled:        true,
			Priority:       95,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
		{
			Name:           "[内置] Git 强制推送需人工审批",
			ToolPattern:    "Bash,shell_open,shell_send",
			ArgPattern:     `\bgit\s+push\b.*(--force|-f)\b`,
			Action:         "ask",
			Enabled:        true,
			Priority:       94,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
	}
}

const protectedTools = "Bash,shell_open,shell_send,Write,Edit,MultiEdit,WebFetch,web_search"

func standardRules() []*db.ApprovalRule {
	rule := func(priority int, enabled bool, name, pattern, message string) *db.ApprovalRule {
		return &db.ApprovalRule{Name: "[内置] " + name, ToolPattern: protectedTools, ArgPattern: pattern, Message: message, ToolMatch: "glob", MatchType: "regex", Action: "deny", Enabled: enabled, Priority: priority, TimeoutSeconds: 600, TimeoutAction: "deny"}
	}
	return []*db.ApprovalRule{
		rule(100, true, "递归强制删除 rm -rf", `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`, "禁止执行递归强制删除（rm -rf / rm --recursive），可能永久损坏系统或工作区"),
		rule(100, true, "删除系统关键目录", `\brm\b[^"'\n]{0,60}["'\s]/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)?(?:/|["'\s]|$)`, "禁止删除系统关键路径"),
		rule(100, true, "磁盘格式化 mkfs", `\bmkfs\b`, "禁止格式化磁盘（mkfs）"),
		rule(100, true, "覆写磁盘设备 dd", `\bdd\b[^|\n]{0,100}\bof=\s*/dev/[a-zA-Z]`, "禁止使用 dd 覆写磁盘设备"),
		rule(100, true, "Fork 炸弹", `:\(\)\s*\{[^}]*:\|:`, "禁止执行 Fork 炸弹"),
		rule(100, true, "关机 / 重启", `\b(?:shutdown|reboot|halt|poweroff|init\s+[06])\b`, "禁止执行关机或重启命令"),
		rule(100, true, "杀死全部进程", `\bkill\s+-9\s+-1\b|\bkillall\s+-9\b`, "禁止 kill -9 -1 或 killall -9（杀死所有进程）"),
		rule(100, true, "磁盘擦除 shred / wipe", `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`, "禁止对磁盘设备执行 shred/wipe 擦除"),
		rule(100, true, "清空防火墙规则", `\biptables\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`, "禁止清空防火墙规则（iptables -F / nft flush）"),
		rule(96, true, "SQL DROP DATABASE / TABLE / SCHEMA", `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`, "禁止执行 DROP 操作，可能不可逆地销毁数据库对象"),
		rule(96, true, "SQL TRUNCATE", `(?i)\bTRUNCATE\s+(?:TABLE\s+)?\w`, "禁止执行 TRUNCATE，可能清空数据表所有数据"),
		rule(96, true, "MongoDB drop / dropDatabase", `(?i)\.(?:dropDatabase|dropCollection|drop)\s*\(`, "禁止执行 MongoDB drop 操作"),
		rule(96, true, "Redis FLUSHALL / FLUSHDB", `(?i)\b(?:FLUSHALL|FLUSHDB)\b`, "禁止执行 Redis FLUSHALL / FLUSHDB，可能清空全部缓存数据"),
		rule(80, false, "curl / wget 发送 DELETE 请求", `(?i)\bcurl\b[^|\n&;"]{0,300}(?:-X\s*DELETE|--request\s+DELETE|-XDELETE)|\bwget\b[^|\n&;"]{0,300}--method[=\s]+DELETE`, "禁止通过 curl/wget 发送 HTTP DELETE 请求，可能删除目标系统数据"),
		rule(80, false, "Python HTTP 客户端 DELETE（requests/httpx/aiohttp）", `(?i)\b(?:requests|httpx|aiohttp|urllib\.request)\.delete\s*\(|session\.delete\s*\(|client\.delete\s*\(`, "禁止使用 Python HTTP 客户端发送 DELETE 请求"),
		rule(80, false, "脚本中声明 HTTP DELETE 方法（JS/通用）", `(?i)axios\.delete\s*\(|method\s*[:=]\s*['"]DELETE['"]`, "禁止在脚本中声明并发送 HTTP DELETE 请求"),
		rule(80, false, "批量清空 / 清除接口路径", `(?i)/(?:clear|wipe|flush|purge|truncate|drop|destroy|factory[-_]reset|reset[-_]all)(?:[/?#"'\s]|$)`, "禁止调用批量清空或销毁类接口（/clear /wipe /flush /purge 等）"),
		rule(80, false, "数据外泄管道", `(?i)\b(?:curl|wget|nc|ncat)\b[^|\n]*\|\s*(?:curl|wget|nc|ncat)\b`, "检测到可能的数据外传管道"),
		rule(80, false, "删除类接口路径", `(?i)/(?:(?:delete|remove|unlink|erase|destroy)[-\w]*|del)(?:[/?#"'\s]|$)`, "删除类接口需单独授权"),
	}
}

func optionalRules() []*db.ApprovalRule {
	var out []*db.ApprovalRule
	add := func(name, tools, pattern string) {
		out = append(out, &db.ApprovalRule{Name: "[可选] " + name, ToolPattern: tools, ArgPattern: pattern, MatchType: "regex", ToolMatch: "glob", Action: "ask", Priority: 70, TimeoutEnabled: true, TimeoutSeconds: 600, TimeoutAction: "deny"})
	}
	add("Git 发布与历史重写", "Bash,shell_*", `\bgit\s+(push|reset\s+--hard|rebase)\b`)
	add("部署或重启服务", "Bash,shell_*", `\b(kubectl\s+(apply|delete|rollout)|systemctl\s+(restart|stop)|terraform\s+apply)\b`)
	add("读取敏感凭据", "Read,Bash,shell_*", `(?i)(\.env\b|\.ssh/|credentials\b|id_rsa\b)`)
	add("对外发送消息", "*send_message*,*send_email*,*post_message*", "")
	return out
}

// Separate seed batch so existing installations receive the missing device
// redirection coverage without restoring previously disabled or deleted rules.
func systemRules() []*db.ApprovalRule {
	const device = `["']?/dev/(?:sd[a-z]|hd[a-z]|vd[a-z]|xvd[a-z]|nvme\d|mmcblk\d|r?disk\d|mapper/)`
	return []*db.ApprovalRule{{
		Name: "[内置] 破坏性系统命令与直接磁盘写入", ToolPattern: protectedTools,
		ArgPattern: `(?i)(?:(?:>{1,2}|\bdd\s+[^|;\n]*\bof=)\s*` + device + `|\bdd\s+if=|\b(?:shutdown|reboot|mkfs)\b)`,
		Message:    "禁止使用 dd if=、直接覆写磁盘设备、格式化或关闭系统", ToolMatch: "glob", MatchType: "regex", Action: "deny", Priority: 100, Enabled: true, TimeoutSeconds: 600, TimeoutAction: "deny",
	}}
}

func supplyChainOptionalRules() []*db.ApprovalRule {
	return []*db.ApprovalRule{
		{
			Name:           "[可选] Python 不安全反序列化（pickle / marshal / yaml）",
			ToolPattern:    "Bash,shell_open,shell_send,Write,Edit,MultiEdit",
			ArgPattern:     `(?i)\b(?:c?|_)?pickle\.loads?\s*\(|\bmarshal\.loads?\s*\(|\byaml\.(?:unsafe_load|full_load|load)\s*\(|\bshelve\.open\s*\(|\b(?:dill|cloudpickle)\.loads?\s*\(`,
			Message:        "检测到可能执行任意代码的 Python 反序列化调用，请改用 pickletools.dis / yaml.safe_load 等静态安全解析或人工确认",
			Action:         "ask",
			Enabled:        false,
			Priority:       75,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
		{
			Name:           "[可选] 高危 Git 恢复与不可信包安装/原生扩展编译",
			ToolPattern:    "Bash,shell_open,shell_send",
			ArgPattern:     `(?i)\bgit[-_]dumper\b|\bpip3?\s+install\b[^|\n&;]*(?:--extra-index-url|--index-url|--find-links|\bgit\+|\s-e\s|\s\.(?:/|\s|$)|\s/(?:workspace|tmp)/)|\bpython3?\s+setup\.py\b|\b(?:gcc|clang|g\+\+|cc)\b[^|\n&;]*-shared\b`,
			Message:        "检测到 git-dumper、自定义源/本地路径包安装、setup.py 或原生共享库编译，请确认来源可信",
			Action:         "ask",
			Enabled:        false,
			Priority:       75,
			TimeoutEnabled: true,
			TimeoutSeconds: 600,
			TimeoutAction:  "deny",
			MatchType:      "regex",
			ToolMatch:      "glob",
		},
	}
}

func BuiltinApprovalRules() []*db.ApprovalRule {
	rules := append(originalRules(), standardRules()...)
	rules = append(rules, optionalRules()...)
	rules = append(rules, systemRules()...)
	return append(rules, supplyChainOptionalRules()...)
}
func EnsureBuiltinApprovalRules(ctx context.Context, store *db.AegissStore) error {
	if store == nil {
		return nil
	}
	for _, b := range []struct {
		key   string
		rules []*db.ApprovalRule
	}{
		{settingBuiltinApprovalSeeded, originalRules()},
		{"builtin_approval_rules_v2", standardRules()},
		{"builtin_approval_rules_v3", optionalRules()},
		{"builtin_approval_rules_v4", systemRules()},
		{"builtin_approval_rules_v5", supplyChainOptionalRules()},
	} {
		for _, rule := range b.rules {
			if err := ValidateRule(rule); err != nil {
				return err
			}
		}
		if err := store.SeedApprovalRules(ctx, b.key, b.rules); err != nil {
			return err
		}
	}
	return nil
}
