package statussvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// snapshotPage, snapshotComponentInput, and snapshotRequest form the POST /v1/snapshot request.
// They deliberately carry no source_kind, source_ref, or ping data.
type snapshotPage struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

type snapshotComponentInput struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	SortOrder int               `json:"sort_order"`
	State     string            `json:"state"`
	Uptime    []store.HealthDay `json:"uptime,omitempty"`
	Uptime30D *float64          `json:"uptime_30d"`
}

type snapshotRequest struct {
	Page        snapshotPage             `json:"page"`
	Components  []snapshotComponentInput `json:"components"`
	Incidents   []Incident               `json:"incidents"`
	GeneratedAt string                   `json:"generated_at"`
}

type snapshotResponse struct {
	OK       bool     `json:"ok"`
	Snapshot Snapshot `json:"snapshot"`
}

// ModuleAvailable reports whether the status module is running healthy or degraded with a non-open circuit.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.runtime == nil {
		return false
	}
	rec, err := s.runtime.GetModule(ctx, ModuleName)
	if err != nil {
		return false
	}
	if rec.Status != modules.StatusHealthy && rec.Status != modules.StatusDegraded {
		return false
	}
	return rec.CircuitState != string(modules.CircuitOpen)
}

// buildSnapshotRequest assembles the sanitized module request for a page.
func (s *Service) buildSnapshotRequest(ctx context.Context, page store.StatusPageRecord) (snapshotRequest, error) {
	comps, err := s.store.ListStatusComponents(ctx, page.ID)
	if err != nil {
		return snapshotRequest{}, mapStoreErr("list components", err)
	}
	pings, err := s.store.ListWidgetPings(ctx)
	if err != nil {
		return snapshotRequest{}, mapStoreErr("list widget pings", err)
	}
	incs, err := s.store.ListStatusIncidents(ctx, page.ID)
	if err != nil {
		return snapshotRequest{}, mapStoreErr("list incidents", err)
	}
	req := snapshotRequest{
		Page:        snapshotPage{Slug: page.Slug, Title: page.Title},
		Components:  make([]snapshotComponentInput, 0, len(comps)),
		Incidents:   make([]Incident, 0, len(incs)),
		GeneratedAt: s.nowTS(),
	}
	for _, c := range comps {
		input := snapshotComponentInput{
			ID: c.ID, Name: c.Name, SortOrder: c.SortOrder, State: resolveState(c, pings),
		}
		if c.SourceKind == "health" {
			input.Uptime, input.Uptime30D, err = s.store.HealthDailyAvailability(ctx, c.SourceRef, s.nowTime())
			if err != nil {
				return snapshotRequest{}, mapStoreErr("health uptime", err)
			}
		}
		req.Components = append(req.Components, input)
	}
	for _, i := range incs {
		req.Incidents = append(req.Incidents, toIncident(i))
	}
	return req, nil
}

// Snapshot renders the page through the status module and publishes TopicSnapshotPublished
// whenever the returned content hash differs from the last hash seen for the page.
func (s *Service) Snapshot(ctx context.Context, slug string) (Snapshot, error) {
	if !s.ModuleAvailable(ctx) {
		return Snapshot{}, ErrModuleUnavailable
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return Snapshot{}, err
	}
	req, err := s.buildSnapshotRequest(ctx, page)
	if err != nil {
		return Snapshot{}, err
	}
	var resp snapshotResponse
	if err := s.runtime.CallJSON(ctx, ModuleName, http.MethodPost, "/v1/snapshot", req, &resp); err != nil {
		if errors.Is(err, modules.ErrModuleNotRunning) || errors.Is(err, modules.ErrCircuitOpen) {
			return Snapshot{}, ErrModuleUnavailable
		}
		return Snapshot{}, fmt.Errorf("statussvc: render snapshot: %w", err)
	}
	if !resp.OK {
		return Snapshot{}, errors.New("statussvc: render snapshot: module returned ok=false")
	}
	snap := resp.Snapshot
	if snap.Components == nil {
		snap.Components = []SnapshotComponent{}
	}
	if snap.Incidents == nil {
		snap.Incidents = []Incident{}
	}
	if err := s.publishIfChanged(ctx, page.ID, snap); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// publishIfChanged emits TopicSnapshotPublished once per distinct content hash and page.
func (s *Service) publishIfChanged(ctx context.Context, pageID string, snap Snapshot) error {
	if snap.ContentHash == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastHash[pageID] == snap.ContentHash {
		return nil
	}
	if s.events != nil {
		_, _, err := s.events.Publish(ctx, events.PublishInput{
			TenantID:       defaultTenant,
			Topic:          TopicSnapshotPublished,
			IdempotencyKey: "status:" + pageID + ":" + snap.ContentHash,
			Payload: map[string]string{
				"page_id":      pageID,
				"slug":         snap.Slug,
				"overall":      snap.Overall,
				"content_hash": snap.ContentHash,
			},
		})
		if err != nil {
			return fmt.Errorf("statussvc: publish snapshot event: %w", err)
		}
	}
	s.lastHash[pageID] = snap.ContentHash
	return nil
}
