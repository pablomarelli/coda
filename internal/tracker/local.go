package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const LocalKeyPrefix = "LOCAL-"

type localFile struct {
	NextID int          `json:"next_id"`
	Issues []localIssue `json:"issues"`
}

type localIssue struct {
	Key            string         `json:"key"`
	Title          string         `json:"title"`
	Description    string         `json:"description,omitempty"`
	Status         string         `json:"status"`
	StatusCategory StatusCategory `json:"status_category"`
	ProjectKey     string         `json:"project_key"`
	Repo           string         `json:"repo,omitempty"`
	Labels         []string       `json:"labels,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// LocalStore persists user-created local tickets in a single JSON file and
// implements Tracker so local tickets work identically to Jira/Linear tickets.
type LocalStore struct {
	path string
	mu   sync.Mutex
}

func NewLocalStore(path string) *LocalStore {
	return &LocalStore{path: path}
}

func (s *LocalStore) Name() string { return "local" }

func (s *LocalStore) Path() string { return s.path }

func (s *LocalStore) Owns(key string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(key)), LocalKeyPrefix)
}

func (s *LocalStore) loadLocked() (localFile, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return localFile{NextID: 1}, nil
	}
	if err != nil {
		return localFile{}, err
	}
	var lf localFile
	if err := json.Unmarshal(data, &lf); err != nil {
		return localFile{}, fmt.Errorf("parse local issues %s: %w", s.path, err)
	}
	if lf.NextID <= 0 {
		lf.NextID = len(lf.Issues) + 1
	}
	return lf, nil
}

func (s *LocalStore) saveLocked(lf localFile) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (li localIssue) toIssue() Issue {
	proj := li.ProjectKey
	if proj == "" {
		proj = "LOCAL"
	}
	return Issue{
		Key:            li.Key,
		Title:          li.Title,
		Description:    li.Description,
		Status:         li.Status,
		StatusCategory: li.StatusCategory,
		Type:           "Local",
		ProjectKey:     proj,
		ProjectName:    proj,
		Labels:         li.Labels,
		UpdatedAt:      li.UpdatedAt,
	}
}

func (s *LocalStore) CreateIssue(title, description, projectKey string) (Issue, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Issue{}, errors.New("title cannot be empty")
	}
	projectKey = strings.ToUpper(strings.TrimSpace(projectKey))
	if projectKey == "" {
		projectKey = "LOCAL"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return Issue{}, err
	}
	key := fmt.Sprintf("%s%d", LocalKeyPrefix, lf.NextID)
	lf.NextID++

	li := localIssue{
		Key:            key,
		Title:          title,
		Description:    strings.TrimSpace(description),
		Status:         "To Do",
		StatusCategory: StatusTodo,
		ProjectKey:     projectKey,
		UpdatedAt:      time.Now(),
	}
	lf.Issues = append(lf.Issues, li)
	if err := s.saveLocked(lf); err != nil {
		return Issue{}, err
	}
	return li.toIssue(), nil
}

func (s *LocalStore) UpdateIssue(key, title, description string) (Issue, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Issue{}, errors.New("title cannot be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return Issue{}, err
	}
	for i := range lf.Issues {
		if strings.EqualFold(lf.Issues[i].Key, key) {
			lf.Issues[i].Title = title
			lf.Issues[i].Description = strings.TrimSpace(description)
			lf.Issues[i].UpdatedAt = time.Now()
			if err := s.saveLocked(lf); err != nil {
				return Issue{}, err
			}
			return lf.Issues[i].toIssue(), nil
		}
	}
	return Issue{}, fmt.Errorf("local issue %s not found", key)
}

func (s *LocalStore) SetProject(key, projectKey string) (Issue, error) {
	projectKey = strings.ToUpper(strings.TrimSpace(projectKey))
	if projectKey == "" {
		projectKey = "LOCAL"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return Issue{}, err
	}
	for i := range lf.Issues {
		if strings.EqualFold(lf.Issues[i].Key, key) {
			lf.Issues[i].ProjectKey = projectKey
			if projectKey != "LOCAL" {
				lf.Issues[i].Repo = ""
			}
			lf.Issues[i].UpdatedAt = time.Now()
			if err := s.saveLocked(lf); err != nil {
				return Issue{}, err
			}
			return lf.Issues[i].toIssue(), nil
		}
	}
	return Issue{}, fmt.Errorf("local issue %s not found", key)
}

func (s *LocalStore) SetRepo(key, repo string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return err
	}
	for i := range lf.Issues {
		if strings.EqualFold(lf.Issues[i].Key, key) {
			lf.Issues[i].Repo = strings.TrimSpace(repo)
			lf.Issues[i].UpdatedAt = time.Now()
			return s.saveLocked(lf)
		}
	}
	return fmt.Errorf("local issue %s not found", key)
}

func (s *LocalStore) RepoFor(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return ""
	}
	for _, li := range lf.Issues {
		if strings.EqualFold(li.Key, key) {
			return li.Repo
		}
	}
	return ""
}

func (s *LocalStore) Repos() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return nil
	}
	var repos []string
	for _, li := range lf.Issues {
		if li.Repo != "" {
			repos = append(repos, li.Repo)
		}
	}
	return repos
}

func (s *LocalStore) DeleteIssue(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return err
	}
	for i := range lf.Issues {
		if strings.EqualFold(lf.Issues[i].Key, key) {
			lf.Issues = append(lf.Issues[:i], lf.Issues[i+1:]...)
			return s.saveLocked(lf)
		}
	}
	return fmt.Errorf("local issue %s not found", key)
}

func (s *LocalStore) ListIssues(_ context.Context, filter ListFilter) ([]Issue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	issues := make([]Issue, 0, len(lf.Issues))
	for _, li := range lf.Issues {
		if !filter.IncludeDone && li.StatusCategory == StatusDone {
			continue
		}
		issues = append(issues, li.toIssue())
	}
	sort.Slice(issues, func(i, j int) bool {
		return issues[i].UpdatedAt.After(issues[j].UpdatedAt)
	})
	return issues, nil
}

func (s *LocalStore) GetIssue(_ context.Context, key string) (Issue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return Issue{}, err
	}
	for _, li := range lf.Issues {
		if strings.EqualFold(li.Key, key) {
			return li.toIssue(), nil
		}
	}
	return Issue{}, fmt.Errorf("local issue %s not found", key)
}

var localTransitions = []Transition{
	{ID: string(StatusTodo), Name: "To Do", ToName: "To Do", Category: StatusTodo},
	{ID: string(StatusInProgress), Name: "In Progress", ToName: "In Progress", Category: StatusInProgress},
	{ID: string(StatusInReview), Name: "In Review", ToName: "In Review", Category: StatusInReview},
	{ID: string(StatusDone), Name: "Done", ToName: "Done", Category: StatusDone},
}

func (s *LocalStore) ListTransitions(_ context.Context, key string) ([]Transition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	var cur StatusCategory
	found := false
	for _, li := range lf.Issues {
		if strings.EqualFold(li.Key, key) {
			cur = li.StatusCategory
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("local issue %s not found", key)
	}
	out := make([]Transition, 0, len(localTransitions))
	for _, tr := range localTransitions {
		if tr.Category != cur {
			out = append(out, tr)
		}
	}
	return out, nil
}

func (s *LocalStore) TransitionIssue(_ context.Context, key, transitionID string) error {
	var target *Transition
	for i := range localTransitions {
		tr := &localTransitions[i]
		if strings.EqualFold(tr.ID, transitionID) || strings.EqualFold(tr.ToName, transitionID) {
			target = tr
			break
		}
	}
	if target == nil {
		return fmt.Errorf("unknown local transition %q", transitionID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := s.loadLocked()
	if err != nil {
		return err
	}
	for i := range lf.Issues {
		if strings.EqualFold(lf.Issues[i].Key, key) {
			lf.Issues[i].Status = target.ToName
			lf.Issues[i].StatusCategory = target.Category
			lf.Issues[i].UpdatedAt = time.Now()
			return s.saveLocked(lf)
		}
	}
	return fmt.Errorf("local issue %s not found", key)
}

func (s *LocalStore) TransitionToCategory(ctx context.Context, key string, target StatusCategory, _ []string) (string, error) {
	for _, tr := range localTransitions {
		if tr.Category == target {
			if err := s.TransitionIssue(ctx, key, tr.ID); err != nil {
				return "", err
			}
			return tr.ToName, nil
		}
	}
	return "", fmt.Errorf("no local transition for category %s", target)
}

// ParseNewIssueInput splits an optional leading uppercase project prefix such
// as "ENG: fix cache" into (projectKey, title). Regular titles like
// "Spike: pricing" keep defaultProject unchanged.
func ParseNewIssueInput(raw, defaultProject string) (projectKey, title string) {
	raw = strings.TrimSpace(raw)
	def := strings.ToUpper(strings.TrimSpace(defaultProject))
	if def == "" || def == "ALL" {
		def = "LOCAL"
	}
	if idx := strings.IndexByte(raw, ':'); idx >= 2 && idx <= 10 {
		prefix := raw[:idx]
		rest := strings.TrimSpace(raw[idx+1:])
		if rest != "" && isProjectTag(prefix) {
			return prefix, rest
		}
	}
	return def, raw
}

func isProjectTag(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 && (c < 'A' || c > 'Z') {
			return false
		}
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
