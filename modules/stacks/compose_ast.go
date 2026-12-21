package stacks

import (
	"errors"
	"strings"
)

func convertASTToCompose(root *astNode) (*ComposeSpec, []ValidationIssue) {
	issues := []ValidationIssue{}
	addErr := func(code, svc, field string, line int, msg string) {
		issues = append(issues, ValidationIssue{Severity: "error", Code: code, Service: svc, Field: field, Line: line, Message: msg})
	}
	if root.kind != astMap {
		addErr("invalid_root", "", "", root.line, "compose root must be a mapping")
		return nil, issues
	}

	spec := &ComposeSpec{
		Services: map[string]ServiceSpec{},
		Volumes:  map[string]NamedResourceSpec{},
		Networks: map[string]NamedResourceSpec{},
	}

	for _, key := range root.morder {
		node := root.mval[key]
		line := root.mlines[key]
		switch key {
		case "name":
			if node.kind != astScalar || strings.TrimSpace(node.str) == "" {
				addErr("invalid_value", "", "name", line, "name must be a non-empty string")
				continue
			}
			spec.Name = strings.TrimSpace(node.str)
		case "services":
			if node.kind != astMap {
				addErr("invalid_value", "", "services", line, "services must be a mapping")
				continue
			}
			if len(node.morder) == 0 {
				addErr("empty_services", "", "services", line, "services mapping must not be empty")
				continue
			}
			if len(node.morder) > MaxServicesPerStack {
				addErr("too_many_services", "", "services", line, "service count exceeds maximum limit")
				continue
			}
			for _, svcName := range node.morder {
				svcLine := node.mlines[svcName]
				if !isValidSlugID(svcName) {
					addErr("invalid_identifier", svcName, "services", svcLine, "invalid service identifier")
					continue
				}
				svcNode := node.mval[svcName]
				if svcNode.kind != astMap {
					addErr("invalid_value", svcName, "services", svcLine, "service definition must be a mapping")
					continue
				}
				svc, svcIssues := convertASTToService(svcName, svcNode)
				issues = append(issues, svcIssues...)
				spec.Services[svcName] = svc
			}
		case "volumes":
			spec.Volumes, issues = convertNamedResources("volumes", node, line, issues)
		case "networks":
			spec.Networks, issues = convertNamedResources("networks", node, line, issues)
		default:
			addErr("unknown_top_level_key", "", key, line, "unknown top-level compose key")
		}
	}

	if _, hasServices := root.mval["services"]; !hasServices {
		addErr("empty_services", "", "services", root.line, "services mapping is required")
	}
	return spec, issues
}

func convertNamedResources(section string, node *astNode, line int, issues []ValidationIssue) (map[string]NamedResourceSpec, []ValidationIssue) {
	out := map[string]NamedResourceSpec{}
	if node.kind == astNull {
		return out, issues
	}
	if node.kind != astMap {
		issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Field: section, Line: line, Message: section + " must be a mapping"})
		return out, issues
	}
	for _, rName := range node.morder {
		rLine := node.mlines[rName]
		if !isValidSlugID(rName) {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_identifier", Field: section, Line: rLine, Message: "invalid resource identifier"})
			continue
		}
		rn := node.mval[rName]
		var res NamedResourceSpec
		if rn.kind == astNull {
			out[rName] = res
			continue
		}
		if rn.kind != astMap {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Field: section, Line: rLine, Message: "resource definition must be a mapping or null"})
			continue
		}
		for _, k := range rn.morder {
			v := rn.mval[k]
			switch k {
			case "name":
				if v.kind == astScalar {
					res.Name = v.str
				}
			case "driver":
				if v.kind == astScalar {
					res.Driver = v.str
				}
			case "external":
				if v.kind == astBool {
					res.External = v.bval
				}
			default:
				issues = append(issues, ValidationIssue{Severity: "error", Code: "unknown_resource_key", Field: section + "." + k, Line: rn.mlines[k], Message: "unknown resource key"})
			}
		}
		out[rName] = res
	}
	return out, issues
}

func convertASTToService(name string, node *astNode) (ServiceSpec, []ValidationIssue) {
	var svc ServiceSpec
	issues := []ValidationIssue{}
	addErr := func(code, field string, line int, msg string) {
		issues = append(issues, ValidationIssue{Severity: "error", Code: code, Service: name, Field: field, Line: line, Message: msg})
	}
	for _, key := range node.morder {
		val := node.mval[key]
		line := node.mlines[key]
		switch key {
		case "image":
			svc.Image, issues = asString(val, name, key, line, issues)
		case "container_name":
			svc.ContainerName, issues = asString(val, name, key, line, issues)
		case "restart":
			svc.Restart, issues = asString(val, name, key, line, issues)
		case "network_mode":
			svc.NetworkMode, issues = asString(val, name, key, line, issues)
		case "pid":
			svc.PID, issues = asString(val, name, key, line, issues)
		case "ipc":
			svc.IPC, issues = asString(val, name, key, line, issues)
		case "userns_mode":
			svc.UsernsMode, issues = asString(val, name, key, line, issues)
		case "privileged":
			if val.kind != astBool {
				addErr("invalid_value", key, line, "privileged must be a boolean")
				continue
			}
			svc.Privileged = val.bval
		case "command":
			svc.Command, issues = asStringOrList(val, name, key, line, issues)
		case "entrypoint":
			svc.Entrypoint, issues = asStringOrList(val, name, key, line, issues)
		case "env_file":
			svc.EnvFile, issues = asStringOrList(val, name, key, line, issues)
		case "ports":
			svc.Ports, issues = asStringList(val, name, key, line, issues)
		case "volumes":
			svc.Volumes, issues = asStringList(val, name, key, line, issues)
		case "networks":
			svc.Networks, issues = asStringList(val, name, key, line, issues)
		case "cap_add":
			svc.CapAdd, issues = asStringList(val, name, key, line, issues)
		case "devices":
			svc.Devices, issues = asStringList(val, name, key, line, issues)
		case "security_opt":
			svc.SecurityOpt, issues = asStringList(val, name, key, line, issues)
		case "environment":
			svc.Environment, issues = asKeyValMap(val, name, key, line, issues)
		case "labels":
			svc.Labels, issues = asKeyValMap(val, name, key, line, issues)
		case "depends_on":
			svc.DependsOn, issues = asDependsOn(val, name, line, issues)
		case "healthcheck":
			svc.Healthcheck, issues = asHealthcheck(val, name, line, issues)
		default:
			addErr("unknown_service_key", key, line, "unknown service key")
		}
	}
	return svc, issues
}

func asString(n *astNode, svc, field string, line int, issues []ValidationIssue) (string, []ValidationIssue) {
	switch n.kind {
	case astScalar, astBool, astInt:
		return n.str, issues
	default:
		return "", append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: field, Line: line, Message: field + " must be a string"})
	}
}

func asStringList(n *astNode, svc, field string, line int, issues []ValidationIssue) ([]string, []ValidationIssue) {
	if n.kind != astSeq {
		return nil, append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: field, Line: line, Message: field + " must be a sequence"})
	}
	out := make([]string, 0, len(n.sval))
	for _, it := range n.sval {
		var s string
		s, issues = asString(it, svc, field, it.line, issues)
		out = append(out, s)
	}
	return out, issues
}

func asStringOrList(n *astNode, svc, field string, line int, issues []ValidationIssue) ([]string, []ValidationIssue) {
	if n.kind == astSeq {
		return asStringList(n, svc, field, line, issues)
	}
	s, iss := asString(n, svc, field, line, issues)
	if s == "" {
		return nil, iss
	}
	return []string{s}, iss
}

func asKeyValMap(n *astNode, svc, field string, line int, issues []ValidationIssue) (map[string]string, []ValidationIssue) {
	out := map[string]string{}
	switch n.kind {
	case astMap:
		for _, k := range n.morder {
			v := n.mval[k]
			if v.kind == astNull {
				out[k] = ""
				continue
			}
			var s string
			s, issues = asString(v, svc, field, n.mlines[k], issues)
			out[k] = s
		}
	case astSeq:
		for _, it := range n.sval {
			var s string
			s, issues = asString(it, svc, field, it.line, issues)
			if k, v, ok := strings.Cut(s, "="); ok {
				out[strings.TrimSpace(k)] = v
			} else if strings.TrimSpace(s) != "" {
				out[strings.TrimSpace(s)] = ""
			}
		}
	default:
		issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: field, Line: line, Message: field + " must be a mapping or sequence"})
	}
	return out, issues
}

func asDependsOn(n *astNode, svc string, line int, issues []ValidationIssue) (map[string]DependsOnSpec, []ValidationIssue) {
	out := map[string]DependsOnSpec{}
	switch n.kind {
	case astSeq:
		for _, it := range n.sval {
			var s string
			s, issues = asString(it, svc, "depends_on", it.line, issues)
			if strings.TrimSpace(s) != "" {
				out[strings.TrimSpace(s)] = DependsOnSpec{}
			}
		}
	case astMap:
		for _, target := range n.morder {
			cfg := n.mval[target]
			var dep DependsOnSpec
			if cfg.kind == astMap {
				if cn, ok := cfg.mval["condition"]; ok {
					dep.Condition, issues = asString(cn, svc, "depends_on.condition", cfg.mlines["condition"], issues)
				}
			} else if cfg.kind != astNull {
				issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: "depends_on", Line: n.mlines[target], Message: "depends_on entry must be a mapping"})
			}
			out[target] = dep
		}
	default:
		issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: "depends_on", Line: line, Message: "depends_on must be a sequence or mapping"})
	}
	return out, issues
}

func asHealthcheck(n *astNode, svc string, line int, issues []ValidationIssue) (*HealthcheckSpec, []ValidationIssue) {
	if n.kind != astMap {
		return nil, append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: "healthcheck", Line: line, Message: "healthcheck must be a mapping"})
	}
	hc := &HealthcheckSpec{}
	for _, k := range n.morder {
		v := n.mval[k]
		vl := n.mlines[k]
		switch k {
		case "test":
			hc.Test, issues = asStringOrList(v, svc, "healthcheck.test", vl, issues)
		case "interval":
			hc.Interval, issues = asString(v, svc, "healthcheck.interval", vl, issues)
		case "timeout":
			hc.Timeout, issues = asString(v, svc, "healthcheck.timeout", vl, issues)
		case "start_period":
			hc.StartPeriod, issues = asString(v, svc, "healthcheck.start_period", vl, issues)
		case "retries":
			if v.kind != astInt {
				issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: "healthcheck.retries", Line: vl, Message: "retries must be an integer"})
				continue
			}
			hc.Retries = v.ival
		case "disable":
			if v.kind != astBool {
				issues = append(issues, ValidationIssue{Severity: "error", Code: "invalid_value", Service: svc, Field: "healthcheck.disable", Line: vl, Message: "disable must be a boolean"})
				continue
			}
			hc.Disable = v.bval
		default:
			issues = append(issues, ValidationIssue{Severity: "error", Code: "unknown_healthcheck_key", Service: svc, Field: "healthcheck." + k, Line: vl, Message: "unknown healthcheck key"})
		}
	}
	return hc, issues
}

func stripYAMLComment(line string) string {
	var inSingle, inDouble bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' && inDouble && i+1 < len(line) {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == '#' && !inSingle && !inDouble {
			if i == 0 || line[i-1] == ' ' {
				return line[:i]
			}
		}
	}
	return line
}

func splitYAMLKeyVal(s string) (key, val string, ok bool) {
	var inSingle, inDouble bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && inDouble && i+1 < len(s) {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == ':' && !inSingle && !inDouble {
			if i+1 == len(s) || s[i+1] == ' ' {
				k := strings.TrimSpace(s[:i])
				if k == "" {
					return "", "", false
				}
				if uk, err := unquoteYAML(k); err == nil {
					k = uk
				}
				return k, s[i+1:], true
			}
		}
	}
	return "", "", false
}

func unquoteYAML(raw string) (string, error) {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		var b strings.Builder
		for i := 1; i < len(raw)-1; i++ {
			if raw[i] == '\\' && i+1 < len(raw)-1 {
				i++
				switch raw[i] {
				case '"', '\\':
					b.WriteByte(raw[i])
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				default:
					return "", errors.New("unsupported escape")
				}
				continue
			}
			b.WriteByte(raw[i])
		}
		return b.String(), nil
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'"), nil
	}
	return raw, nil
}

func splitInlineList(inner string) ([]string, error) {
	trimmed := strings.TrimSpace(inner)
	if trimmed == "" {
		return []string{}, nil
	}
	out := []string{}
	start := 0
	var inSingle, inDouble bool
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == '\\' && inDouble && i+1 < len(trimmed) {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == ',' && !inSingle && !inDouble {
			item := strings.TrimSpace(trimmed[start:i])
			if item == "" {
				return nil, errors.New("empty inline sequence item")
			}
			out = append(out, item)
			start = i + 1
		}
	}
	if inSingle || inDouble {
		return nil, errors.New("unterminated quote in inline sequence")
	}
	last := strings.TrimSpace(trimmed[start:])
	if last == "" {
		return nil, errors.New("trailing comma in inline sequence")
	}
	return append(out, last), nil
}
