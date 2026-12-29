package gatewayembed

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/pki"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/proxy"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

type redactedTokenView struct {
	TokenPrefix string                `json:"token_prefix"`
	ProjectID   string                `json:"project_id"`
	Tier        tunnelv1.AutonomyTier `json:"tier"`
	ExpiresAt   string                `json:"expires_at"`
	Used        bool                  `json:"used"`
	UsedBy      string                `json:"used_by,omitempty"`
}

func buildControlMux(
	authority *pki.Authority,
	nodeHub *hub.Hub,
	tokenMu *sync.RWMutex,
	internalToken string,
	version string,
	startedAt time.Time,
	tunnelPortFn func() int,
) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", newHealthzHandler(nodeHub, version, startedAt, tunnelPortFn))
	mux.HandleFunc("/api/v1/nodes", requireInternalAuth(internalToken, newControlNodesHandler(nodeHub)))
	mux.HandleFunc("/api/v1/tokens", requireInternalAuth(internalToken, newControlTokensHandler(authority, nodeHub, tokenMu)))
	mux.HandleFunc("/api/v1/nodes/evict", requireInternalAuth(internalToken, newControlEvictHandler(authority, nodeHub)))
	mux.HandleFunc("/api/v1/pty/stream", requireInternalAuth(internalToken, newControlPtyStreamHandler(nodeHub)))

	previewHandler := proxy.NewLivePreviewHandler(nodeHub)
	mux.HandleFunc("/preview/", requireInternalAuth(internalToken, func(w http.ResponseWriter, r *http.Request) {
		// Clear the server WriteTimeout per request so streaming/slow previews do not truncate at 30s.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		previewHandler.ServeHTTP(w, r)
	}))

	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"error": "not found",
		})
	})
	return securityHeadersMiddleware(mux)
}

func newControlNodesHandler(nodeHub *hub.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, "GET")
			return
		}
		nodes := []hub.NodeSummary{}
		if nodeHub != nil {
			if live := nodeHub.ListNodes(); live != nil {
				nodes = live
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"nodes": nodes,
		})
	}
}

func newControlTokensHandler(authority *pki.Authority, nodeHub *hub.Hub, tokenMu *sync.RWMutex) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			items := []redactedTokenView{}
			if authority != nil {
				if tokenMu != nil {
					tokenMu.RLock()
				}
				for _, tok := range authority.ListTokens() {
					if tok == nil {
						continue
					}
					items = append(items, redactedTokenView{
						TokenPrefix: RedactedTokenPrefix,
						ProjectID:   tok.ProjectID,
						Tier:        tok.Tier,
						ExpiresAt:   tok.ExpiresAt.UTC().Format(time.RFC3339),
						Used:        tok.Used,
						UsedBy:      tok.UsedBy,
					})
				}
				if tokenMu != nil {
					tokenMu.RUnlock()
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"tokens": items,
			})
		case http.MethodPost:
			var body struct {
				ProjectID  string                `json:"project_id"`
				Tier       tunnelv1.AutonomyTier `json:"tier"`
				TTLMinutes int                   `json:"ttl_minutes"`
			}
			if status, err := decodeStrictJSON(w, r, &body); err != nil {
				writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			if hasControlChar(body.ProjectID) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid project_id"})
				return
			}
			projectID := strings.TrimSpace(body.ProjectID)
			if projectID == "" {
				projectID = defaultProjectID
			}
			if !validProjectID(projectID) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid project_id"})
				return
			}
			tier := tunnelv1.AutonomyTier(strings.TrimSpace(string(body.Tier)))
			if tier == "" {
				tier = tunnelv1.Tier2WorkspaceJail
			}
			if !validAutonomyTier(tier) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid tier"})
				return
			}
			ttlMin := body.TTLMinutes
			if ttlMin == 0 {
				ttlMin = defaultTokenTTLMinutes
			}
			if ttlMin < 0 || ttlMin > maxTokenTTLMinutes {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ttl_minutes must be between 1 and 1440"})
				return
			}
			if tokenMu != nil {
				tokenMu.Lock()
			}
			entry := authority.CreateJoinToken(projectID, tier, time.Duration(ttlMin)*time.Minute)
			if tokenMu != nil {
				tokenMu.Unlock()
			}
			if nodeHub != nil {
				nodeHub.RecordEvent("bootstrap", "", fmt.Sprintf("Issued join token for project=%s tier=%s", projectID, entry.Tier), 0, nil)
			}
			writeJSON(w, http.StatusCreated, map[string]any{
				"token":      entry.Token,
				"project_id": entry.ProjectID,
				"tier":       entry.Tier,
				"expires_at": entry.ExpiresAt.UTC().Format(time.RFC3339),
			})
		default:
			writeMethodNotAllowed(w, "GET, POST")
		}
	}
}

func newControlEvictHandler(authority *pki.Authority, nodeHub *hub.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, "POST")
			return
		}
		var body struct {
			NodeID    string `json:"node_id"`
			SerialHex string `json:"serial_hex"`
			Reason    string `json:"reason"`
		}
		if status, err := decodeStrictJSON(w, r, &body); err != nil {
			writeJSON(w, status, map[string]any{"ok": false, "success": false, "error": err.Error()})
			return
		}
		if hasControlChar(body.NodeID) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": "invalid node_id"})
			return
		}
		nodeID := strings.TrimSpace(body.NodeID)
		if nodeID != "" && !validNodeID(nodeID) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": "invalid node_id"})
			return
		}
		serial, err := normalizeSerialHex(body.SerialHex)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": err.Error()})
			return
		}
		reason, err := validateReason(body.Reason)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": err.Error()})
			return
		}
		if nodeID == "" && serial == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": "either node_id or serial_hex is required"})
			return
		}
		if serial == "" && nodeID != "" && nodeHub != nil {
			if activeSerial := nodeHub.GetNodeCertSerial(nodeID); activeSerial != "" {
				if norm, normErr := normalizeSerialHex(activeSerial); normErr == nil {
					serial = norm
				}
			}
		}
		entry, err := authority.RevokeCertSerial(serial, nodeID, reason)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "success": false, "error": "revocation failed"})
			return
		}
		evicted := false
		if nodeHub != nil && nodeID != "" {
			evicted = nodeHub.EvictNode(nodeID, entry.Reason)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"success":         true,
			"revoked_entry":   entry,
			"session_evicted": evicted,
		})
	}
}
