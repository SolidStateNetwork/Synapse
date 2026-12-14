package statussvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// healthEventPayload accepts final monitor references and deprecated component IDs.
type healthEventPayload struct {
	MonitorID   string `json:"monitor_id"`
	State       string `json:"state"`
	ComponentID string `json:"component_id"`
}

// HandleEvent is the outbox consumer for the status module. Health events update observed_state of
// health-sourced components idempotently; every event is then forwarded to the module so the outbox
// retries or dead-letters failed deliveries per contract.
func (s *Service) HandleEvent(ctx context.Context, env modulecontract.EventEnvelope) error {
	if err := s.applyHealthEvent(ctx, env); err != nil {
		return err
	}
	if s.runtime == nil {
		return ErrModuleUnavailable
	}
	_, err := s.runtime.DeliverEvent(ctx, ModuleName, env)
	return err
}

// applyHealthEvent persists health transitions. Malformed payloads, unknown ids, and non-health
// components are ignored; only unexpected store failures are returned.
func (s *Service) applyHealthEvent(ctx context.Context, env modulecontract.EventEnvelope) error {
	var state string
	switch env.Topic {
	case TopicHealthDown:
		state = stateMajorOutage
	case TopicHealthRecovered:
		state = stateOperational
	default:
		return nil
	}
	var payload healthEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return nil
	}
	if id := strings.TrimSpace(payload.MonitorID); id != "" {
		switch payload.State {
		case "down":
			state = stateMajorOutage
		case "degraded":
			state = "degraded"
		case "up", "recovered":
			state = stateOperational
		case "": // Topic supplies the state for compatible producers.
		default:
			return nil
		}
		_, err := s.store.WriterDB().ExecContext(ctx, `UPDATE status_components SET observed_state=?,observed_at=? WHERE source_kind='health' AND source_ref=?`, state, s.nowTS(), id)
		if err != nil {
			return fmt.Errorf("statussvc: apply monitor event: %w", err)
		}
		return nil
	}
	id := strings.TrimSpace(payload.ComponentID)
	if id == "" {
		return nil
	}
	err := s.store.SetHealthComponentObservedState(ctx, id, state, s.nowTS())
	if err == nil || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return fmt.Errorf("statussvc: apply health event: %w", err)
}
