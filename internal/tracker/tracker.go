package tracker

import (
	"context"
	"strings"
	"time"
)

type StatusCategory string

const (
	StatusTodo       StatusCategory = "todo"
	StatusInProgress StatusCategory = "in_progress"
	StatusInReview   StatusCategory = "in_review"
	StatusDone       StatusCategory = "done"
)

type Issue struct {
	Key            string         `json:"key"`
	Title          string         `json:"title"`
	Description    string         `json:"description,omitempty"`
	Status         string         `json:"status"`
	StatusCategory StatusCategory `json:"status_category"`
	Priority       string         `json:"priority,omitempty"`
	Type           string         `json:"type,omitempty"`
	ProjectKey     string         `json:"project_key"`
	ProjectName    string         `json:"project_name,omitempty"`
	ParentKey      string         `json:"parent_key,omitempty"`
	ParentTitle    string         `json:"parent_title,omitempty"`
	Subtasks       []Subtask      `json:"subtasks,omitempty"`
	Comments       []Comment      `json:"comments,omitempty"`
	Labels         []string       `json:"labels,omitempty"`
	URL            string         `json:"url,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at,omitempty"`
}

type Subtask struct {
	Key            string         `json:"key"`
	Title          string         `json:"title"`
	Status         string         `json:"status"`
	StatusCategory StatusCategory `json:"status_category"`
}

type Comment struct {
	Author  string `json:"author"`
	Created string `json:"created,omitempty"`
	Body    string `json:"body"`
}

type Transition struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	ToName   string         `json:"to_name"`
	Category StatusCategory `json:"category"`
}

type ListFilter struct {
	Query       string
	IncludeDone bool
	DoneQuery   string
	Limit       int
}

// Tracker abstracts issue-tracker operations so Jira (twg or REST) and Linear
// share the exact same TUI and workflow code.
type Tracker interface {
	Name() string
	ListIssues(ctx context.Context, filter ListFilter) ([]Issue, error)
	GetIssue(ctx context.Context, key string) (Issue, error)
	ListTransitions(ctx context.Context, key string) ([]Transition, error)
	TransitionIssue(ctx context.Context, key string, transitionID string) error
	TransitionToCategory(ctx context.Context, key string, target StatusCategory, preferredNames []string) (string, error)
}

func NormalizeCategory(statusName, rawCategory string, inReviewNames []string) StatusCategory {
	for _, candidate := range inReviewNames {
		if strings.EqualFold(strings.TrimSpace(statusName), strings.TrimSpace(candidate)) {
			return StatusInReview
		}
	}
	switch strings.ToLower(strings.TrimSpace(rawCategory)) {
	case "done":
		return StatusDone
	case "indeterminate", "in progress", "started":
		return StatusInProgress
	case "in_review", "in review":
		return StatusInReview
	default:
		return StatusTodo
	}
}

func PickTransition(transitions []Transition, target StatusCategory, preferredNames []string) (Transition, bool) {
	for _, pref := range preferredNames {
		p := strings.TrimSpace(pref)
		for _, tr := range transitions {
			if strings.EqualFold(tr.ToName, p) || strings.EqualFold(tr.Name, p) {
				return tr, true
			}
		}
	}
	for _, tr := range transitions {
		if tr.Category != target {
			continue
		}
		if target == StatusDone && isCancelledName(tr.ToName) {
			continue
		}
		return tr, true
	}
	return Transition{}, false
}

func isCancelledName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "cancel") ||
		strings.Contains(lower, "won't") ||
		strings.Contains(lower, "wont") ||
		strings.Contains(lower, "reject") ||
		strings.Contains(lower, "duplicate")
}
