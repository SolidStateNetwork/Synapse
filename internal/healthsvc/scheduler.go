package healthsvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// TransitionPayload is the final health.check.down/recovered schema; no targets.
type TransitionPayload struct {
	MonitorID           string `json:"monitor_id"`
	Name                string `json:"name"`
	ComponentRef        string `json:"component_ref,omitempty"`
	State               string `json:"state"`
	Previous            string `json:"previous"`
	CheckedAt           string `json:"checked_at"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	ErrorClass          string `json:"error_class"`
}
type CertificatePayload struct {
	MonitorID string `json:"monitor_id"`
	Name      string `json:"name"`
	DaysLeft  int    `json:"days_left"`
	Threshold int    `json:"threshold"`
	NotAfter  string `json:"not_after"`
}
type RefreshResult struct {
	Coalesced bool `json:"coalesced"`
	Probed    int  `json:"probed"`
}

// RunDue probes due enabled monitors, then performs daily 30-day retention.
// Module failures never become synthetic down samples or overwrite last-known state.
func (s *Service) RunDue(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.run(ctx, false)
	return err
}
func (s *Service) Refresh(ctx context.Context) (RefreshResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ModuleAvailable(ctx) {
		return RefreshResult{}, ErrModuleUnavailable
	}
	if s.refreshed && s.clock().Sub(s.lastRefresh) < TickInterval {
		return RefreshResult{Coalesced: true}, nil
	}
	n, err := s.run(ctx, true)
	if err != nil {
		return RefreshResult{Probed: n}, err
	}
	s.lastRefresh = s.clock()
	s.refreshed = true
	return RefreshResult{Probed: n}, nil
}
func (s *Service) run(ctx context.Context, force bool) (int, error) {
	now := s.clock().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if s.lastRetention.IsZero() || !day.Equal(s.lastRetention) {
		if err := s.store.PruneHealthSamples(ctx, stamp(now.Add(-30*24*time.Hour))); err != nil {
			return 0, err
		}
		s.lastRetention = day
	}
	if !s.ModuleAvailable(ctx) {
		return 0, ErrModuleUnavailable
	}
	recs, err := s.store.ListHealthMonitors(ctx)
	if err != nil {
		return 0, err
	}
	due := []store.HealthMonitorRecord{}
	for _, rec := range recs {
		if !rec.Enabled {
			continue
		}
		obs, err := s.store.GetHealthObservation(ctx, rec.ID)
		if err != nil {
			return 0, err
		}
		checked, _ := time.Parse(time.RFC3339Nano, obs.CheckedAt)
		if force || checked.IsZero() || !now.Before(checked.Add(time.Duration(rec.IntervalS)*time.Second)) {
			due = append(due, rec)
		}
	}
	n := 0
	for start := 0; start < len(due); start += MaxProbeBatch {
		end := min(start+MaxProbeBatch, len(due))
		batch := due[start:end]
		req := ProbeRequest{Targets: []ProbeTarget{}}
		budget := time.Duration(0)
		for _, rec := range batch {
			req.Targets = append(req.Targets, ProbeTarget{ID: rec.ID, Kind: rec.Kind, Target: rec.Target, ExpectedStatus: rec.ExpectedStatus, TimeoutMS: rec.TimeoutMS, CertWarnDays: rec.CertWarnDays})
			budget = max(budget, time.Duration(rec.TimeoutMS)*time.Millisecond)
		}
		budget += 2 * time.Second
		callCtx, cancel := context.WithTimeout(ctx, budget)
		var response ProbeResponse
		err := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/probe", req, &response, budget)
		cancel()
		if err != nil {
			return n, ErrModuleUnavailable
		}
		if !s.ModuleAvailable(ctx) {
			return n, ErrModuleUnavailable
		}
		if !validResponse(batch, response) {
			return n, ErrInvalidResult
		}
		byID := map[string]ProbeResult{}
		for _, r := range response.Results {
			byID[r.ID] = r
		}
		for _, rec := range batch {
			if err := s.persist(ctx, rec, byID[rec.ID]); err != nil {
				if errors.Is(err, store.ErrConflict) {
					continue
				}
				return n, err
			}
			n++
		}
	}
	return n, nil
}
func validResponse(batch []store.HealthMonitorRecord, response ProbeResponse) bool {
	if !response.OK || len(response.Results) != len(batch) {
		return false
	}
	expected := map[string]string{}
	for _, rec := range batch {
		expected[rec.ID] = rec.Kind
	}
	for _, r := range response.Results {
		kind, ok := expected[r.ID]
		if !ok {
			return false
		}
		delete(expected, r.ID)
		if r.State != "up" && r.State != "down" && r.State != "degraded" {
			return false
		}
		if r.LatencyMS < 0 || r.HTTPStatus < 0 || r.HTTPStatus > 599 {
			return false
		}
		switch r.ErrorClass {
		case "", "dns", "connect", "timeout", "tls", "status_mismatch", "blocked", "invalid", "other":
		default:
			return false
		}
		if _, err := time.Parse(time.RFC3339Nano, r.CheckedAt); err != nil {
			return false
		}
		if r.NotAfter != "" {
			if kind != "tls" || r.State == "down" || r.CertDaysLeft == nil {
				return false
			}
			if _, err := time.Parse(time.RFC3339Nano, r.NotAfter); err != nil {
				return false
			}
		}
	}
	return true
}
func (s *Service) persist(ctx context.Context, rec store.HealthMonitorRecord, r ProbeResult) error {
	prev, err := s.store.GetHealthObservation(ctx, rec.ID)
	if err != nil {
		return err
	}
	checked, _ := time.Parse(time.RFC3339Nano, r.CheckedAt)
	r.CheckedAt = stamp(checked)
	if prev.CheckedAt != "" {
		prior, err := time.Parse(time.RFC3339Nano, prev.CheckedAt)
		if err != nil {
			return err
		}
		if !checked.After(prior) {
			return store.ErrConflict
		}
	}
	next := prev
	next.CheckedAt = r.CheckedAt
	if r.State == "down" {
		next.ConsecutiveFailures++
		next.ConsecutiveSuccesses = 0
		if next.ConsecutiveFailures >= rec.FailureThreshold {
			next.State = "down"
		}
	} else {
		next.ConsecutiveSuccesses++
		next.ConsecutiveFailures = 0
		if prev.State != "down" || next.ConsecutiveSuccesses >= rec.RecoveryThreshold {
			next.State = r.State
		}
	}
	if next.State != prev.State {
		next.LastChangeAt = r.CheckedAt
	}
	sample := Sample{MonitorID: rec.ID, TS: r.CheckedAt, State: r.State, LatencyMS: r.LatencyMS, HTTPStatus: r.HTTPStatus, ErrorClass: r.ErrorClass, CertDaysLeft: r.CertDaysLeft}
	mutation := store.HealthResultMutation{Monitor: rec, Previous: prev, Observation: next, Sample: sample}
	topic, phase := "", ""
	if next.State == "down" && prev.State != "down" {
		topic = TopicDown
		phase = "down"
		mutation.OpenIncident = &Incident{ID: fmt.Sprintf("health:%s:%d", rec.ID, checked.UnixNano()), MonitorID: rec.ID, StartedAt: r.CheckedAt, LastErrorClass: r.ErrorClass}
	}
	if prev.State == "down" && next.State != "down" {
		topic = TopicRecovered
		phase = "recovered"
		mutation.CloseIncident = true
	}
	if r.NotAfter != "" {
		expiry, _ := time.Parse(time.RFC3339Nano, r.NotAfter)
		expiryText := stamp(expiry)
		mutation.Sample.NotAfter = &expiryText
		// Use exact verified expiry to cross thresholds, not rounded days_left.
		for _, threshold := range rec.CertWarnDays {
			if expiry.Sub(checked) <= time.Duration(threshold)*24*time.Hour {
				mutation.Notifications = append(mutation.Notifications, store.HealthCertNotification{MonitorID: rec.ID, Threshold: threshold, NotAfter: expiryText})
			}
		}
	}
	return s.store.CommitHealthResult(ctx, mutation, func(ctx context.Context, tx *sql.Tx, keys []store.HealthCertNotification) error {
		if topic != "" {
			p := TransitionPayload{MonitorID: rec.ID, Name: rec.Name, State: next.State, Previous: prev.State, CheckedAt: r.CheckedAt, ConsecutiveFailures: next.ConsecutiveFailures, ErrorClass: r.ErrorClass}
			key := fmt.Sprintf("health:%s:%s:%d", rec.ID, phase, checked.Unix())
			if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{TenantID: rec.TenantID, Topic: topic, IdempotencyKey: key, Payload: p}); err != nil {
				return err
			}
		}
		for _, key := range keys {
			p := CertificatePayload{MonitorID: rec.ID, Name: rec.Name, DaysLeft: *r.CertDaysLeft, Threshold: key.Threshold, NotAfter: key.NotAfter}
			idem := fmt.Sprintf("health:%s:cert:%d:%s", rec.ID, key.Threshold, key.NotAfter)
			if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{TenantID: rec.TenantID, Topic: TopicCertExpiring, IdempotencyKey: idem, Payload: p}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Start launches one owned 5-second ticker. Stop cancels and joins it.
// RunDue/Refresh remain usable without Start, UI or AI.
func (s *Service) Start(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.cancel != nil {
		return nil
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	done := s.done
	go func() {
		defer close(done)
		if s.hostSource != nil && ctx.Err() == nil {
			_, _ = s.RunHostPoll(ctx)
		}
		ticker := time.NewTicker(TickInterval)
		defer ticker.Stop()
		hostTicks := 0
		hostEvery := max(1, int(HostPollInterval/TickInterval))
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.RunDue(ctx)
				if s.hostSource != nil {
					hostTicks++
					if hostTicks >= hostEvery {
						hostTicks = 0
						_, _ = s.RunHostPoll(ctx)
					}
				}
			}
		}
	}()
	return nil
}
func (s *Service) Stop() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.cancel == nil {
		return
	}
	s.cancel()
	<-s.done
	s.cancel = nil
}
