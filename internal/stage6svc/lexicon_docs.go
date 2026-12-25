package stage6svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	allowedLexiconDocs = map[string]bool{
		"Architecture.md": true,
		"Memory.md":       true,
		"Milestones.md":   true,
		"AGENTS.md":       true,
	}
	bbEntryRe = regexp.MustCompile(`\[BB-(\d{3,})\]`)
)

// ensureSafeDir ensures baseDir and every relative segment exist as real 0700 directories,
// rejecting symlinks at every segment via os.Lstat.
func ensureSafeDir(baseDir string, relParts ...string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return "", ErrInvalidInput
	}
	cur := filepath.Clean(baseDir)
	if info, err := os.Lstat(cur); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("%w: unsafe directory path", ErrInvalidInput)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(cur, 0o700); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	for _, part := range relParts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return "", ErrInvalidInput
		}
		cur = filepath.Join(cur, part)
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return "", fmt.Errorf("%w: symlink rejected", ErrInvalidInput)
			}
		} else if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(cur, 0o700); err != nil {
				return "", err
			}
		} else {
			return "", err
		}
	}
	return cur, nil
}

func checkSafeFileNoSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: symlink or non-regular file rejected", ErrInvalidInput)
	}
	return nil
}

func readFileCapped(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > maxBytes {
		return nil, ErrInvalidInput
	}
	return buf, nil
}

// GetLexiconDocs returns metadata and contents for all 4 lexicon docs of a project.
func (s *Service) GetLexiconDocs(ctx context.Context, projectID string) ([]LexiconDocView, error) {
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return nil, err
	}
	names := []string{"Architecture.md", "Memory.md", "Milestones.md", "AGENTS.md"}
	out := make([]LexiconDocView, 0, len(names))
	for _, name := range names {
		doc, err := s.GetLexiconDoc(ctx, pid, name)
		if err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, nil
}

// GetLexiconDoc reads one symlink-jailed lexicon doc from <DataDir>/projects/<project_id>/<name>.
func (s *Service) GetLexiconDoc(ctx context.Context, projectID, name string) (LexiconDocView, error) {
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return LexiconDocView{}, err
	}
	if !allowedLexiconDocs[name] {
		return LexiconDocView{}, ErrInvalidInput
	}
	if s.dataDir == "" {
		return LexiconDocView{ProjectID: pid, Name: name}, nil
	}
	dir, err := ensureSafeDir(s.dataDir, "projects", pid)
	if err != nil {
		return LexiconDocView{}, err
	}
	docPath := filepath.Join(dir, name)
	if err := checkSafeFileNoSymlink(docPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LexiconDocView{ProjectID: pid, Name: name}, nil
		}
		return LexiconDocView{}, err
	}
	raw, err := readFileCapped(docPath, MaxDocBytes)
	if err != nil {
		return LexiconDocView{}, err
	}
	return LexiconDocView{ProjectID: pid, Name: name, Content: string(raw), SizeBytes: len(raw), Exists: true}, nil
}

// UpdateLexiconDoc applies overwrite, append (auto-numbering [BB-XXX] on Memory.md),
// or literal replace_section edits with mandatory two-layer scrubbing and public Clean-Room Guard.
func (s *Service) UpdateLexiconDoc(ctx context.Context, actor, projectID, name string, in LexiconUpdateInput) (LexiconDocView, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return LexiconDocView{}, err
	}
	if !allowedLexiconDocs[name] {
		return LexiconDocView{}, ErrInvalidInput
	}
	if s.dataDir == "" {
		return LexiconDocView{}, ErrInvalidInput
	}
	if len(in.Content) > MaxDocBytes {
		return LexiconDocView{}, ErrInvalidInput
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	dir, err := ensureSafeDir(s.dataDir, "projects", pid)
	if err != nil {
		return LexiconDocView{}, err
	}
	docPath := filepath.Join(dir, name)
	existing := ""
	if err := checkSafeFileNoSymlink(docPath); err == nil {
		raw, rerr := readFileCapped(docPath, MaxDocBytes)
		if rerr != nil {
			return LexiconDocView{}, rerr
		}
		existing = string(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return LexiconDocView{}, err
	}
	scrubbedInput := s.scrubSecrets(ctx, pid, in.Content)
	var next string
	switch in.Mode {
	case "overwrite", "":
		next = scrubbedInput
	case "append":
		entry := scrubbedInput
		if name == "Memory.md" {
			nextNum := highestBBNumber(existing) + 1
			if !strings.Contains(entry, fmt.Sprintf("[BB-%03d]", nextNum)) && !bbEntryRe.MatchString(entry) {
				entry = fmt.Sprintf("- [BB-%03d] %s", nextNum, strings.TrimSpace(entry))
			}
		}
		if existing == "" {
			next = entry + "\n"
		} else {
			next = strings.TrimRight(existing, "\n") + "\n" + entry + "\n"
		}
	case "replace_section":
		if in.StartMarker == "" || in.EndMarker == "" {
			return LexiconDocView{}, ErrInvalidInput
		}
		sIdx := strings.Index(existing, in.StartMarker)
		if sIdx < 0 {
			return LexiconDocView{}, ErrNotFound
		}
		afterStart := sIdx + len(in.StartMarker)
		eRel := strings.Index(existing[afterStart:], in.EndMarker)
		if eRel < 0 {
			return LexiconDocView{}, ErrNotFound
		}
		next = existing[:afterStart] + scrubbedInput + existing[afterStart+eRel:]
	default:
		return LexiconDocView{}, ErrInvalidInput
	}
	if len(next) > MaxDocBytes {
		return LexiconDocView{}, fmt.Errorf("%w: resulting document exceeds %d bytes", ErrInvalidInput, MaxDocBytes)
	}
	vis, _, err := s.loadGovernanceState(ctx, pid)
	if err != nil {
		return LexiconDocView{}, err
	}
	if vis == "public" {
		if err := checkCleanRoomContent(next); err != nil {
			return LexiconDocView{}, err
		}
	}
	if err := atomicWriteFile(docPath, []byte(next), 0o600); err != nil {
		return LexiconDocView{}, err
	}
	s.appendAudit(ctx, act, "stage6.lexicon.update", pid+"/"+name, "ok", pid, "Updated lexicon doc "+name+" ("+defaultStr(in.Mode, "overwrite")+")", nil)
	return LexiconDocView{ProjectID: pid, Name: name, Content: next, SizeBytes: len(next), Exists: true}, nil
}

func highestBBNumber(text string) int {
	maxNum := 0
	for _, m := range bbEntryRe.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > maxNum {
			maxNum = n
		}
	}
	return maxNum
}
