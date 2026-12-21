package stacks

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

type portBinding struct {
	ip       string
	hostPort int
	proto    string
}

func validateNamespaces(name string, svc ServiceSpec, all map[string]ServiceSpec, deps map[string][]string, add func(string, string, string, string, string)) {
	for field, val := range map[string]string{"pid": svc.PID, "ipc": svc.IPC, "userns_mode": svc.UsernsMode} {
		low := strings.ToLower(strings.TrimSpace(val))
		if low == "host" || strings.HasPrefix(low, "container:") {
			add("error", "host_namespace_escape", name, field, "host or container namespace sharing is forbidden")
		}
	}
	nm := strings.TrimSpace(svc.NetworkMode)
	if nm == "" {
		return
	}
	low := strings.ToLower(nm)
	if low == "host" || strings.HasPrefix(low, "container:") {
		add("error", "host_namespace_escape", name, "network_mode", "host or container network_mode is forbidden")
		return
	}
	if strings.HasPrefix(low, "service:") {
		peer := strings.TrimSpace(nm[len("service:"):])
		if peer == "" || peer == name {
			add("error", "host_namespace_escape", name, "network_mode", "network_mode service target must reference a distinct sibling service")
			return
		}
		if _, exists := all[peer]; !exists {
			add("error", "host_namespace_escape", name, "network_mode", "network_mode references an unknown sibling service")
			return
		}
		deps[name] = append(deps[name], peer)
		return
	}
	if low != "bridge" && low != "none" {
		add("error", "host_namespace_escape", name, "network_mode", "unsupported network_mode")
	}
}

func validatePorts(name string, svc ServiceSpec, policy ValidationPolicy, existing []portBinding, add func(string, string, string, string, string)) (bool, []portBinding) {
	hasPort := false
	for _, raw := range svc.Ports {
		hasPort = true
		proto := "tcp"
		spec := strings.TrimSpace(raw)
		if slash := strings.LastIndexByte(spec, '/'); slash >= 0 {
			proto = strings.ToLower(strings.TrimSpace(spec[slash+1:]))
			spec = strings.TrimSpace(spec[:slash])
		}
		if proto != "tcp" && proto != "udp" {
			add("error", "invalid_port_binding", name, "ports", "port protocol must be tcp or udp")
			continue
		}
		bindIP, hostStr, contStr, ok := parsePortTuple(spec)
		if !ok {
			add("error", "invalid_port_binding", name, "ports", "invalid port binding syntax")
			continue
		}
		if bindIP != "" && net.ParseIP(bindIP) == nil {
			add("error", "invalid_port_binding", name, "ports", "port bind IP is invalid")
			continue
		}
		contPort, errC := strconv.Atoi(contStr)
		hostPort, errH := strconv.Atoi(hostStr)
		if errC != nil || errH != nil || contPort < 1 || contPort > 65535 || hostPort < 1 || hostPort > 65535 {
			add("error", "invalid_port_binding", name, "ports", "port numbers must be within 1..65535")
			continue
		}
		if hostPort < 1024 && !policy.AllowPrivilegedPorts {
			add("error", "invalid_port_binding", name, "ports", "host ports below 1024 require policy.allow_privileged_ports")
			continue
		}
		if bindIP == "" || bindIP == "0.0.0.0" || bindIP == "::" {
			add("warning", "wildcard_port_exposure", name, "ports", "port binding exposes a wildcard interface; prefer 127.0.0.1")
		}
		nb := portBinding{ip: bindIP, hostPort: hostPort, proto: proto}
		if conflictsAny(nb, existing) {
			add("error", "duplicate_host_port", name, "ports", "host port binding conflicts with an existing binding")
			continue
		}
		existing = append(existing, nb)
	}
	return hasPort, existing
}

func parsePortTuple(spec string) (bindIP, hostPort, contPort string, ok bool) {
	if strings.HasPrefix(spec, "[") {
		end := strings.IndexByte(spec, ']')
		if end < 0 || end+1 >= len(spec) || spec[end+1] != ':' {
			return "", "", "", false
		}
		rest := strings.Split(spec[end+2:], ":")
		if len(rest) != 2 {
			return "", "", "", false
		}
		return spec[1:end], rest[0], rest[1], true
	}
	parts := strings.Split(spec, ":")
	switch len(parts) {
	case 2:
		return "", parts[0], parts[1], true
	case 3:
		return parts[0], parts[1], parts[2], true
	default:
		return "", "", "", false
	}
}

func conflictsAny(cand portBinding, existing []portBinding) bool {
	isWild := func(ip string) bool { return ip == "" || ip == "0.0.0.0" || ip == "::" }
	for _, ex := range existing {
		if ex.hostPort == cand.hostPort && ex.proto == cand.proto {
			if isWild(ex.ip) || isWild(cand.ip) || ex.ip == cand.ip {
				return true
			}
		}
	}
	return false
}

func validateDependencies(name string, svc ServiceSpec, all map[string]ServiceSpec, deps map[string][]string, add func(string, string, string, string, string)) {
	for _, target := range sortedKeys(svc.DependsOn) {
		cfg := svc.DependsOn[target]
		peer, exists := all[target]
		if !exists || target == name {
			add("error", "invalid_dependency", name, "depends_on", "depends_on references an unknown or self service")
			continue
		}
		deps[name] = append(deps[name], target)
		cond := strings.TrimSpace(cfg.Condition)
		if cond == "" {
			add("warning", "unconditional_depends_on", name, "depends_on", "consider condition: service_healthy on depends_on")
			continue
		}
		switch cond {
		case "service_started", "service_completed_successfully":
		case "service_healthy":
			if !hasActiveHealthcheck(peer) {
				add("error", "invalid_dependency", name, "depends_on", "service_healthy requires an enabled healthcheck on the target service")
			}
		default:
			add("error", "invalid_dependency", name, "depends_on", "unsupported depends_on condition")
		}
	}
}

func hasActiveHealthcheck(svc ServiceSpec) bool {
	if svc.Healthcheck == nil || svc.Healthcheck.Disable || len(svc.Healthcheck.Test) == 0 {
		return false
	}
	return strings.ToUpper(strings.TrimSpace(svc.Healthcheck.Test[0])) != "NONE"
}

func isStatefulService(name, img string) bool {
	hay := strings.ToLower(name + " " + img)
	for _, m := range statefulMarkers {
		if strings.Contains(hay, m) {
			return true
		}
	}
	return false
}

func topoSort(names []string, deps map[string][]string) ([]string, bool) {
	inDeg := make(map[string]int, len(names))
	adj := make(map[string][]string, len(names))
	for _, n := range names {
		inDeg[n] = 0
	}
	for n, list := range deps {
		seen := map[string]bool{}
		for _, p := range list {
			if seen[p] {
				continue
			}
			seen[p] = true
			adj[p] = append(adj[p], n)
			inDeg[n]++
		}
	}
	ready := make([]string, 0, len(names))
	for _, n := range names {
		if inDeg[n] == 0 {
			ready = append(ready, n)
		}
	}
	sort.Strings(ready)
	order := make([]string, 0, len(names))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		order = append(order, cur)
		for _, nxt := range adj[cur] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				ready = append(ready, nxt)
				sort.Strings(ready)
			}
		}
	}
	return order, len(order) != len(names)
}

func hasBlockingIssue(issues []ValidationIssue) bool {
	for _, iss := range issues {
		if iss.Severity == "error" {
			return true
		}
	}
	return false
}

func sortedServiceNames(m map[string]ServiceSpec) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
