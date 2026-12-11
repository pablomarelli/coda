package tracker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFlattenADF(t *testing.T) {
	adf := json.RawMessage(`{
		"type": "doc",
		"version": 1,
		"content": [
			{"type": "heading", "attrs": {"level": 2}, "content": [{"type": "text", "text": "Problem"}]},
			{"type": "paragraph", "content": [
				{"type": "text", "text": "Fix "},
				{"type": "text", "text": "pricing", "marks": [{"type": "code"}]},
				{"type": "text", "text": " "},
				{"type": "text", "text": "now", "marks": [{"type": "strong"}]}
			]},
			{"type": "bulletList", "content": [
				{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "First item"}]}]},
				{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Second item"}]}]}
			]},
			{"type": "codeBlock", "attrs": {"language": "go"}, "content": [{"type": "text", "text": "fmt.Println(1)"}]}
		]
	}`)

	got := FlattenADF(adf)
	for _, want := range []string{"## Problem", "Fix `pricing` **now**", "- First item", "- Second item", "```go\nfmt.Println(1)\n```"} {
		if !strings.Contains(got, want) {
			t.Errorf("FlattenADF missing %q in:\n%s", want, got)
		}
	}

	if plain := FlattenADF(json.RawMessage(`"simple text"`)); plain != "simple text" {
		t.Errorf("plain string got %q, want %q", plain, "simple text")
	}
	if empty := FlattenADF(json.RawMessage(`null`)); empty != "" {
		t.Errorf("null got %q, want empty", empty)
	}
}

func TestNormalizeAndPickTransition(t *testing.T) {
	inReview := []string{"Code Review", "In Review"}
	if got := NormalizeCategory("Code Review", "indeterminate", inReview); got != StatusInReview {
		t.Fatalf("got %s, want %s", got, StatusInReview)
	}
	if got := NormalizeCategory("In Progress", "indeterminate", inReview); got != StatusInProgress {
		t.Fatalf("got %s, want %s", got, StatusInProgress)
	}

	transitions := []Transition{
		{ID: "3", Name: "Cancelled", ToName: "Cancelled", Category: StatusDone},
		{ID: "8", Name: "Code Review", ToName: "Code Review", Category: StatusInReview},
		{ID: "21", Name: "In Progress", ToName: "In Progress", Category: StatusInProgress},
		{ID: "31", Name: "Done", ToName: "Done", Category: StatusDone},
	}

	chosen, ok := PickTransition(transitions, StatusDone, []string{"Completed"})
	if !ok || chosen.ID != "31" {
		t.Fatalf("expected Done (31) skipping Cancelled, got ok=%v tr=%+v", ok, chosen)
	}

	chosen, ok = PickTransition(transitions, StatusInReview, []string{"Code Review"})
	if !ok || chosen.ID != "8" {
		t.Fatalf("expected Code Review (8), got ok=%v tr=%+v", ok, chosen)
	}
}

func TestJiraTWGListAndTransition(t *testing.T) {
	var calls [][]string
	j := &JiraTWG{
		InReviewNames: []string{"Code Review"},
		Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			calls = append(calls, args)
			if len(args) >= 5 && args[3] == "workitem" && args[4] == "query" {
				return []byte(`{
					"data": {
						"issues": [{
							"key": "ENG-155",
							"summary": "Cache query results",
							"url": "https://example.atlassian.net/browse/ENG-155",
							"updated": "2026-12-07T14:14:30.606-0500",
							"project": {"key": "ENG", "name": "Engineering"},
							"status": {"name": "Code Review", "statusCategory": {"key": "indeterminate"}},
							"priority": {"name": "High"},
							"issuetype": {"name": "Task"},
							"subtasks": [{"key": "ENG-156", "fields": {"summary": "Sub", "status": {"name": "Done", "statusCategory": {"key": "done"}}}}]
						}]
					}
				}`), nil
			}
			if len(args) >= 5 && args[4] == "transition" {
				for _, a := range args {
					if a == "--transition-id" {
						return []byte(`{"data":{"ok":true}}`), nil
					}
				}
				return []byte(`{"data":{"transitions":[{"id":"21","name":"In Progress","toName":"In Progress","category":"In Progress"}]}}`), nil
			}
			return nil, nil
		},
	}

	issues, err := j.ListIssues(context.Background(), ListFilter{Query: "assignee = currentUser()", Limit: 10})
	if err != nil {
		t.Fatalf("ListIssues error: %v", err)
	}
	if len(issues) != 1 {
		t.Fatalf("expected 1 issue, got %d", len(issues))
	}
	if issues[0].StatusCategory != StatusInReview {
		t.Errorf("expected StatusInReview, got %s", issues[0].StatusCategory)
	}
	if len(issues[0].Subtasks) != 1 || issues[0].Subtasks[0].StatusCategory != StatusDone {
		t.Errorf("unexpected subtasks: %+v", issues[0].Subtasks)
	}
	if calls[0][0] != "--mode" || calls[0][1] != "user" {
		t.Errorf("expected --mode user prefix, got %v", calls[0])
	}

	toName, err := j.TransitionToCategory(context.Background(), "ENG-155", StatusInProgress, []string{"In Progress"})
	if err != nil || toName != "In Progress" {
		t.Fatalf("TransitionToCategory got (%q, %v)", toName, err)
	}
}
