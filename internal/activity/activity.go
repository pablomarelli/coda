package activity

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pablomarelli/coda/internal/config"
)

const (
	ActionCreated      = "created"
	ActionEdited       = "edited"
	ActionLaunched     = "launched"
	ActionTransitioned = "transitioned"
	ActionCleanedUp    = "cleaned_up"
	ActionDeleted      = "deleted"
)

type Event struct {
	Time    time.Time `json:"time"`
	Action  string    `json:"action"`
	Key     string    `json:"key"`
	Project string    `json:"project,omitempty"`
	Title   string    `json:"title,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}

type Log struct {
	path string
	mu   sync.Mutex
}

func DefaultPath() string {
	return filepath.Join(config.DataDir(), "activity.jsonl")
}

func NewLog(path string) *Log {
	if path == "" {
		path = DefaultPath()
	}
	return &Log{path: path}
}

func (l *Log) Path() string { return l.path }

func (l *Log) Append(ev Event) error {
	if l == nil {
		return nil
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

// ReadRecent returns up to limit events in reverse chronological order (newest first).
func (l *Log) ReadRecent(limit int) ([]Event, error) {
	if l == nil {
		return nil, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	f, err := os.Open(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var all []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil && ev.Action != "" {
			all = append(all, ev)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	// Reverse so newest is first.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

type DayStats struct {
	Launched int `json:"launched_today"`
	Done     int `json:"done_today"`
	Created  int `json:"created_today"`
	Total    int `json:"events_today"`
}

func TodayStats(events []Event, now time.Time) DayStats {
	y, m, d := now.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	var st DayStats
	for _, ev := range events {
		if ev.Time.Before(start) {
			continue
		}
		st.Total++
		switch ev.Action {
		case ActionLaunched:
			st.Launched++
		case ActionCreated:
			st.Created++
		case ActionCleanedUp:
			st.Done++
		case ActionTransitioned:
			if ev.Detail == "Done" || ev.Detail == "Closed" || ev.Detail == "Resolved" {
				st.Done++
			}
		}
	}
	return st
}
