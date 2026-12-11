package tracker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLinearTrackerListGetTransition(t *testing.T) {
	var movedStateID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "lin_api_test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "AssignedIssues"):
			_, _ = w.Write([]byte(`{"data":{"viewer":{"assignedIssues":{"nodes":[
				{"id":"uuid-1","identifier":"ENG-42","title":"Add cache","description":"Details","url":"https://linear.app/t/issue/ENG-42","priorityLabel":"High","updatedAt":"2026-12-10T10:00:00Z","state":{"id":"st-rev","name":"In Review","type":"started"},"team":{"key":"ENG","name":"Engineering"},"labels":{"nodes":[{"name":"backend"}]},"children":{"nodes":[{"identifier":"ENG-43","title":"Tests","state":{"name":"Todo","type":"unstarted"}}]}}
			]}}}}`))
		case strings.Contains(req.Query, "GetIssue"):
			_, _ = w.Write([]byte(`{"data":{"issue":{"id":"uuid-1","identifier":"ENG-42","title":"Add cache","description":"Full body","url":"https://linear.app/t/issue/ENG-42","state":{"id":"st-rev","name":"In Review","type":"started"},"team":{"key":"ENG","name":"Engineering"},"comments":{"nodes":[{"body":"LGTM","createdAt":"2026-12-10T11:00:00Z","user":{"name":"Ana"}}]}}}}`))
		case strings.Contains(req.Query, "IssueStates"):
			_, _ = w.Write([]byte(`{"data":{"issue":{"id":"uuid-1","state":{"id":"st-rev"},"team":{"states":{"nodes":[
				{"id":"st-todo","name":"Todo","type":"unstarted"},
				{"id":"st-ip","name":"In Progress","type":"started"},
				{"id":"st-rev","name":"In Review","type":"started"},
				{"id":"st-done","name":"Done","type":"completed"}
			]}}}}}`))
		case strings.Contains(req.Query, "MoveIssue"):
			movedStateID, _ = req.Variables["stateId"].(string)
			_, _ = w.Write([]byte(`{"data":{"issueUpdate":{"success":true}}}`))
		default:
			http.Error(w, "unknown query", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	lt := NewLinear("lin_api_test", "ENG", []string{"In Review"})
	lt.Endpoint = srv.URL

	ctx := context.Background()
	issues, err := lt.ListIssues(ctx, ListFilter{Limit: 20})
	if err != nil || len(issues) != 1 {
		t.Fatalf("ListIssues = (%+v, %v)", issues, err)
	}
	if issues[0].Key != "ENG-42" || issues[0].StatusCategory != StatusInReview || len(issues[0].Subtasks) != 1 {
		t.Fatalf("unexpected issue: %+v", issues[0])
	}

	full, err := lt.GetIssue(ctx, "ENG-42")
	if err != nil || full.Description != "Full body" || len(full.Comments) != 1 || full.Comments[0].Author != "Ana" {
		t.Fatalf("GetIssue = (%+v, %v)", full, err)
	}

	toName, err := lt.TransitionToCategory(ctx, "ENG-42", StatusDone, []string{"Done"})
	if err != nil || toName != "Done" || movedStateID != "st-done" {
		t.Fatalf("TransitionToCategory = (%q, %v), stateID=%q", toName, err, movedStateID)
	}
}
