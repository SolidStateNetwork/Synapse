package statussvc

import (
	"context"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func toPage(rec store.StatusPageRecord) Page {
	return Page{
		ID:             rec.ID,
		Slug:           rec.Slug,
		Title:          rec.Title,
		ComponentCount: rec.ComponentCount,
		CreatedAt:      formatTS(rec.CreatedAt),
		UpdatedAt:      formatTS(rec.UpdatedAt),
	}
}

func (s *Service) loadPage(ctx context.Context, slug string) (store.StatusPageRecord, error) {
	rec, err := s.store.GetStatusPageBySlug(ctx, slug)
	if err != nil {
		return store.StatusPageRecord{}, mapStoreErr("load page", err)
	}
	return rec, nil
}

// ListPages returns all status pages ordered by slug.
func (s *Service) ListPages(ctx context.Context) ([]Page, error) {
	recs, err := s.store.ListStatusPages(ctx)
	if err != nil {
		return nil, mapStoreErr("list pages", err)
	}
	out := make([]Page, 0, len(recs))
	for _, rec := range recs {
		out = append(out, toPage(rec))
	}
	return out, nil
}

// CreatePage creates a status page; a duplicate slug returns ErrExists.
func (s *Service) CreatePage(ctx context.Context, actor string, in PageInput) (Page, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Page{}, err
	}
	if err := validateSlug(in.Slug); err != nil {
		return Page{}, err
	}
	title, err := normalizeLabel("title", in.Title)
	if err != nil {
		return Page{}, err
	}
	now := s.nowTime()
	rec := store.StatusPageRecord{
		ID:        s.newID("spg"),
		TenantID:  defaultTenant,
		Slug:      in.Slug,
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.InsertStatusPage(ctx, rec); err != nil {
		return Page{}, mapStoreErr("create page", err)
	}
	if err := s.record(ctx, actor, "status.page.created", "status_page:"+rec.Slug, "status page created",
		map[string]any{"page_id": rec.ID, "slug": rec.Slug, "title": rec.Title}); err != nil {
		return Page{}, err
	}
	return toPage(rec), nil
}

// UpdatePage renames a status page. A patch without fields returns the page unchanged.
func (s *Service) UpdatePage(ctx context.Context, actor, slug string, patch PagePatch) (Page, error) {
	actor, err := requireActor(actor)
	if err != nil {
		return Page{}, err
	}
	rec, err := s.loadPage(ctx, slug)
	if err != nil {
		return Page{}, err
	}
	if patch.Title == nil {
		return toPage(rec), nil
	}
	title, err := normalizeLabel("title", *patch.Title)
	if err != nil {
		return Page{}, err
	}
	now := s.nowTime()
	if err := s.store.UpdateStatusPageTitle(ctx, rec.ID, title, now); err != nil {
		return Page{}, mapStoreErr("update page", err)
	}
	rec.Title, rec.UpdatedAt = title, now
	if err := s.record(ctx, actor, "status.page.updated", "status_page:"+rec.Slug, "status page updated",
		map[string]any{"page_id": rec.ID, "slug": rec.Slug, "title": rec.Title}); err != nil {
		return Page{}, err
	}
	return toPage(rec), nil
}

// DeletePage removes a status page together with its components and incidents.
func (s *Service) DeletePage(ctx context.Context, actor, slug string) error {
	actor, err := requireActor(actor)
	if err != nil {
		return err
	}
	rec, err := s.loadPage(ctx, slug)
	if err != nil {
		return err
	}
	if err := s.store.DeleteStatusPage(ctx, rec.ID); err != nil {
		return mapStoreErr("delete page", err)
	}
	s.mu.Lock()
	delete(s.lastHash, rec.ID)
	s.mu.Unlock()
	return s.record(ctx, actor, "status.page.deleted", "status_page:"+rec.Slug, "status page deleted",
		map[string]any{"page_id": rec.ID, "slug": rec.Slug, "component_count": rec.ComponentCount})
}

// GetPage returns a page with resolved components and incidents. SourceRef is only filled for RoleAdmin.
func (s *Service) GetPage(ctx context.Context, slug string, role string) (PageDetail, error) {
	rec, err := s.loadPage(ctx, slug)
	if err != nil {
		return PageDetail{}, err
	}
	comps, err := s.store.ListStatusComponents(ctx, rec.ID)
	if err != nil {
		return PageDetail{}, mapStoreErr("list components", err)
	}
	pings, err := s.store.ListWidgetPings(ctx)
	if err != nil {
		return PageDetail{}, mapStoreErr("list widget pings", err)
	}
	incs, err := s.store.ListStatusIncidents(ctx, rec.ID)
	if err != nil {
		return PageDetail{}, mapStoreErr("list incidents", err)
	}
	admin := role == RoleAdmin
	detail := PageDetail{
		Page:       toPage(rec),
		Components: make([]Component, 0, len(comps)),
		Incidents:  make([]Incident, 0, len(incs)),
	}
	for _, c := range comps {
		detail.Components = append(detail.Components, toComponent(c, pings, admin))
	}
	for _, i := range incs {
		detail.Incidents = append(detail.Incidents, toIncident(i))
	}
	return detail, nil
}
