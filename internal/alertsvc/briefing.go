package alertsvc

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// GenerateBriefing aggregates sanitized fleet/health/incident counts from Core SQLite,
// formats a clean-room morning briefing via modules/alerts, persists it, and delivers to configured channels.
func (s *Service) GenerateBriefing(ctx context.Context, windowHours int) (Briefing, error) {
	if windowHours == 0 {
		windowHours = 24
	}
	if windowHours < 1 || windowHours > 168 {
		return Briefing{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.ModuleAvailable(ctx) {
		return Briefing{}, ErrModuleUnavailable
	}
	now := s.clock().UTC()
	nowStr := stamp(now)

	summary, err := s.collectBriefingSummary(ctx, now, windowHours)
	if err != nil {
		return Briefing{}, err
	}
	req := wireBriefingRequest{
		GeneratedAt: nowStr,
		WindowHours: windowHours,
		Summary:     summary,
	}
	callCtx, cancel := context.WithTimeout(ctx, DefaultCallTimeout)
	var resp wireBriefingResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/briefing", req, &resp, DefaultCallTimeout)
	cancel()
	if callErr != nil {
		return Briefing{}, ErrModuleUnavailable
	}
	if !resp.OK || resp.Subject == "" || resp.TextBody == "" || resp.ContentHash == "" ||
		(resp.Severity != BriefingSeverityOK && resp.Severity != BriefingSeverityWarning && resp.Severity != BriefingSeverityCritical) {
		return Briefing{}, ErrInvalidResult
	}

	rec, err := s.store.InsertAlertBriefing(ctx, Briefing{
		GeneratedAt: resp.GeneratedAt,
		WindowHours: resp.WindowHours,
		Severity:    resp.Severity,
		Subject:     resp.Subject,
		TextBody:    resp.TextBody,
		ContentHash: resp.ContentHash,
		Delivered:   false,
	})
	if err != nil {
		return Briefing{}, err
	}

	deliveredAny, err := s.deliverBriefingToConfiguredChannels(ctx, rec, nowStr)
	if err != nil {
		return Briefing{}, err
	}
	if deliveredAny {
		if err := s.store.MarkAlertBriefingDelivered(ctx, rec.ID); err != nil {
			return Briefing{}, err
		}
		rec.Delivered = true
	}
	return rec, nil
}

func (s *Service) collectBriefingSummary(ctx context.Context, now time.Time, windowHours int) (wireBriefingSummaryInput, error) {
	nodeOnline := map[string]bool{}
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return wireBriefingSummaryInput{}, err
	}
	for _, n := range nodes {
		nodeOnline[n.NodeID] = n.Online
	}
	hosts, err := s.store.ListLatestHostMetrics(ctx)
	if err != nil {
		return wireBriefingSummaryInput{}, err
	}
	for _, h := range hosts {
		if _, exists := nodeOnline[h.NodeID]; !exists {
			nodeOnline[h.NodeID] = h.Online
		}
	}
	nodesTotal := len(nodeOnline)
	nodesOnline := 0
	for _, online := range nodeOnline {
		if online {
			nodesOnline++
		}
	}

	monitors, err := s.store.ListHealthMonitors(ctx)
	if err != nil {
		return wireBriefingSummaryInput{}, err
	}
	monitorsTotal, monitorsDown, monitorsDegraded := 0, 0, 0
	expiringCerts := []wireBriefingExpiringCert{}
	for _, m := range monitors {
		if !m.Enabled {
			continue
		}
		monitorsTotal++
		obs, obsErr := s.store.GetHealthObservation(ctx, m.ID)
		if obsErr != nil {
			return wireBriefingSummaryInput{}, obsErr
		}
		switch obs.State {
		case "down":
			monitorsDown++
		case "degraded":
			monitorsDegraded++
		}
		if m.Kind == "tls" && len(expiringCerts) < 200 {
			samples, sampErr := s.store.ListHealthSamples(ctx, m.ID, 1)
			if sampErr != nil {
				return wireBriefingSummaryInput{}, sampErr
			}
			if len(samples) > 0 && samples[0].State != "down" && samples[0].CertDaysLeft != nil {
				maxWarn := 14
				for _, th := range m.CertWarnDays {
					if th > maxWarn {
						maxWarn = th
					}
				}
				if *samples[0].CertDaysLeft <= maxWarn {
					safeName := m.Name
					if !isCleanRoomSafeText(safeName) {
						safeName = ""
					}
					notAfter := ""
					if samples[0].NotAfter != nil {
						notAfter = *samples[0].NotAfter
					}
					expiringCerts = append(expiringCerts, wireBriefingExpiringCert{
						MonitorID: m.ID,
						Name:      safeName,
						DaysLeft:  *samples[0].CertDaysLeft,
						NotAfter:  notAfter,
					})
				}
			}
		}
	}

	activeIncs, err := s.store.ListAlertIncidents(ctx, "active", 200)
	if err != nil {
		return wireBriefingSummaryInput{}, err
	}
	openIncidents := make([]wireBriefingIncident, 0, len(activeIncs))
	for _, inc := range activeIncs {
		openIncidents = append(openIncidents, wireBriefingIncident{
			ID:       fmt.Sprintf("inc-%d", inc.ID),
			RuleID:   inc.RuleID,
			Title:    sanitizeSummaryForIncident(inc.Summary, inc.EventType, inc.EntityID),
			Severity: inc.Severity,
			OpenedAt: inc.OpenedAt,
		})
	}

	sinceUTC := stamp(now.Add(-time.Duration(windowHours) * time.Hour))
	backupFailures, err := s.store.CountEventsSince(ctx, EventBackupRunFailed, sinceUTC)
	if err != nil {
		return wireBriefingSummaryInput{}, err
	}

	return wireBriefingSummaryInput{
		NodesTotal:       nodesTotal,
		NodesOnline:      nodesOnline,
		MonitorsTotal:    monitorsTotal,
		MonitorsDown:     monitorsDown,
		MonitorsDegraded: monitorsDegraded,
		OpenIncidents:    openIncidents,
		ExpiringCerts:    expiringCerts,
		BackupFailures:   backupFailures,
	}, nil
}

func briefingToDeliverSeverity(briefingSev string) string {
	switch briefingSev {
	case BriefingSeverityCritical:
		return SeverityCritical
	case BriefingSeverityWarning:
		return SeverityWarning
	default:
		return SeverityInfo
	}
}

func (s *Service) deliverBriefingToConfiguredChannels(ctx context.Context, br Briefing, nowStr string) (bool, error) {
	if s.secrets == nil {
		return false, nil
	}
	hashPrefix := br.ContentHash
	if len(hashPrefix) > 16 {
		hashPrefix = hashPrefix[:16]
	}
	dedupKey := "briefing:" + hashPrefix
	msg := wireDeliverMessage{
		Title:    br.Subject,
		Body:     br.TextBody,
		Severity: briefingToDeliverSeverity(br.Severity),
		DedupKey: dedupKey,
		Tags:     []string{"briefing"},
	}

	deliveredAny := false
	for _, ch := range canonicalChannels {
		env, configured, err := s.loadChannelEnvelope(ctx, ch)
		if err != nil {
			if _, insErr := s.store.InsertAlertDelivery(ctx, Delivery{
				DedupKey: dedupKey, Channel: ch, Status: "failed", ErrorClass: "secret_error", AttemptedAt: nowStr,
			}); insErr != nil {
				return deliveredAny, insErr
			}
			continue
		}
		if !configured {
			continue
		}
		status, code, errClass := s.callDeliverEndpoint(ctx, ch, env, msg)
		if _, err := s.store.InsertAlertDelivery(ctx, Delivery{
			DedupKey: dedupKey, Channel: ch, Status: status, StatusCode: code, ErrorClass: errClass, AttemptedAt: nowStr,
		}); err != nil {
			return deliveredAny, err
		}
		if status == "delivered" {
			deliveredAny = true
		}
	}
	return deliveredAny, nil
}
