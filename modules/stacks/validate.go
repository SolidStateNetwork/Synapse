package stacks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path"
	"regexp"
	"strings"
)

var (
	envInterpPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-+?])([^}]*))?\}`)
	hexDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

	forbiddenMountPaths = []string{
		"/", "/etc", "/etc/synapse", "/var/lib/synapse", "/run/synapse",
		"/var/run", "/run", "/proc", "/sys", "/dev", "/root", "/boot",
		"/usr", "/sbin", "/bin",
	}
	forbiddenSockets = []string{"docker.sock", "containerd.sock", "crio.sock"}
	statefulMarkers  = []string{"postgres", "mysql", "mariadb", "redis", "mongo", "sqlite", "minio", "rabbit"}
)

// ValidationPolicy controls optional relaxations for Compose guardrail checks.
type ValidationPolicy struct {
	AllowBindMounts      bool     `json:"allow_bind_mounts,omitempty"`
	AllowedBindPrefixes  []string `json:"allowed_bind_prefixes,omitempty"`
	AllowUnpinnedImages  bool     `json:"allow_unpinned_images,omitempty"`
	AllowPrivilegedPorts bool     `json:"allow_privileged_ports,omitempty"`
}

// ValidateComposeRequest is the payload for POST /v1/validate-compose.
type ValidateComposeRequest struct {
	Compose  string           `json:"compose"`
	Filename string           `json:"filename,omitempty"`
	Policy   ValidationPolicy `json:"policy,omitempty"`
}

// ValidateComposeResponse is returned by POST /v1/validate-compose.
type ValidateComposeResponse struct {
	OK               bool              `json:"ok"`
	Valid            bool              `json:"valid"`
	NormalizedSHA256 string            `json:"normalized_sha256,omitempty"`
	StartupOrder     []string          `json:"startup_order"`
	ReferencedVars   []string          `json:"referenced_vars"`
	HasBindMounts    bool              `json:"has_bind_mounts"`
	HasHostPorts     bool              `json:"has_host_ports"`
	Issues           []ValidationIssue `json:"issues"`
	Spec             *ComposeSpec      `json:"spec,omitempty"`
}

func (e *Engine) handleValidateCompose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req ValidateComposeRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, ValidateCompose(req))
}

// ValidateCompose parses and deterministically validates a Compose specification.
func ValidateCompose(req ValidateComposeRequest) ValidateComposeResponse {
	resp := ValidateComposeResponse{
		OK:             true,
		StartupOrder:   []string{},
		ReferencedVars: []string{},
		Issues:         []ValidationIssue{},
	}
	spec, parseIssues, err := ParseComposeSpec(req.Compose)
	resp.Issues = append(resp.Issues, parseIssues...)
	if err != nil || spec == nil {
		return resp
	}

	addIssue := func(sev, code, svc, field, msg string) {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: sev, Code: code, Service: svc, Field: field, Message: msg})
	}

	baseName := strings.ToLower(path.Base(strings.TrimSpace(req.Filename)))
	if baseName == "docker-compose.yml" || baseName == "docker-compose.yaml" {
		addIssue("warning", "legacy_compose_filename", "", "filename", "prefer compose.yaml over legacy docker-compose filename")
	}

	svcNames := sortedServiceNames(spec.Services)
	varSet := map[string]bool{}
	bindings := []portBinding{}
	deps := make(map[string][]string, len(svcNames))

	for _, name := range svcNames {
		svc := spec.Services[name]
		if svc.Privileged {
			addIssue("error", "privileged_container", name, "privileged", "privileged containers are forbidden")
		}
		validateNamespaces(name, svc, spec.Services, deps, addIssue)
		if hasBind := validateMounts(name, svc, spec.Volumes, req.Policy, addIssue); hasBind {
			resp.HasBindMounts = true
		}
		validateSecurityOpts(name, svc, addIssue)
		validateImage(name, svc, req.Policy, varSet, addIssue)
		validateServiceSecrets(name, svc, varSet, addIssue)
		if hasPort, svcBindings := validatePorts(name, svc, req.Policy, bindings, addIssue); hasPort {
			resp.HasHostPorts = true
			bindings = svcBindings
		}
		validateDependencies(name, svc, spec.Services, deps, addIssue)
		if strings.TrimSpace(svc.Restart) == "" {
			addIssue("warning", "missing_restart_policy", name, "restart", "consider setting restart: unless-stopped")
		}
		if isStatefulService(name, svc.Image) && !hasActiveHealthcheck(svc) {
			addIssue("warning", "stateful_service_missing_healthcheck", name, "healthcheck", "stateful service lacks an active healthcheck")
		}
	}

	order, hasCycle := topoSort(svcNames, deps)
	if hasCycle {
		addIssue("error", "dependency_cycle", "", "depends_on", "cyclic dependency detected across depends_on and network_mode")
	} else {
		resp.StartupOrder = order
	}

	resp.ReferencedVars = sortedKeys(varSet)
	resp.Valid = !hasBlockingIssue(resp.Issues)
	if resp.Valid {
		resp.Spec = spec
		if rawCanon, merr := json.Marshal(spec); merr == nil {
			sum := sha256.Sum256(rawCanon)
			resp.NormalizedSHA256 = hex.EncodeToString(sum[:])
		}
	}
	return resp
}

func validateMounts(name string, svc ServiceSpec, declared map[string]NamedResourceSpec, policy ValidationPolicy, add func(string, string, string, string, string)) bool {
	hasBind := false
	for _, entry := range svc.Volumes {
		parts := strings.Split(entry, ":")
		if len(parts) < 2 || len(parts) > 3 {
			add("error", "forbidden_mount_source", name, "volumes", "invalid volume mount specification")
			continue
		}
		src, dst := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if src == "" || dst == "" || hasTraversalSegment(src) || hasTraversalSegment(dst) {
			add("error", "forbidden_mount_source", name, "volumes", "mount contains empty path or traversal segment")
			continue
		}
		if isBindSource(src) {
			hasBind = true
			cleaned := path.Clean(src)
			if isForbiddenMountPath(cleaned) || containsForbiddenSocket(cleaned) {
				add("error", "forbidden_mount_source", name, "volumes", "mount source targets a forbidden host path or runtime socket")
				continue
			}
			if !policy.AllowBindMounts || !strings.HasPrefix(src, "/") || !matchesAllowedPrefix(cleaned, policy.AllowedBindPrefixes) {
				add("error", "bind_mount_disallowed", name, "volumes", "bind mount is not permitted by active policy")
			}
			continue
		}
		if _, ok := declared[src]; !ok {
			add("error", "undeclared_named_volume", name, "volumes", "named volume must be declared in top-level volumes")
		}
	}
	return hasBind
}

func isBindSource(src string) bool {
	return strings.HasPrefix(src, "/") || strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") || strings.HasPrefix(src, "~") || src == "." || src == ".."
}

func hasTraversalSegment(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func containsForbiddenSocket(p string) bool {
	low := strings.ToLower(p)
	for _, sock := range forbiddenSockets {
		if strings.Contains(low, sock) {
			return true
		}
	}
	return false
}

func isForbiddenMountPath(cleaned string) bool {
	for _, f := range forbiddenMountPaths {
		if f == "/" {
			if cleaned == "/" {
				return true
			}
			continue
		}
		if cleaned == f || strings.HasPrefix(cleaned, f+"/") || strings.HasPrefix(f, cleaned+"/") {
			return true
		}
	}
	return false
}

func matchesAllowedPrefix(cleaned string, prefixes []string) bool {
	for _, raw := range prefixes {
		p := strings.TrimSpace(raw)
		if !strings.HasPrefix(p, "/") || hasTraversalSegment(p) {
			continue
		}
		cp := path.Clean(p)
		if isForbiddenMountPath(cp) {
			continue
		}
		if cleaned == cp || strings.HasPrefix(cleaned, cp+"/") {
			return true
		}
	}
	return false
}

func validateSecurityOpts(name string, svc ServiceSpec, add func(string, string, string, string, string)) {
	if len(svc.CapAdd) > 0 {
		add("error", "dangerous_security_option", name, "cap_add", "adding Linux capabilities is forbidden")
	}
	if len(svc.Devices) > 0 {
		add("error", "dangerous_security_option", name, "devices", "host device pass-through is forbidden")
	}
	for _, opt := range svc.SecurityOpt {
		low := strings.ToLower(strings.TrimSpace(opt))
		if strings.Contains(low, "unconfined") || strings.Contains(low, "label:disable") || strings.Contains(low, "label=disable") {
			add("error", "dangerous_security_option", name, "security_opt", "unconfined or disabled MAC security_opt is forbidden")
		}
	}
}

func validateImage(name string, svc ServiceSpec, policy ValidationPolicy, vars map[string]bool, add func(string, string, string, string, string)) {
	img := strings.TrimSpace(svc.Image)
	if img == "" {
		add("error", "unpinned_image", name, "image", "service image must be specified")
		return
	}
	collectReferencedVars(img, vars)
	if idx := strings.IndexByte(img, '@'); idx >= 0 {
		if !hexDigestPattern.MatchString(img[idx+1:]) {
			add("error", "unpinned_image", name, "image", "image digest must be a lowercase sha256 digest")
		}
		return
	}
	if policy.AllowUnpinnedImages {
		return
	}
	lastSlash := strings.LastIndexByte(img, '/')
	lastColon := strings.LastIndexByte(img, ':')
	if lastColon <= lastSlash || lastColon == len(img)-1 {
		add("error", "unpinned_image", name, "image", "image must specify an explicit pinned tag or sha256 digest")
		return
	}
	tag := strings.ToLower(strings.TrimSpace(img[lastColon+1:]))
	if tag == "latest" || strings.HasSuffix(tag, ":-latest}") || strings.HasSuffix(tag, "-latest}") {
		add("error", "unpinned_image", name, "image", "image tag :latest is not permitted")
	}
}

func validateServiceSecrets(name string, svc ServiceSpec, vars map[string]bool, add func(string, string, string, string, string)) {
	for k, v := range svc.Environment {
		collectReferencedVars(v, vars)
		if containsHighConfidenceSecret(v) {
			add("error", "inline_secret_detected", name, "environment", "high-confidence secret pattern detected in environment value")
			continue
		}
		if isSecretLikeEnvKey(k) && v != "" && !isPureInterpolation(v) {
			add("error", "inline_secret_detected", name, "environment", "secret-like environment variable must use pure ${VAR} interpolation")
		}
	}
	for _, list := range [][]string{svc.Command, svc.Entrypoint} {
		for _, item := range list {
			collectReferencedVars(item, vars)
			if containsHighConfidenceSecret(item) {
				add("error", "inline_secret_detected", name, "command", "high-confidence secret pattern detected in service command")
			}
		}
	}
	for _, v := range svc.Labels {
		collectReferencedVars(v, vars)
		if containsHighConfidenceSecret(v) {
			add("error", "inline_secret_detected", name, "labels", "high-confidence secret pattern detected in service label")
		}
	}
}

func isPureInterpolation(v string) bool {
	trimmed := strings.TrimSpace(v)
	m := envInterpPattern.FindStringSubmatch(trimmed)
	if m == nil || m[0] != trimmed {
		return false
	}
	return m[3] == ""
}

func collectReferencedVars(s string, vars map[string]bool) {
	for _, m := range envInterpPattern.FindAllStringSubmatch(s, -1) {
		if m[1] != "" {
			vars[m[1]] = true
		}
	}
}
