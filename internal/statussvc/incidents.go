package statussvc

import (
	"context"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func toIncident(rec store.StatusIncidentRecord) Incident {
	return Incident{
		ID:         rec.ID,
		Title:      rec.Title,
		Body:       rec.Body,
		Severity:   rec.Severity,
		State:      rec.State,
		StartedAt:  rec.StartedAt,
		ResolvedAt: rec.ResolvedAt,
	}
}

func incidentDetails(rec store.StatusIncidentRecord, slug string) map[string]any {
	return map[string]any{
		"page_slug":   slug,
		"incident_id": rec.ID,
		"title":       rec.Title,
		"severity":    rec.Severity,
		"state":       rec.State,
	}
}

// CreateIncident opens a public incident on the page identified by slug.
func (s *Service) CreateIncident(ctx context.Context, actor, slug string, in IncidentInput) (Incident, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Incident{}, err
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return Incident{}, err
	}
	title, err := normalizeLabel("title", in.Title)
	if err != nil {
		return Incident{}, err
	}
	body, err := normalizeBody(in.Body)
	if err != nil {
		return Incident{}, err
	}
	if err := validateSeverity(in.Severity); err != nil {
		return Incident{}, err
	}
	rec := store.StatusIncidentRecord{
		ID:        s.newID("sinc"),
		PageID:    page.ID,
		Title:     title,
		Body:      body,
		Severity:  in.Severity,
		State:     incidentOpen,
		StartedAt: s.nowTS(),
	}
	if err := s.store.InsertStatusIncident(ctx, rec); err != nil {
		return Incident{}, mapStoreErr("create incident", err)
	}
	if err := s.record(ctx, actor, "status.incident.created", "status_incident:"+rec.ID,
		"status incident opened", incidentDetails(rec, page.Slug)); err != nil {
		return Incident{}, err
	}
	return toIncident(rec), nil
}

// UpdateIncident applies patch to an incident. Resolving an open incident stamps resolved_at;
// reopening clears it.
func (s *Service) UpdateIncident(ctx context.Context, actor, slug, id string, patch IncidentPatch) (Incident, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Incident{}, err
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return Incident{}, err
	}
	rec, err := s.store.GetStatusIncident(ctx, page.ID, id)
	if err != nil {
		return Incident{}, mapStoreErr("load incident", err)
	}
	if patch.Title != nil {
		if rec.Title, err = normalizeLabel("title", *patch.Title); err != nil {
			return Incident{}, err
		}
	}
	if patch.Body != nil {
		if rec.Body, err = normalizeBody(*patch.Body); err != nil {
			return Incident{}, err
		}
	}
	if patch.Severity != nil {
		if err := validateSeverity(*patch.Severity); err != nil {
			return Incident{}, err
		}
		rec.Severity = *patch.Severity
	}
	if patch.State != nil {
		next := *patch.State
		if err := validateIncidentState(next); err != nil {
			return Incident{}, err
		}
		switch {
		case next == incidentResolved && rec.State != incidentResolved:
			rec.ResolvedAt = s.nowTS()
		case next == incidentOpen:
			rec.ResolvedAt = ""
		}
		rec.State = next
	}
	if err := s.store.UpdateStatusIncident(ctx, rec); err != nil {
		return Incident{}, mapStoreErr("update incident", err)
	}
	if err := s.record(ctx, actor, "status.incident.updated", "status_incident:"+rec.ID,
		"status incident updated", incidentDetails(rec, page.Slug)); err != nil {
		return Incident{}, err
	}
	return toIncident(rec), nil
}
