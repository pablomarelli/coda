package activity

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLogAppendReadAndStats(t *testing.T) {
	log := NewLog(filepath.Join(t.TempDir(), "activity.jsonl"))
	now := time.Now()
	yesterday := now.Add(-25 * time.Hour)

	_ = log.Append(Event{Time: yesterday, Action: ActionLaunched, Key: "ENG-1", Title: "Old"})
	_ = log.Append(Event{Time: now.Add(-2 * time.Minute), Action: ActionCreated, Key: "LOCAL-1", Project: "ENG", Title: "New"})
	_ = log.Append(Event{Time: now.Add(-1 * time.Minute), Action: ActionLaunched, Key: "LOCAL-1", Project: "ENG", Title: "New"})
	_ = log.Append(Event{Time: now, Action: ActionCleanedUp, Key: "LOCAL-1", Project: "ENG", Title: "New"})

	events, err := log.ReadRecent(10)
	if err != nil || len(events) != 4 {
		t.Fatalf("ReadRecent = (%d, %v)", len(events), err)
	}
	if events[0].Action != ActionCleanedUp || events[3].Key != "ENG-1" {
		t.Fatalf("unexpected order: %+v", events)
	}

	st := TodayStats(events, now)
	if st.Launched != 1 || st.Created != 1 || st.Done != 1 || st.Total != 3 {
		t.Fatalf("unexpected TodayStats: %+v", st)
	}
}
