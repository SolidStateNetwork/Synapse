package statussvc

import (
	"context"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// widgetPingState maps a widgets_ping_cache state onto the public component state enum.
func widgetPingState(ping store.WidgetPingRecord, ok bool) string {
	if !ok {
		return stateUnknown
	}
	switch ping.State {
	case "online":
		return stateOperational
	case "degraded":
		return "degraded"
	case "offline":
		return stateMajorOutage
	default:
		return stateUnknown
	}
}

// resolveState derives the effective component state Core-side without importing any module code.
func resolveState(rec store.StatusComponentRecord, pings map[string]store.WidgetPingRecord) string {
	switch rec.SourceKind {
	case sourceWidget:
		ping, ok := pings[rec.SourceRef]
		return widgetPingState(ping, ok)
	case sourceHealth:
		if componentStates[rec.ObservedState] {
			return rec.ObservedState
		}
		return stateUnknown
	default:
		if componentStates[rec.ManualState] {
			return rec.ManualState
		}
		return stateUnknown
	}
}

func toComponent(rec store.StatusComponentRecord, pings map[string]store.WidgetPingRecord, admin bool) Component {
	c := Component{
		ID:            rec.ID,
		Name:          rec.Name,
		SortOrder:     rec.SortOrder,
		SourceKind:    rec.SourceKind,
		ManualState:   rec.ManualState,
		ObservedState: rec.ObservedState,
		ObservedAt:    rec.ObservedAt,
		State:         resolveState(rec, pings),
		UpdatedAt:     formatTS(rec.UpdatedAt),
	}
	if c.ObservedState == "" {
		c.ObservedState = stateUnknown
	}
	if rec.SourceKind == sourceWidget {
		ping, ok := pings[rec.SourceRef]
		c.ObservedState, c.ObservedAt = widgetPingState(ping, ok), ping.CheckedAt
	}
	if admin {
		c.SourceRef = rec.SourceRef
	}
	return c
}

// componentView resolves a single component for API responses (admin view, includes SourceRef).
func (s *Service) componentView(ctx context.Context, rec store.StatusComponentRecord) (Component, error) {
	var pings map[string]store.WidgetPingRecord
	if rec.SourceKind == sourceWidget {
		var err error
		if pings, err = s.store.ListWidgetPings(ctx); err != nil {
			return Component{}, mapStoreErr("list widget pings", err)
		}
	}
	return toComponent(rec, pings, true), nil
}

func componentDetails(rec store.StatusComponentRecord, slug string) map[string]any {
	return map[string]any{
		"page_slug":    slug,
		"component_id": rec.ID,
		"name":         rec.Name,
		"sort_order":   rec.SortOrder,
		"source_kind":  rec.SourceKind,
		"manual_state": rec.ManualState,
	}
}

// CreateComponent adds a component to the page identified by slug.
func (s *Service) CreateComponent(ctx context.Context, actor, slug string, in ComponentInput) (Component, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Component{}, err
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return Component{}, err
	}
	name, err := normalizeLabel("name", in.Name)
	if err != nil {
		return Component{}, err
	}
	kind, ref, err := normalizeSource(in.SourceKind, in.SourceRef)
	if err != nil {
		return Component{}, err
	}
	manual, err := normalizeManualState(in.ManualState)
	if err != nil {
		return Component{}, err
	}
	now := s.nowTime()
	rec := store.StatusComponentRecord{
		ID:            s.newID("scmp"),
		PageID:        page.ID,
		Name:          name,
		SortOrder:     in.SortOrder,
		SourceKind:    kind,
		SourceRef:     ref,
		ManualState:   manual,
		ObservedState: stateUnknown,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.InsertStatusComponent(ctx, rec); err != nil {
		return Component{}, mapStoreErr("create component", err)
	}
	if err := s.record(ctx, actor, "status.component.created", "status_component:"+rec.ID,
		"status component created", componentDetails(rec, page.Slug)); err != nil {
		return Component{}, err
	}
	return s.componentView(ctx, rec)
}

// UpdateComponent applies patch to a component of the page identified by slug. Switching source_kind
// without a new source_ref clears the previous reference.
func (s *Service) UpdateComponent(ctx context.Context, actor, slug, id string, patch ComponentPatch) (Component, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Component{}, err
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return Component{}, err
	}
	rec, err := s.store.GetStatusComponent(ctx, page.ID, id)
	if err != nil {
		return Component{}, mapStoreErr("load component", err)
	}
	if patch.Name != nil {
		if rec.Name, err = normalizeLabel("name", *patch.Name); err != nil {
			return Component{}, err
		}
	}
	if patch.SortOrder != nil {
		rec.SortOrder = *patch.SortOrder
	}
	kind, ref := rec.SourceKind, rec.SourceRef
	if patch.SourceKind != nil {
		kind = *patch.SourceKind
		if patch.SourceRef == nil && kind != rec.SourceKind {
			ref = ""
		}
	}
	if patch.SourceRef != nil {
		ref = *patch.SourceRef
	}
	if rec.SourceKind, rec.SourceRef, err = normalizeSource(kind, ref); err != nil {
		return Component{}, err
	}
	if patch.ManualState != nil {
		if rec.ManualState, err = normalizeManualState(*patch.ManualState); err != nil {
			return Component{}, err
		}
	}
	rec.UpdatedAt = s.nowTime()
	if err := s.store.UpdateStatusComponent(ctx, rec); err != nil {
		return Component{}, mapStoreErr("update component", err)
	}
	if err := s.record(ctx, actor, "status.component.updated", "status_component:"+rec.ID,
		"status component updated", componentDetails(rec, page.Slug)); err != nil {
		return Component{}, err
	}
	return s.componentView(ctx, rec)
}

// DeleteComponent removes a component of the page identified by slug.
func (s *Service) DeleteComponent(ctx context.Context, actor, slug, id string) error {
	actor, err := requireActor(actor)
	if err != nil {
		return err
	}
	page, err := s.loadPage(ctx, slug)
	if err != nil {
		return err
	}
	if err := s.store.DeleteStatusComponent(ctx, page.ID, id); err != nil {
		return mapStoreErr("delete component", err)
	}
	return s.record(ctx, actor, "status.component.deleted", "status_component:"+id, "status component deleted",
		map[string]any{"page_slug": page.Slug, "component_id": id})
}
