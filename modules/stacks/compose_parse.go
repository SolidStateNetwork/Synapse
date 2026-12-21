package stacks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxASTDepth = 16

// ComposeSpec is the normalized representation of a validated Docker Compose file.
type ComposeSpec struct {
	Name     string                       `json:"name,omitempty"`
	Services map[string]ServiceSpec       `json:"services"`
	Volumes  map[string]NamedResourceSpec `json:"volumes,omitempty"`
	Networks map[string]NamedResourceSpec `json:"networks,omitempty"`
}

// NamedResourceSpec represents a top-level named volume or network declaration.
type NamedResourceSpec struct {
	Name     string `json:"name,omitempty"`
	Driver   string `json:"driver,omitempty"`
	External bool   `json:"external,omitempty"`
}

// DependsOnSpec describes a service dependency edge and its optional condition.
type DependsOnSpec struct {
	Condition string `json:"condition,omitempty"`
}

// HealthcheckSpec describes a service healthcheck configuration.
type HealthcheckSpec struct {
	Test        []string `json:"test,omitempty"`
	Interval    string   `json:"interval,omitempty"`
	Timeout     string   `json:"timeout,omitempty"`
	Retries     int      `json:"retries,omitempty"`
	StartPeriod string   `json:"start_period,omitempty"`
	Disable     bool     `json:"disable,omitempty"`
}

// ServiceSpec describes a single Docker Compose service.
type ServiceSpec struct {
	Image         string                   `json:"image,omitempty"`
	ContainerName string                   `json:"container_name,omitempty"`
	Restart       string                   `json:"restart,omitempty"`
	Command       []string                 `json:"command,omitempty"`
	Entrypoint    []string                 `json:"entrypoint,omitempty"`
	Ports         []string                 `json:"ports,omitempty"`
	Environment   map[string]string        `json:"environment,omitempty"`
	EnvFile       []string                 `json:"env_file,omitempty"`
	Volumes       []string                 `json:"volumes,omitempty"`
	Networks      []string                 `json:"networks,omitempty"`
	DependsOn     map[string]DependsOnSpec `json:"depends_on,omitempty"`
	Healthcheck   *HealthcheckSpec         `json:"healthcheck,omitempty"`
	Labels        map[string]string        `json:"labels,omitempty"`
	Privileged    bool                     `json:"privileged,omitempty"`
	NetworkMode   string                   `json:"network_mode,omitempty"`
	PID           string                   `json:"pid,omitempty"`
	IPC           string                   `json:"ipc,omitempty"`
	UsernsMode    string                   `json:"userns_mode,omitempty"`
	CapAdd        []string                 `json:"cap_add,omitempty"`
	Devices       []string                 `json:"devices,omitempty"`
	SecurityOpt   []string                 `json:"security_opt,omitempty"`
}

// ValidationIssue describes a single line-numbered parse or policy finding.
type ValidationIssue struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Service  string `json:"service,omitempty"`
	Field    string `json:"field,omitempty"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

type astKind int

const (
	astNull astKind = iota
	astScalar
	astBool
	astInt
	astMap
	astSeq
)

type astNode struct {
	kind   astKind
	line   int
	str    string
	bval   bool
	ival   int
	mval   map[string]*astNode
	mlines map[string]int
	morder []string
	sval   []*astNode
}

// ParseComposeSpec parses canonical JSON or a strict indentation-based Compose YAML subset.
func ParseComposeSpec(raw string) (*ComposeSpec, []ValidationIssue, error) {
	issues := []ValidationIssue{}
	addErr := func(code, svc, field string, line int, msg string) {
		issues = append(issues, ValidationIssue{Severity: "error", Code: code, Service: svc, Field: field, Line: line, Message: msg})
	}
	if strings.TrimSpace(raw) == "" {
		addErr("empty_compose", "", "", 1, "compose specification is empty")
		return nil, issues, errors.New("compose specification is empty")
	}
	if len(raw) > MaxComposeBytes {
		addErr("compose_too_large", "", "", 1, "compose specification exceeds 256 KiB limit")
		return nil, issues, errors.New("compose specification too large")
	}
	if !utf8.ValidString(raw) {
		addErr("invalid_utf8", "", "", 1, "compose specification must be valid UTF-8")
		return nil, issues, errors.New("compose specification invalid UTF-8")
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	isJSON := strings.HasPrefix(strings.TrimSpace(normalized), "{")
	for idx, ln := range strings.Split(normalized, "\n") {
		lineNum := idx + 1
		for _, r := range ln {
			if (r < 0x20 && r != '\t') || r == 0x7f {
				addErr("invalid_control_char", "", "", lineNum, "compose contains forbidden control character")
				return nil, issues, errors.New("compose contains control character")
			}
		}
		if !isJSON && strings.HasPrefix(strings.TrimLeft(ln, " "), "\t") {
			addErr("tab_indentation", "", "", lineNum, "tab indentation is not allowed in Compose YAML")
			return nil, issues, errors.New("tab indentation is not allowed")
		}
	}
	var root *astNode
	var parseErr error
	if isJSON {
		root, issues, parseErr = parseComposeJSON(normalized, issues)
	} else {
		root, issues, parseErr = parseComposeYAML(normalized, issues)
	}
	if parseErr != nil || root == nil {
		if parseErr == nil {
			parseErr = errors.New("failed to parse compose specification")
		}
		return nil, issues, parseErr
	}
	spec, convIssues := convertASTToCompose(root)
	issues = append(issues, convIssues...)
	for _, iss := range issues {
		if iss.Severity == "error" {
			return nil, issues, errors.New("compose specification failed schema validation")
		}
	}
	return spec, issues, nil
}

func parseComposeJSON(raw string, issues []ValidationIssue) (*astNode, []ValidationIssue, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	node, err := readJSONValue(dec, 0)
	if err != nil {
		code := "json_syntax_error"
		if strings.Contains(err.Error(), "duplicate key") {
			code = "duplicate_key"
		}
		issues = append(issues, ValidationIssue{Severity: "error", Code: code, Line: 1, Message: err.Error()})
		return nil, issues, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		err = errors.New("unexpected trailing JSON token")
		issues = append(issues, ValidationIssue{Severity: "error", Code: "json_syntax_error", Line: 1, Message: err.Error()})
		return nil, issues, err
	}
	if node.kind != astMap {
		err = errors.New("compose JSON root must be an object")
		issues = append(issues, ValidationIssue{Severity: "error", Code: "json_syntax_error", Line: 1, Message: err.Error()})
		return nil, issues, err
	}
	return node, issues, nil
}

func readJSONValue(dec *json.Decoder, depth int) (*astNode, error) {
	if depth > maxASTDepth {
		return nil, errors.New("compose nesting exceeds maximum depth")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		if v == '{' {
			n := &astNode{kind: astMap, line: 1, mval: map[string]*astNode{}, mlines: map[string]int{}}
			for dec.More() {
				ktok, kerr := dec.Token()
				if kerr != nil {
					return nil, kerr
				}
				key, ok := ktok.(string)
				if !ok {
					return nil, errors.New("expected JSON object key")
				}
				if _, dup := n.mval[key]; dup {
					return nil, fmt.Errorf("duplicate key %q", key)
				}
				child, cerr := readJSONValue(dec, depth+1)
				if cerr != nil {
					return nil, cerr
				}
				n.mval[key], n.mlines[key] = child, 1
				n.morder = append(n.morder, key)
			}
			_, err = dec.Token()
			return n, err
		}
		if v == '[' {
			n := &astNode{kind: astSeq, line: 1, sval: []*astNode{}}
			for dec.More() {
				child, cerr := readJSONValue(dec, depth+1)
				if cerr != nil {
					return nil, cerr
				}
				n.sval = append(n.sval, child)
			}
			_, err = dec.Token()
			return n, err
		}
		return nil, errors.New("unexpected JSON delimiter")
	case string:
		return &astNode{kind: astScalar, line: 1, str: v}, nil
	case bool:
		return &astNode{kind: astBool, line: 1, bval: v, str: strconv.FormatBool(v)}, nil
	case json.Number:
		iv, ierr := v.Int64()
		if ierr == nil {
			return &astNode{kind: astInt, line: 1, ival: int(iv), str: v.String()}, nil
		}
		return &astNode{kind: astScalar, line: 1, str: v.String()}, nil
	case nil:
		return &astNode{kind: astNull, line: 1}, nil
	default:
		return nil, errors.New("unsupported JSON token")
	}
}

type yamlLine struct {
	num     int
	indent  int
	content string
}

func parseComposeYAML(raw string, issues []ValidationIssue) (*astNode, []ValidationIssue, error) {
	lines := make([]yamlLine, 0)
	for i, orig := range strings.Split(raw, "\n") {
		lineNum := i + 1
		stripped := stripYAMLComment(orig)
		trimmed := strings.TrimSpace(stripped)
		if trimmed == "" {
			continue
		}
		if trimmed == "---" || trimmed == "..." || strings.HasPrefix(trimmed, "--- ") {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_multi_document", Line: lineNum, Message: "multi-document YAML markers are forbidden"})
			return nil, issues, errors.New("multi-document YAML forbidden")
		}
		indent := len(stripped) - len(strings.TrimLeft(stripped, " "))
		lines = append(lines, yamlLine{num: lineNum, indent: indent, content: trimmed})
	}
	if len(lines) == 0 {
		issues = append(issues, ValidationIssue{Severity: "error", Code: "empty_compose", Line: 1, Message: "compose specification is empty"})
		return nil, issues, errors.New("empty compose")
	}
	pos := 0
	root, iss, err := parseYAMLMap(lines, &pos, lines[0].indent, 0)
	issues = append(issues, iss...)
	if err != nil {
		return nil, issues, err
	}
	if pos < len(lines) {
		issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_syntax_error", Line: lines[pos].num, Message: "unexpected trailing indentation"})
		return nil, issues, errors.New("unexpected trailing YAML content")
	}
	return root, issues, nil
}

func parseYAMLMap(lines []yamlLine, pos *int, indent, depth int) (*astNode, []ValidationIssue, error) {
	if depth > maxASTDepth {
		return nil, []ValidationIssue{{Severity: "error", Code: "yaml_syntax_error", Line: lines[*pos].num, Message: "compose nesting exceeds maximum depth"}}, errors.New("max depth exceeded")
	}
	node := &astNode{kind: astMap, line: lines[*pos].num, mval: map[string]*astNode{}, mlines: map[string]int{}}
	var issues []ValidationIssue
	for *pos < len(lines) {
		ln := lines[*pos]
		if ln.indent < indent {
			break
		}
		if ln.indent > indent {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_syntax_error", Line: ln.num, Message: "unexpected indentation"})
			return nil, issues, errors.New("unexpected indentation")
		}
		if strings.HasPrefix(ln.content, "- ") || ln.content == "-" {
			break
		}
		key, valRaw, ok := splitYAMLKeyVal(ln.content)
		if !ok {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_syntax_error", Line: ln.num, Message: "expected mapping key: value"})
			return nil, issues, errors.New("invalid YAML mapping")
		}
		if key == "<<" {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_anchor_or_alias", Line: ln.num, Message: "YAML merge keys are forbidden"})
			return nil, issues, errors.New("YAML merge key forbidden")
		}
		if _, dup := node.mval[key]; dup {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "duplicate_key", Line: ln.num, Message: "duplicate key in mapping"})
			return nil, issues, errors.New("duplicate YAML key")
		}
		*pos++
		valTrim := strings.TrimSpace(valRaw)
		if valTrim == "" {
			if *pos < len(lines) && (lines[*pos].indent > indent || (lines[*pos].indent == indent && (strings.HasPrefix(lines[*pos].content, "- ") || lines[*pos].content == "-"))) {
				var child *astNode
				var iss []ValidationIssue
				var err error
				if strings.HasPrefix(lines[*pos].content, "- ") || lines[*pos].content == "-" {
					child, iss, err = parseYAMLSeq(lines, pos, lines[*pos].indent, depth+1)
				} else {
					child, iss, err = parseYAMLMap(lines, pos, lines[*pos].indent, depth+1)
				}
				issues = append(issues, iss...)
				if err != nil {
					return nil, issues, err
				}
				node.mval[key], node.mlines[key] = child, ln.num
				node.morder = append(node.morder, key)
				continue
			}
			node.mval[key], node.mlines[key] = &astNode{kind: astNull, line: ln.num}, ln.num
			node.morder = append(node.morder, key)
			continue
		}
		child, iss, err := parseYAMLScalarOrInline(valTrim, ln.num)
		issues = append(issues, iss...)
		if err != nil {
			return nil, issues, err
		}
		node.mval[key], node.mlines[key] = child, ln.num
		node.morder = append(node.morder, key)
	}
	return node, issues, nil
}

func parseYAMLSeq(lines []yamlLine, pos *int, indent, depth int) (*astNode, []ValidationIssue, error) {
	if depth > maxASTDepth {
		return nil, []ValidationIssue{{Severity: "error", Code: "yaml_syntax_error", Line: lines[*pos].num, Message: "compose nesting exceeds maximum depth"}}, errors.New("max depth exceeded")
	}
	node := &astNode{kind: astSeq, line: lines[*pos].num, sval: []*astNode{}}
	var issues []ValidationIssue
	for *pos < len(lines) {
		ln := lines[*pos]
		if ln.indent < indent {
			break
		}
		if ln.indent > indent {
			issues = append(issues, ValidationIssue{Severity: "error", Code: "yaml_syntax_error", Line: ln.num, Message: "unexpected sequence indentation"})
			return nil, issues, errors.New("unexpected sequence indentation")
		}
		if !strings.HasPrefix(ln.content, "- ") && ln.content != "-" {
			break
		}
		itemRaw := strings.TrimSpace(strings.TrimPrefix(ln.content, "-"))
		*pos++
		child, iss, err := parseYAMLScalarOrInline(itemRaw, ln.num)
		issues = append(issues, iss...)
		if err != nil {
			return nil, issues, err
		}
		node.sval = append(node.sval, child)
	}
	return node, issues, nil
}

func parseYAMLScalarOrInline(raw string, line int) (*astNode, []ValidationIssue, error) {
	if raw == "" || raw == "null" || raw == "~" {
		return &astNode{kind: astNull, line: line}, nil, nil
	}
	if raw == "{}" {
		return &astNode{kind: astMap, line: line, mval: map[string]*astNode{}, mlines: map[string]int{}}, nil, nil
	}
	if raw == "[]" {
		return &astNode{kind: astSeq, line: line, sval: []*astNode{}}, nil, nil
	}
	if (strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`)) || (strings.HasPrefix(raw, `'`) && strings.HasSuffix(raw, `'`)) {
		s, err := unquoteYAML(raw)
		if err != nil {
			return nil, []ValidationIssue{{Severity: "error", Code: "yaml_syntax_error", Line: line, Message: "invalid quoted scalar"}}, err
		}
		return &astNode{kind: astScalar, line: line, str: s}, nil, nil
	}
	if raw[0] == '&' || raw[0] == '*' {
		return nil, []ValidationIssue{{Severity: "error", Code: "yaml_anchor_or_alias", Line: line, Message: "YAML anchors and aliases are forbidden"}}, errors.New("YAML anchor/alias forbidden")
	}
	if raw[0] == '!' {
		return nil, []ValidationIssue{{Severity: "error", Code: "yaml_custom_tag", Line: line, Message: "YAML custom tags are forbidden"}}, errors.New("YAML custom tag forbidden")
	}
	if raw == "|" || raw == ">" || strings.HasPrefix(raw, "|-") || strings.HasPrefix(raw, ">-") {
		return nil, []ValidationIssue{{Severity: "error", Code: "yaml_syntax_error", Line: line, Message: "YAML block scalars are not supported"}}, errors.New("block scalar unsupported")
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		items, err := splitInlineList(raw[1 : len(raw)-1])
		if err != nil {
			return nil, []ValidationIssue{{Severity: "error", Code: "yaml_syntax_error", Line: line, Message: "invalid inline sequence"}}, err
		}
		seq := &astNode{kind: astSeq, line: line, sval: make([]*astNode, 0, len(items))}
		for _, it := range items {
			child, iss, cerr := parseYAMLScalarOrInline(it, line)
			if cerr != nil {
				return nil, iss, cerr
			}
			seq.sval = append(seq.sval, child)
		}
		return seq, nil, nil
	}
	if raw == "true" {
		return &astNode{kind: astBool, line: line, bval: true, str: "true"}, nil, nil
	}
	if raw == "false" {
		return &astNode{kind: astBool, line: line, bval: false, str: "false"}, nil, nil
	}
	if iv, err := strconv.Atoi(raw); err == nil {
		return &astNode{kind: astInt, line: line, ival: iv, str: raw}, nil, nil
	}
	return &astNode{kind: astScalar, line: line, str: raw}, nil, nil
}
