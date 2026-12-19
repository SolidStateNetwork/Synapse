package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	// ProtocolVersion matches the active Synapse MCP JSON-RPC 2.0 specification version.
	ProtocolVersion = "2024-11-05"
	// ServerName identifies the Synapse Go Core MCP server in initialize responses.
	ServerName = "synapse-core-mcp"
	// DefaultVersion tracks the fallback Core version when Config.Version is omitted.
	DefaultVersion = "v2.5.1"
	// DefaultProjectID is used when callers do not supply a project_id.
	DefaultProjectID = "default-project"

	// MaxRequestBytes caps incoming JSON-RPC 2.0 payloads on HTTP and Stdio transports (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxResourceBytes caps regular-file reads for lexicon resources (2 MiB).
	MaxResourceBytes = 2 << 20
	// MaxToolOutputBytes caps serialized text output returned from tools/call (256 KiB).
	MaxToolOutputBytes = 256 << 10

	// DefaultRateLimitPerMin applies per MCP key ID when no key-specific limit is supplied.
	DefaultRateLimitPerMin = 60
	// MaxRateLimitBuckets bounds in-memory sliding-window buckets.
	MaxRateLimitBuckets = 512

	// ScopeRead permits inspection, resource reads, search, logs, telemetry, and diagnostics.
	ScopeRead = "read"
	// ScopeExecute permits non-admin operational mutations (reserved for Slice 2b).
	ScopeExecute = "execute"
	// ScopeAdmin permits all read, execute, and security-critical operations.
	ScopeAdmin = "admin"

	// CodeParseError is JSON-RPC 2.0 parse error.
	CodeParseError = -32700
	// CodeInvalidRequest is JSON-RPC 2.0 invalid request error.
	CodeInvalidRequest = -32600
	// CodeMethodNotFound is JSON-RPC 2.0 method/tool not found error.
	CodeMethodNotFound = -32601
	// CodeInvalidParams is JSON-RPC 2.0 invalid params error.
	CodeInvalidParams = -32602
	// CodeInternalError is JSON-RPC 2.0 internal error.
	CodeInternalError = -32603
	// CodeForbidden is returned on scope denial or forbidden actions.
	CodeForbidden = -32001
	// CodeRateLimited is returned when per-key sliding-window limits are exceeded.
	CodeRateLimited = -32002
)

var (
	// ProjectIDPattern validates lowercase slug project identifiers.
	ProjectIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

	// ErrInvalidParams signals caller parameter validation errors mapped to -32602.
	ErrInvalidParams = errors.New("mcp: invalid params")
	// ErrForbiddenScope signals insufficient scope or blocked operation mapped to -32001.
	ErrForbiddenScope = errors.New("mcp: forbidden")
)

// Caller captures authenticated caller identity and granted MCP scopes.
type Caller struct {
	Actor           string
	KeyID           string
	Scopes          []string
	ProjectID       string
	RateLimitPerMin int
	AutonomyTier    string
}

// Request models an inbound JSON-RPC 2.0 request envelope.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCError models a JSON-RPC 2.0 error object without stack traces or secret echoes.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Response models an outbound JSON-RPC 2.0 response envelope.
type Response struct {
	JSONRPC        string    `json:"jsonrpc"`
	ID             any       `json:"id"`
	Result         any       `json:"result,omitempty"`
	Error          *RPCError `json:"error,omitempty"`
	IsNotification bool      `json:"-"`
}

// MarshalJSON ensures result (even {}) appears strictly on success and error strictly on failure.
func (r Response) MarshalJSON() ([]byte, error) {
	if r.Error != nil {
		return json.Marshal(struct {
			JSONRPC string    `json:"jsonrpc"`
			ID      any       `json:"id"`
			Error   *RPCError `json:"error"`
		}{
			JSONRPC: "2.0",
			ID:      r.ID,
			Error:   r.Error,
		})
	}
	res := r.Result
	if res == nil {
		res = map[string]any{}
	}
	return json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      any    `json:"id"`
		Result  any    `json:"result"`
	}{
		JSONRPC: "2.0",
		ID:      r.ID,
		Result:  res,
	})
}

// ToolAnnotations carries explicit MCP boolean safety annotations (never omitted).
type ToolAnnotations struct {
	Title           string `json:"title"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

// ToolDefinition describes one MCP tool in tools/list.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations ToolAnnotations `json:"annotations"`
}

// ToolContent holds one content item returned by tools/call.
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult wraps the standard MCP tools/call result payload.
type CallToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError"`
}

// ResourceDefinition describes one allowlisted lexicon resource in resources/list.
type ResourceDefinition struct {
	URI      string `json:"uri"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
}

// ResourceContents holds one read resource payload returned by resources/read.
type ResourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType"`
	Text     string `json:"text"`
}

// ValidateProjectID enforces ^[a-z0-9][a-z0-9-]{1,63}$ without traversal or control chars.
func ValidateProjectID(id string) error {
	if id == "" || hasControlChar(id) || strings.Contains(id, "..") || !ProjectIDPattern.MatchString(id) {
		return ErrInvalidParams
	}
	return nil
}

// IsValidScope reports whether scope is one of read, execute, or admin.
func IsValidScope(scope string) bool {
	return scope == ScopeRead || scope == ScopeExecute || scope == ScopeAdmin
}

// HasScope reports whether granted scopes satisfy required (admin implies read and execute).
func HasScope(granted []string, required string) bool {
	if !IsValidScope(required) || len(granted) == 0 {
		return false
	}
	if slices.Contains(granted, ScopeAdmin) {
		return true
	}
	return slices.Contains(granted, required)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func errorResponse(id any, code int, message string) *Response {
	return &Response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	}
}

func okResponse(id, result any, isNotification bool) *Response {
	return &Response{
		JSONRPC:        "2.0",
		ID:             id,
		Result:         result,
		IsNotification: isNotification,
	}
}

func decodeStrictJSON(raw []byte, dst any) error {
	if len(raw) > MaxRequestBytes {
		return ErrInvalidParams
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ErrInvalidParams
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON token")
	}
	return nil
}

func parseRequest(raw []byte) (Request, any, bool, *Response) {
	if len(raw) > MaxRequestBytes {
		return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "request payload exceeds 1 MiB limit")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "empty request payload")
	}
	if trimmed[0] != '{' {
		if !json.Valid(trimmed) {
			return Request{}, nil, false, errorResponse(nil, CodeParseError, "malformed JSON payload")
		}
		return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "JSON-RPC request must be an object")
	}

	var req Request
	if err := decodeStrictJSON(trimmed, &req); err != nil {
		if !json.Valid(trimmed) {
			return Request{}, nil, false, errorResponse(nil, CodeParseError, "malformed JSON payload")
		}
		return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "invalid JSON-RPC request envelope")
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" || hasControlChar(req.Method) {
		return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "invalid jsonrpc version or method")
	}

	hasID := len(bytes.TrimSpace(req.ID)) > 0
	var parsedID any
	if hasID {
		id, ok := parseRPCID(req.ID)
		if !ok {
			return Request{}, nil, false, errorResponse(nil, CodeInvalidRequest, "invalid JSON-RPC id (expected string, number, or null)")
		}
		parsedID = id
	}
	return req, parsedID, hasID, nil
}

func parseRPCID(raw json.RawMessage) (any, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, false
		}
		return s, true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		if err := json.Unmarshal(trimmed, &n); err != nil {
			return nil, false
		}
		return n, true
	default:
		return nil, false
	}
}
