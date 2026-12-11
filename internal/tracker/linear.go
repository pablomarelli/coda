package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultLinearEndpoint = "https://api.linear.app/graphql"

// LinearTracker implements Tracker over Linear's GraphQL API with stdlib net/http.
type LinearTracker struct {
	APIKey        string
	Team          string
	InReviewNames []string
	Endpoint      string
	Client        *http.Client
}

func NewLinear(apiKey, team string, inReviewNames []string) *LinearTracker {
	return &LinearTracker{
		APIKey:        strings.TrimSpace(apiKey),
		Team:          strings.TrimSpace(team),
		InReviewNames: inReviewNames,
		Endpoint:      defaultLinearEndpoint,
		Client:        &http.Client{Timeout: 15 * time.Second},
	}
}

func (l *LinearTracker) Name() string { return "linear" }

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func (l *LinearTracker) do(ctx context.Context, query string, vars map[string]any, out any) error {
	if l.APIKey == "" {
		return errors.New("linear API key not set (set LINEAR_API_KEY or linear.api_key in config)")
	}
	endpoint := l.Endpoint
	if endpoint == "" {
		endpoint = defaultLinearEndpoint
	}
	client := l.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	body, err := json.Marshal(gqlRequest{Query: query, Variables: vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", l.APIKey)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("linear API %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}

	var env gqlResponse
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("parse linear response: %w", err)
	}
	if len(env.Errors) > 0 {
		return fmt.Errorf("linear graphql: %s", env.Errors[0].Message)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decode linear data: %w", err)
		}
	}
	return nil
}

type linearState struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type linearIssueNode struct {
	ID            string      `json:"id"`
	Identifier    string      `json:"identifier"`
	Title         string      `json:"title"`
	Description   string      `json:"description"`
	URL           string      `json:"url"`
	PriorityLabel string      `json:"priorityLabel"`
	UpdatedAt     string      `json:"updatedAt"`
	State         linearState `json:"state"`
	Team          struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	} `json:"team"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	Parent *struct {
		Identifier string `json:"identifier"`
		Title      string `json:"title"`
	} `json:"parent"`
	Children struct {
		Nodes []struct {
			Identifier string      `json:"identifier"`
			Title      string      `json:"title"`
			State      linearState `json:"state"`
		} `json:"nodes"`
	} `json:"children"`
	Comments struct {
		Nodes []struct {
			Body      string `json:"body"`
			CreatedAt string `json:"createdAt"`
			User      *struct {
				Name string `json:"name"`
			} `json:"user"`
		} `json:"nodes"`
	} `json:"comments"`
}

func (l *LinearTracker) normalizeState(st linearState) StatusCategory {
	switch strings.ToLower(st.Type) {
	case "completed", "canceled", "cancelled":
		return StatusDone
	case "started":
		return NormalizeCategory(st.Name, "started", l.InReviewNames)
	default:
		return NormalizeCategory(st.Name, "todo", l.InReviewNames)
	}
}

func (l *LinearTracker) toIssue(n linearIssueNode) Issue {
	iss := Issue{
		Key:            n.Identifier,
		Title:          strings.TrimSpace(n.Title),
		Description:    strings.TrimSpace(n.Description),
		Status:         n.State.Name,
		StatusCategory: l.normalizeState(n.State),
		Priority:       n.PriorityLabel,
		Type:           "Issue",
		ProjectKey:     n.Team.Key,
		ProjectName:    n.Team.Name,
		URL:            n.URL,
	}
	if t, err := time.Parse(time.RFC3339, n.UpdatedAt); err == nil {
		iss.UpdatedAt = t
	}
	if n.Parent != nil {
		iss.ParentKey = n.Parent.Identifier
		iss.ParentTitle = n.Parent.Title
	}
	for _, lbl := range n.Labels.Nodes {
		if lbl.Name != "" {
			iss.Labels = append(iss.Labels, lbl.Name)
		}
	}
	for _, ch := range n.Children.Nodes {
		iss.Subtasks = append(iss.Subtasks, Subtask{
			Key:            ch.Identifier,
			Title:          ch.Title,
			Status:         ch.State.Name,
			StatusCategory: l.normalizeState(ch.State),
		})
	}
	for _, cm := range n.Comments.Nodes {
		author := "Linear"
		if cm.User != nil && cm.User.Name != "" {
			author = cm.User.Name
		}
		iss.Comments = append(iss.Comments, Comment{
			Author:  author,
			Created: cm.CreatedAt,
			Body:    strings.TrimSpace(cm.Body),
		})
	}
	return iss
}

func (l *LinearTracker) ListIssues(ctx context.Context, filter ListFilter) ([]Issue, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	issueFilter := map[string]any{}
	if !filter.IncludeDone {
		issueFilter["state"] = map[string]any{
			"type": map[string]any{"nin": []string{"completed", "canceled"}},
		}
	}
	if l.Team != "" {
		issueFilter["team"] = map[string]any{
			"key": map[string]any{"eqIgnoreCase": l.Team},
		}
	}

	const query = `query AssignedIssues($first: Int!, $filter: IssueFilter) {
  viewer {
    assignedIssues(first: $first, filter: $filter, orderBy: updatedAt) {
      nodes {
        id identifier title description url priorityLabel updatedAt
        state { id name type }
        team { key name }
        labels { nodes { name } }
        parent { identifier title }
        children { nodes { identifier title state { name type } } }
      }
    }
  }
}`
	var data struct {
		Viewer struct {
			AssignedIssues struct {
				Nodes []linearIssueNode `json:"nodes"`
			} `json:"assignedIssues"`
		} `json:"viewer"`
	}
	if err := l.do(ctx, query, map[string]any{"first": limit, "filter": issueFilter}, &data); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(data.Viewer.AssignedIssues.Nodes))
	for _, n := range data.Viewer.AssignedIssues.Nodes {
		out = append(out, l.toIssue(n))
	}
	return out, nil
}

func (l *LinearTracker) GetIssue(ctx context.Context, key string) (Issue, error) {
	const query = `query GetIssue($id: String!) {
  issue(id: $id) {
    id identifier title description url priorityLabel updatedAt
    state { id name type }
    team { key name }
    labels { nodes { name } }
    parent { identifier title }
    children { nodes { identifier title state { name type } } }
    comments(first: 10) { nodes { body createdAt user { name } } }
  }
}`
	var data struct {
		Issue *linearIssueNode `json:"issue"`
	}
	if err := l.do(ctx, query, map[string]any{"id": key}, &data); err != nil {
		return Issue{}, err
	}
	if data.Issue == nil {
		return Issue{}, fmt.Errorf("linear issue %s not found", key)
	}
	return l.toIssue(*data.Issue), nil
}

func (l *LinearTracker) ListTransitions(ctx context.Context, key string) ([]Transition, error) {
	const query = `query IssueStates($id: String!) {
  issue(id: $id) {
    id
    state { id }
    team {
      states {
        nodes { id name type }
      }
    }
  }
}`
	var data struct {
		Issue *struct {
			ID    string `json:"id"`
			State struct {
				ID string `json:"id"`
			} `json:"state"`
			Team struct {
				States struct {
					Nodes []linearState `json:"nodes"`
				} `json:"states"`
			} `json:"team"`
		} `json:"issue"`
	}
	if err := l.do(ctx, query, map[string]any{"id": key}, &data); err != nil {
		return nil, err
	}
	if data.Issue == nil {
		return nil, fmt.Errorf("linear issue %s not found", key)
	}
	var out []Transition
	for _, st := range data.Issue.Team.States.Nodes {
		if st.ID == data.Issue.State.ID {
			continue
		}
		out = append(out, Transition{
			ID:       st.ID,
			Name:     st.Name,
			ToName:   st.Name,
			Category: l.normalizeState(st),
		})
	}
	return out, nil
}

func (l *LinearTracker) TransitionIssue(ctx context.Context, key, transitionID string) error {
	const mutation = `mutation MoveIssue($id: String!, $stateId: String!) {
  issueUpdate(id: $id, input: { stateId: $stateId }) {
    success
  }
}`
	var data struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := l.do(ctx, mutation, map[string]any{"id": key, "stateId": transitionID}, &data); err != nil {
		return err
	}
	if !data.IssueUpdate.Success {
		return fmt.Errorf("linear issueUpdate for %s returned success=false", key)
	}
	return nil
}

func (l *LinearTracker) TransitionToCategory(ctx context.Context, key string, target StatusCategory, preferredNames []string) (string, error) {
	transitions, err := l.ListTransitions(ctx, key)
	if err != nil {
		return "", err
	}
	chosen, ok := PickTransition(transitions, target, preferredNames)
	if !ok {
		return "", fmt.Errorf("no linear state found for %s -> %s", key, target)
	}
	if err := l.TransitionIssue(ctx, key, chosen.ID); err != nil {
		return "", err
	}
	return chosen.ToName, nil
}
