package widgetsvc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	probePath   = "/v1/probe"
	probeMargin = 2 * time.Second
	eventTenant = "default"
)

type probeTarget struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	URL            string `json:"url"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
}

type probeRequest struct {
	Targets []probeTarget `json:"targets"`
}

type probeResult struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int64  `json:"latency_ms"`
	ErrorClass string `json:"error_class"`
	CheckedAt  string `json:"checked_at"`
}

type probeResponse struct {
	OK      bool          `json:"ok"`
	Results []probeResult `json:"results"`
}

func hasCheck(rec store.WidgetItemRecord) bool {
	return rec.CheckKind == checkKindHTTP || rec.CheckKind == checkKindAPI
}

// isDue reports whether a tile's cached result is older than its interval (or missing/unparsable).
func isDue(rec store.WidgetItemRecord, p store.WidgetPingRecord, hasPing bool, now time.Time) bool {
	if !hasPing {
		return true
	}
	checked, err := time.Parse(time.RFC3339, p.CheckedAt)
	if err != nil {
		return true
	}
	return now.Sub(checked) >= time.Duration(rec.CheckIntervalS)*time.Second
}

// RunDue probes every tile whose check interval has elapsed and returns the number of probed tiles.
func (s *Service) RunDue(ctx context.Context) (int, error) {
	if !s.ModuleAvailable(ctx) {
		return 0, ErrModuleUnavailable
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	recs, pings, err := s.loadState(ctx)
	if err != nil {
		return 0, err
	}
	now := s.now()
	due := make([]store.WidgetItemRecord, 0, len(recs))
	for _, rec := range recs {
		if !hasCheck(rec) {
			continue
		}
		p, ok := pings[rec.ID]
		if isDue(rec, p, ok, now) {
			due = append(due, rec)
		}
	}
	return s.probe(ctx, due, pings)
}

// Refresh re-probes all checked tiles visible to role unless a refresh for the role ran recently.
func (s *Service) Refresh(ctx context.Context, role string) (RefreshResult, error) {
	if !s.ModuleAvailable(ctx) {
		return RefreshResult{}, ErrModuleUnavailable
	}
	s.refreshMu.Lock()
	start := s.now()
	if last, ok := s.lastRefresh[role]; ok && start.Sub(last) < s.coalesce {
		s.refreshMu.Unlock()
		items, err := s.List(ctx, role)
		if err != nil {
			return RefreshResult{}, err
		}
		return RefreshResult{Items: items, Coalesced: true}, nil
	}
	probed, err := s.refreshProbe(ctx, role)
	if err == nil {
		s.lastRefresh[role] = start
	}
	s.refreshMu.Unlock()
	if err != nil {
		return RefreshResult{}, err
	}
	items, err := s.List(ctx, role)
	if err != nil {
		return RefreshResult{}, err
	}
	return RefreshResult{Items: items, Probed: probed}, nil
}

func (s *Service) refreshProbe(ctx context.Context, role string) (int, error) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	recs, pings, err := s.loadState(ctx)
	if err != nil {
		return 0, err
	}
	targets := make([]store.WidgetItemRecord, 0, len(recs))
	for _, rec := range recs {
		if hasCheck(rec) && visibleTo(role, rec.Roles) {
			targets = append(targets, rec)
		}
	}
	return s.probe(ctx, targets, pings)
}

func (s *Service) loadState(ctx context.Context) ([]store.WidgetItemRecord, map[string]store.WidgetPingRecord, error) {
	recs, err := s.store.ListWidgetItems(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("widgets: list items: %w", err)
	}
	pings, err := s.store.ListWidgetPings(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("widgets: list pings: %w", err)
	}
	return recs, pings, nil
}

// probe calls the module in batches of at most MaxProbeBatch targets and persists the results.
// It stops at the first failing batch; results of that batch are not written to the cache.
func (s *Service) probe(ctx context.Context, recs []store.WidgetItemRecord, pings map[string]store.WidgetPingRecord) (int, error) {
	probed := 0
	for start := 0; start < len(recs); start += MaxProbeBatch {
		batch := recs[start:min(start+MaxProbeBatch, len(recs))]
		if err := s.probeBatch(ctx, batch, pings); err != nil {
			return probed, err
		}
		probed += len(batch)
	}
	return probed, nil
}

func (s *Service) probeBatch(ctx context.Context, batch []store.WidgetItemRecord, pings map[string]store.WidgetPingRecord) error {
	req := probeRequest{Targets: make([]probeTarget, 0, len(batch))}
	byID := make(map[string]store.WidgetItemRecord, len(batch))
	maxTimeout := 0
	for _, rec := range batch {
		req.Targets = append(req.Targets, probeTarget{
			ID: rec.ID, Kind: rec.CheckKind, URL: rec.CheckURL,
			ExpectedStatus: rec.CheckExpectedStatus, TimeoutMS: rec.CheckTimeoutMS,
		})
		byID[rec.ID] = rec
		maxTimeout = max(maxTimeout, rec.CheckTimeoutMS)
	}
	budget := time.Duration(maxTimeout)*time.Millisecond + probeMargin
	var resp probeResponse
	if err := s.runtime.CallJSONWithTimeout(ctx, ModuleName, "POST", probePath, req, &resp, budget); err != nil {
		if errors.Is(err, modules.ErrModuleNotRunning) || errors.Is(err, modules.ErrCircuitOpen) {
			return fmt.Errorf("%w: %w", ErrModuleUnavailable, err)
		}
		return fmt.Errorf("widgets: probe call: %w", err)
	}
	if !resp.OK {
		return errors.New("widgets: probe rejected by module")
	}
	for _, r := range resp.Results {
		rec, ok := byID[r.ID]
		if !ok || !validProbeState(r.State) {
			continue
		}
		if err := s.applyResult(ctx, rec, r, pings); err != nil {
			return err
		}
	}
	return nil
}

func validProbeState(state string) bool {
	return state == stateOnline || state == stateOffline || state == stateDegraded
}

// applyResult persists one probe result and publishes transition events.
func (s *Service) applyResult(ctx context.Context, rec store.WidgetItemRecord, r probeResult, pings map[string]store.WidgetPingRecord) error {
	checked, err := time.Parse(time.RFC3339, r.CheckedAt)
	if err != nil {
		checked = s.now()
	}
	checkedStr := checked.UTC().Format(time.RFC3339)
	prev, hasPrev := pings[rec.ID]
	previous := stateUnknown
	if hasPrev && prev.State != "" {
		previous = prev.State
	}
	lastChange := prev.LastChangeAt
	if r.State != previous || lastChange == "" {
		lastChange = checkedStr
	}
	ping := store.WidgetPingRecord{
		ItemID: rec.ID, State: r.State, HTTPStatus: r.HTTPStatus, LatencyMS: r.LatencyMS,
		ErrorClass: r.ErrorClass, CheckedAt: checkedStr, LastChangeAt: lastChange,
	}
	if err := s.store.UpsertWidgetPing(ctx, ping); err != nil {
		return fmt.Errorf("widgets: %w", err)
	}
	pings[rec.ID] = ping
	topic := ""
	switch {
	case r.State == stateOffline && previous != stateOffline:
		topic = TopicTargetOffline
	case r.State == stateOnline && previous == stateOffline:
		topic = TopicTargetOnline
	}
	if topic == "" || s.events == nil {
		return nil
	}
	_, _, err = s.events.Publish(ctx, events.PublishInput{
		TenantID:       eventTenant,
		Topic:          topic,
		IdempotencyKey: fmt.Sprintf("widgets:%s:%s:%d", rec.ID, r.State, checked.Unix()),
		Payload: map[string]any{
			"id": rec.ID, "title": rec.Title, "category": rec.Category,
			"previous": previous, "state": r.State, "checked_at": checkedStr,
		},
	})
	if err != nil {
		return fmt.Errorf("widgets: publish event: %w", err)
	}
	return nil
}

// Start launches the background scheduler that calls RunDue every TickInterval. It is idempotent.
func (s *Service) Start(ctx context.Context) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.cancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.wg.Add(1)
	go s.loop(runCtx)
}

func (s *Service) loop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.RunDue(ctx)
		}
	}
}

// Stop cancels the scheduler and waits for it to exit. It is idempotent and safe without Start.
func (s *Service) Stop() {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.wg.Wait()
}
