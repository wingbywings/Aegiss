package toolguard

import (
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var (
	protectedPortsMu sync.RWMutex
	protectedPorts   []int
)

// SetProtectedLocalPorts replaces the loopback TCP ports blocked for local
// macOS sandbox-exec subprocesses (e.g., Aegiss HTTP listeners and local PostgreSQL).
func SetProtectedLocalPorts(ports []int) {
	clean := normalizePorts(ports)
	protectedPortsMu.Lock()
	protectedPorts = clean
	protectedPortsMu.Unlock()
}

// ProtectedLocalPorts returns a sorted copy of the currently protected loopback TCP ports.
func ProtectedLocalPorts() []int {
	protectedPortsMu.RLock()
	out := slices.Clone(protectedPorts)
	protectedPortsMu.RUnlock()
	return out
}

func normalizePorts(ports []int) []int {
	if len(ports) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(ports))
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if p < 1 || p > 65535 {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// ExtractLocalPortsFromListen extracts valid TCP ports from a comma-separated
// listen address list (e.g. "127.0.0.1:8585,192.0.2.10:8686").
func ExtractLocalPortsFromListen(addr string) []int {
	var out []int
	for _, raw := range strings.Split(addr, ",") {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		_, portStr, err := net.SplitHostPort(item)
		if err != nil {
			continue
		}
		p, err := strconv.Atoi(portStr)
		if err == nil && p >= 1 && p <= 65535 {
			out = append(out, p)
		}
	}
	return normalizePorts(out)
}

func isLocalPostgresHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "" || h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" {
		return true
	}
	if strings.HasPrefix(h, "/") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return true
	}
	return false
}

// ExtractLocalPortFromPostgresDSN returns the TCP port when dsn targets a local
// PostgreSQL server (defaulting to 5432), or 0 for remote database hosts.
func ExtractLocalPortFromPostgresDSN(dsn string) int {
	raw := strings.TrimSpace(dsn)
	if raw == "" {
		return 0
	}
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return 0
		}
		q := u.Query()
		host := u.Hostname()
		if qHost := q.Get("host"); qHost != "" && host == "" {
			host = qHost
		}
		if !isLocalPostgresHost(host) {
			return 0
		}
		portStr := u.Port()
		if portStr == "" {
			portStr = q.Get("port")
		}
		if portStr == "" {
			return 5432
		}
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return 0
		}
		return p
	}
	// Parse libpq key=value connection string (e.g. "dbname=aegiss" or "host=127.0.0.1 port=5433 dbname=aegiss").
	var host, portStr string
	fields := parseLibpqFields(raw)
	for _, f := range fields {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "host":
			host = strings.TrimSpace(v)
		case "port":
			portStr = strings.TrimSpace(v)
		}
	}
	if !isLocalPostgresHost(host) {
		return 0
	}
	if portStr == "" {
		return 5432
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return 0
	}
	return p
}

func parseLibpqFields(s string) []string {
	var fields []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote == '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

// CollectProtectedLocalPorts merges listener ports and any local PostgreSQL port.
func CollectProtectedLocalPorts(listenAddr, pgDSN string) []int {
	ports := ExtractLocalPortsFromListen(listenAddr)
	if pgPort := ExtractLocalPortFromPostgresDSN(pgDSN); pgPort > 0 {
		ports = append(ports, pgPort)
	}
	return normalizePorts(ports)
}
