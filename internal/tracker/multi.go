package tracker

import (
	"context"
	"fmt"
	"sync"
)

// MultiTracker combines a remote tracker (Jira/Linear) with a LocalStore behind
// the same Tracker interface, routing per-issue operations by key ownership.
type MultiTracker struct {
	Remote Tracker
	Local  *LocalStore
}

func NewMultiTracker(remote Tracker, local *LocalStore) *MultiTracker {
	return &MultiTracker{Remote: remote, Local: local}
}

func (m *MultiTracker) Name() string {
	if m.Remote != nil {
		return m.Remote.Name()
	}
	return "local"
}

func (m *MultiTracker) ListIssues(ctx context.Context, filter ListFilter) ([]Issue, error) {
	var (
		wg                        sync.WaitGroup
		remoteIssues, localIssues []Issue
		remoteErr, localErr       error
	)

	if m.Remote != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			remoteIssues, remoteErr = m.Remote.ListIssues(ctx, filter)
		}()
	}
	if m.Local != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localIssues, localErr = m.Local.ListIssues(ctx, filter)
		}()
	}
	wg.Wait()

	merged := make([]Issue, 0, len(localIssues)+len(remoteIssues))
	merged = append(merged, localIssues...)
	merged = append(merged, remoteIssues...)

	if remoteErr != nil {
		return merged, remoteErr
	}
	return merged, localErr
}

func (m *MultiTracker) target(key string) Tracker {
	if m.Local != nil && m.Local.Owns(key) {
		return m.Local
	}
	return m.Remote
}

func (m *MultiTracker) GetIssue(ctx context.Context, key string) (Issue, error) {
	t := m.target(key)
	if t == nil {
		return Issue{}, fmt.Errorf("no remote tracker configured for %s", key)
	}
	return t.GetIssue(ctx, key)
}

func (m *MultiTracker) ListTransitions(ctx context.Context, key string) ([]Transition, error) {
	t := m.target(key)
	if t == nil {
		return nil, fmt.Errorf("no remote tracker configured for %s", key)
	}
	return t.ListTransitions(ctx, key)
}

func (m *MultiTracker) TransitionIssue(ctx context.Context, key, transitionID string) error {
	t := m.target(key)
	if t == nil {
		return fmt.Errorf("no remote tracker configured for %s", key)
	}
	return t.TransitionIssue(ctx, key, transitionID)
}

func (m *MultiTracker) TransitionToCategory(ctx context.Context, key string, target StatusCategory, preferredNames []string) (string, error) {
	t := m.target(key)
	if t == nil {
		return "", fmt.Errorf("no remote tracker configured for %s", key)
	}
	return t.TransitionToCategory(ctx, key, target, preferredNames)
}
