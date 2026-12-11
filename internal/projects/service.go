package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// SourceNative identifies projects created directly in Go Core SQLite (/api/v2/projects).
	SourceNative = "native"
	// SourceLegacy identifies projects imported read-only from v2.5.1 <data-dir>/projects/*/State.json.
	SourceLegacy = "legacy"

	maxProjectNameLen        = 128
	maxProjectDescriptionLen = 1024
)

var (
	// ProjectIDPattern enforces lowercase slug IDs matching [a-z0-9][a-z0-9-]{2,63} on native creations.
	ProjectIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,63}$`)

	// ErrProjectNotFound indicates the requested project ID does not exist in SQLite.
	ErrProjectNotFound = errors.New("projects: project not found")
	// ErrProjectExists indicates a project with the same ID already exists.
	ErrProjectExists = errors.New("projects: project already exists")
	// ErrInvalidProjectID indicates the project ID violates [a-z0-9][a-z0-9-]{2,63}.
	ErrInvalidProjectID = errors.New("projects: invalid project id (expected [a-z0-9][a-z0-9-]{2,63})")
	// ErrInvalidProjectName indicates an empty or overlong project name.
	ErrInvalidProjectName = errors.New("projects: project name is required and must be at most 128 characters")
	// ErrInvalidProjectDescription indicates an overlong project description or empty patch payload.
	ErrInvalidProjectDescription = errors.New("projects: invalid project update payload")
)

// Project represents a row in the Go Core SQLite projects registry (ADR-024).
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// CreateInput holds parameters for POST /api/v2/projects.
type CreateInput struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// UpdateInput holds partial metadata fields for PATCH /api/v2/projects/{id}.
type UpdateInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

// ImportReport summarizes the idempotent read-only startup scan of legacy State.json files.
type ImportReport struct {
	Imported int `json:"imported"`
	Existing int `json:"existing"`
	Skipped  int `json:"skipped"`
}

// Service manages the SQLite projects registry and read-only legacy State.json import.
type Service struct {
	store *store.Store
	audit *audit.Logger
	now   func() time.Time
}

// NewService constructs a Project Registry Service backed by Store and Audit.
func NewService(st *store.Store, aud *audit.Logger) (*Service, error) {
	if st == nil || aud == nil {
		return nil, errors.New("projects: Store and Audit logger are required")
	}
	return &Service{
		store: st,
		audit: aud,
		now:   func() time.Time { return time.Now().UTC() },
	}, nil
}

// ImportLegacyStateFiles performs a one-time idempotent, strictly read-only scan of
// <dataDir>/projects/*/State.json, importing project_id, name, and description as source='legacy'.
// Malformed or incomplete State.json files are skipped and counted in ImportReport.Skipped.
func (s *Service) ImportLegacyStateFiles(ctx context.Context, dataDir string) (ImportReport, error) {
	var rep ImportReport
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return rep, nil
	}
	projectsRoot := filepath.Join(cleanDir, "projects")
	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return rep, nil
		}
		return rep, fmt.Errorf("projects: read legacy projects dir %s: %w", projectsRoot, err)
	}

	nowStr := s.now().Format(time.RFC3339Nano)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		statePath := filepath.Join(projectsRoot, entry.Name(), "State.json")
		info, statErr := os.Stat(statePath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			rep.Skipped++
			continue
		}
		if info.IsDir() {
			rep.Skipped++
			continue
		}
		rawBytes, readErr := os.ReadFile(statePath)
		if readErr != nil {
			rep.Skipped++
			continue
		}
		var legacy struct {
			ProjectID   string `json:"project_id"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if unmarshalErr := json.Unmarshal(rawBytes, &legacy); unmarshalErr != nil {
			rep.Skipped++
			continue
		}
		id := strings.TrimSpace(legacy.ProjectID)
		if !isSafeLegacyID(id) {
			rep.Skipped++
			continue
		}
		name := strings.TrimSpace(legacy.Name)
		if name == "" {
			name = id
		}
		if len(name) > maxProjectNameLen {
			name = name[:maxProjectNameLen]
		}
		desc := strings.TrimSpace(legacy.Description)
		if len(desc) > maxProjectDescriptionLen {
			desc = desc[:maxProjectDescriptionLen]
		}

		res, execErr := s.store.WriterDB().ExecContext(
			ctx,
			`INSERT INTO projects (id, name, description, source, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO NOTHING`,
			id,
			name,
			desc,
			SourceLegacy,
			nowStr,
			nowStr,
		)
		if execErr != nil {
			return rep, fmt.Errorf("projects: import legacy project %s: %w", id, execErr)
		}
		affected, _ := res.RowsAffected()
		if affected > 0 {
			rep.Imported++
		} else {
			rep.Existing++
		}
	}

	if rep.Imported > 0 {
		_, _ = s.audit.Append(ctx, audit.EntryInput{
			Actor:   "system",
			Action:  "project.import_legacy",
			Status:  "ok",
			Summary: fmt.Sprintf("Read-only imported %d legacy project(s) (skipped=%d)", rep.Imported, rep.Skipped),
		})
	}
	return rep, nil
}

// List returns all registered projects ordered deterministically by creation timestamp and ID.
func (s *Service) List(ctx context.Context) ([]Project, error) {
	rows, err := s.store.ReaderDB().QueryContext(
		ctx,
		`SELECT id, name, description, source, created_at, updated_at
		 FROM projects
		 ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("projects: list: %w", err)
	}
	defer rows.Close()

	out := make([]Project, 0)
	for rows.Next() {
		var p Project
		if scanErr := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Source, &p.CreatedAt, &p.UpdatedAt); scanErr != nil {
			return nil, fmt.Errorf("projects: scan row: %w", scanErr)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Get retrieves a single project by ID or returns ErrProjectNotFound.
func (s *Service) Get(ctx context.Context, id string) (Project, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return Project{}, ErrProjectNotFound
	}
	var p Project
	err := s.store.ReaderDB().QueryRowContext(
		ctx,
		`SELECT id, name, description, source, created_at, updated_at FROM projects WHERE id = ?`,
		cleanID,
	).Scan(&p.ID, &p.Name, &p.Description, &p.Source, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, ErrProjectNotFound
		}
		return Project{}, fmt.Errorf("projects: get %s: %w", cleanID, err)
	}
	return p, nil
}

// Create validates and inserts a new native project and appends a hash-chained audit entry.
func (s *Service) Create(ctx context.Context, actor string, in CreateInput) (Project, error) {
	id := strings.TrimSpace(in.ID)
	if !ProjectIDPattern.MatchString(id) {
		return Project{}, ErrInvalidProjectID
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > maxProjectNameLen {
		return Project{}, ErrInvalidProjectName
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > maxProjectDescriptionLen {
		return Project{}, ErrInvalidProjectDescription
	}

	nowStr := s.now().Format(time.RFC3339Nano)
	res, err := s.store.WriterDB().ExecContext(
		ctx,
		`INSERT INTO projects (id, name, description, source, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO NOTHING`,
		id,
		name,
		desc,
		SourceNative,
		nowStr,
		nowStr,
	)
	if err != nil {
		return Project{}, fmt.Errorf("projects: create %s: %w", id, err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Project{}, ErrProjectExists
	}

	if _, audErr := s.audit.Append(ctx, audit.EntryInput{
		Actor:   normalizeActor(actor),
		Action:  "project.create",
		Target:  id,
		Status:  "ok",
		Summary: fmt.Sprintf("Created project %s (%s)", id, name),
	}); audErr != nil {
		return Project{}, fmt.Errorf("projects: append audit entry: %w", audErr)
	}

	return Project{
		ID:          id,
		Name:        name,
		Description: desc,
		Source:      SourceNative,
		CreatedAt:   nowStr,
		UpdatedAt:   nowStr,
	}, nil
}

// Update modifies name and/or description on an existing project and appends a hash-chained audit entry.
func (s *Service) Update(ctx context.Context, actor, id string, in UpdateInput) (Project, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return Project{}, ErrProjectNotFound
	}
	if in.Name == nil && in.Description == nil {
		return Project{}, ErrInvalidProjectDescription
	}

	current, err := s.Get(ctx, cleanID)
	if err != nil {
		return Project{}, err
	}

	nextName := current.Name
	if in.Name != nil {
		nextName = strings.TrimSpace(*in.Name)
		if nextName == "" || len(nextName) > maxProjectNameLen {
			return Project{}, ErrInvalidProjectName
		}
	}
	nextDesc := current.Description
	if in.Description != nil {
		nextDesc = strings.TrimSpace(*in.Description)
		if len(nextDesc) > maxProjectDescriptionLen {
			return Project{}, ErrInvalidProjectDescription
		}
	}

	nowStr := s.now().Format(time.RFC3339Nano)
	res, err := s.store.WriterDB().ExecContext(
		ctx,
		`UPDATE projects SET name = ?, description = ?, updated_at = ? WHERE id = ?`,
		nextName,
		nextDesc,
		nowStr,
		cleanID,
	)
	if err != nil {
		return Project{}, fmt.Errorf("projects: update %s: %w", cleanID, err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return Project{}, ErrProjectNotFound
	}

	if _, audErr := s.audit.Append(ctx, audit.EntryInput{
		Actor:   normalizeActor(actor),
		Action:  "project.update",
		Target:  cleanID,
		Status:  "ok",
		Summary: fmt.Sprintf("Updated project %s metadata (name=%s)", cleanID, nextName),
	}); audErr != nil {
		return Project{}, fmt.Errorf("projects: append audit entry: %w", audErr)
	}

	current.Name = nextName
	current.Description = nextDesc
	current.UpdatedAt = nowStr
	return current, nil
}

func isSafeLegacyID(id string) bool {
	if id == "" || len(id) > 64 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func normalizeActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" {
		return "system"
	}
	return trimmed
}
