package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

type JiraTWG struct {
	Binary        string
	InReviewNames []string
	Run           Runner
}

func NewJiraTWG(inReviewNames []string) *JiraTWG {
	return &JiraTWG{
		Binary:        "twg",
		InReviewNames: inReviewNames,
		Run:           defaultRunner,
	}
}

func (j *JiraTWG) Name() string { return "jira" }

func (j *JiraTWG) run(ctx context.Context, args ...string) ([]byte, error) {
	bin := j.Binary
	if bin == "" {
		bin = "twg"
	}
	runner := j.Run
	if runner == nil {
		runner = defaultRunner
	}
	fullArgs := append([]string{"--mode", "user"}, args...)
	return runner(ctx, bin, fullArgs...)
}

const jiraQueryFields = "summary,status,priority,project,issuetype,parent,subtasks,updated,labels"

func (j *JiraTWG) ListIssues(ctx context.Context, filter ListFilter) ([]Issue, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	issues, err := j.query(ctx, filter.Query, limit)
	if err != nil {
		return nil, err
	}
	if !filter.IncludeDone || strings.TrimSpace(filter.DoneQuery) == "" {
		return issues, nil
	}
	doneIssues, err := j.query(ctx, filter.DoneQuery, limit)
	if err != nil {
		return issues, err
	}
	seen := make(map[string]struct{}, len(issues))
	for _, iss := range issues {
		seen[iss.Key] = struct{}{}
	}
	for _, iss := range doneIssues {
		if _, ok := seen[iss.Key]; !ok {
			issues = append(issues, iss)
		}
	}
	return issues, nil
}

func (j *JiraTWG) query(ctx context.Context, jql string, limit int) ([]Issue, error) {
	raw, err := j.run(ctx,
		"jira", "workitem", "query",
		"--jql", jql,
		"--fields", jiraQueryFields,
		"--limit", strconv.Itoa(limit),
		"-o", "json",
	)
	if err != nil {
		return nil, err
	}
	var env twgQueryEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("parse twg query output: %w", err)
	}
	issues := make([]Issue, 0, len(env.Data.Issues))
	for _, rawIssue := range env.Data.Issues {
		issues = append(issues, rawIssue.toIssue(j.InReviewNames))
	}
	return issues, nil
}

func (j *JiraTWG) GetIssue(ctx context.Context, key string) (Issue, error) {
	raw, err := j.run(ctx, "jira", "workitem", "get", key, "--comments", "-o", "json")
	if err != nil {
		return Issue{}, err
	}
	var env twgGetEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Issue{}, fmt.Errorf("parse twg get output: %w", err)
	}
	if len(env.Data) == 0 {
		return Issue{}, fmt.Errorf("issue %s not found", key)
	}
	return env.Data[0].toIssue(j.InReviewNames), nil
}

func (j *JiraTWG) ListTransitions(ctx context.Context, key string) ([]Transition, error) {
	raw, err := j.run(ctx, "jira", "workitem", "transition", "--id", key, "-o", "json")
	if err != nil {
		return nil, err
	}
	var env twgTransitionsEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("parse twg transitions output: %w", err)
	}
	out := make([]Transition, 0, len(env.Data.Transitions))
	for _, tr := range env.Data.Transitions {
		toName := tr.ToName
		if toName == "" {
			toName = tr.Name
		}
		out = append(out, Transition{
			ID:       tr.ID,
			Name:     tr.Name,
			ToName:   toName,
			Category: NormalizeCategory(toName, tr.Category, j.InReviewNames),
		})
	}
	return out, nil
}

func (j *JiraTWG) TransitionIssue(ctx context.Context, key, transitionID string) error {
	_, err := j.run(ctx, "jira", "workitem", "transition", "--id", key, "--transition-id", transitionID, "-o", "json")
	return err
}

func (j *JiraTWG) TransitionToCategory(ctx context.Context, key string, target StatusCategory, preferredNames []string) (string, error) {
	transitions, err := j.ListTransitions(ctx, key)
	if err != nil {
		return "", err
	}
	chosen, ok := PickTransition(transitions, target, preferredNames)
	if !ok {
		return "", fmt.Errorf("no transition to %s available for %s", target, key)
	}
	if err := j.TransitionIssue(ctx, key, chosen.ID); err != nil {
		return "", err
	}
	return chosen.ToName, nil
}

type twgQueryEnvelope struct {
	Data struct {
		Issues []twgIssue `json:"issues"`
	} `json:"data"`
}

type twgGetEnvelope struct {
	Data []twgIssue `json:"data"`
}

type twgTransitionsEnvelope struct {
	Data struct {
		Transitions []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			ToName   string `json:"toName"`
			Category string `json:"category"`
		} `json:"transitions"`
	} `json:"data"`
}

type twgIssue struct {
	Key         string          `json:"key"`
	Summary     string          `json:"summary"`
	Description json.RawMessage `json:"description"`
	URL         string          `json:"url"`
	Updated     string          `json:"updated"`
	Labels      []string        `json:"labels"`
	Status      struct {
		Name           string `json:"name"`
		StatusCategory struct {
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"statusCategory"`
	} `json:"status"`
	Priority struct {
		Name string `json:"name"`
	} `json:"priority"`
	IssueType struct {
		Name string `json:"name"`
	} `json:"issuetype"`
	Project struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	} `json:"project"`
	Parent *struct {
		Key    string `json:"key"`
		Fields struct {
			Summary string `json:"summary"`
		} `json:"fields"`
	} `json:"parent"`
	Subtasks []struct {
		Key    string `json:"key"`
		Fields struct {
			Summary string `json:"summary"`
			Status  struct {
				Name           string `json:"name"`
				StatusCategory struct {
					Key  string `json:"key"`
					Name string `json:"name"`
				} `json:"statusCategory"`
			} `json:"status"`
		} `json:"fields"`
	} `json:"subtasks"`
	Comment *struct {
		Comments []struct {
			Author struct {
				DisplayName string `json:"displayName"`
			} `json:"author"`
			Created string          `json:"created"`
			Body    json.RawMessage `json:"body"`
		} `json:"comments"`
	} `json:"comment"`
}

func (ti twgIssue) toIssue(inReviewNames []string) Issue {
	cat := ti.Status.StatusCategory.Key
	if cat == "" {
		cat = ti.Status.StatusCategory.Name
	}
	iss := Issue{
		Key:            ti.Key,
		Title:          strings.TrimSpace(ti.Summary),
		Description:    FlattenADF(ti.Description),
		Status:         strings.TrimSpace(ti.Status.Name),
		StatusCategory: NormalizeCategory(ti.Status.Name, cat, inReviewNames),
		Priority:       strings.TrimSpace(ti.Priority.Name),
		Type:           strings.TrimSpace(ti.IssueType.Name),
		ProjectKey:     strings.TrimSpace(ti.Project.Key),
		ProjectName:    strings.TrimSpace(ti.Project.Name),
		Labels:         ti.Labels,
		URL:            strings.TrimSpace(ti.URL),
		UpdatedAt:      parseJiraTime(ti.Updated),
	}
	if iss.ProjectKey == "" {
		if idx := strings.IndexByte(iss.Key, '-'); idx > 0 {
			iss.ProjectKey = iss.Key[:idx]
		}
	}
	if ti.Parent != nil {
		iss.ParentKey = ti.Parent.Key
		iss.ParentTitle = strings.TrimSpace(ti.Parent.Fields.Summary)
	}
	for _, st := range ti.Subtasks {
		stCat := st.Fields.Status.StatusCategory.Key
		if stCat == "" {
			stCat = st.Fields.Status.StatusCategory.Name
		}
		iss.Subtasks = append(iss.Subtasks, Subtask{
			Key:            st.Key,
			Title:          strings.TrimSpace(st.Fields.Summary),
			Status:         strings.TrimSpace(st.Fields.Status.Name),
			StatusCategory: NormalizeCategory(st.Fields.Status.Name, stCat, inReviewNames),
		})
	}
	if ti.Comment != nil {
		for _, c := range ti.Comment.Comments {
			body := FlattenADF(c.Body)
			if body == "" {
				continue
			}
			iss.Comments = append(iss.Comments, Comment{
				Author:  c.Author.DisplayName,
				Created: c.Created,
				Body:    body,
			})
		}
	}
	return iss
}

func parseJiraTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05-0700",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

// FlattenADF converts Jira Cloud Atlassian Document Format JSON (or a plain JSON
// string) into readable Markdown for agent briefs.
func FlattenADF(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var plain string
	if err := json.Unmarshal(trimmed, &plain); err == nil {
		return strings.TrimSpace(plain)
	}
	var node adfNode
	if err := json.Unmarshal(trimmed, &node); err != nil {
		return ""
	}
	var b strings.Builder
	renderADF(&b, node, "", 0)
	return strings.TrimSpace(b.String())
}

type adfNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text"`
	Attrs   map[string]any `json:"attrs"`
	Marks   []adfMark      `json:"marks"`
	Content []adfNode      `json:"content"`
}

type adfMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs"`
}

func renderADF(b *strings.Builder, n adfNode, listPrefix string, orderIdx int) {
	switch n.Type {
	case "doc":
		for _, child := range n.Content {
			renderADF(b, child, "", 0)
		}
	case "heading":
		level := 2
		if v, ok := n.Attrs["level"].(float64); ok && v >= 1 && v <= 6 {
			level = int(v)
		}
		b.WriteString(strings.Repeat("#", level) + " ")
		for _, child := range n.Content {
			renderADF(b, child, "", 0)
		}
		b.WriteString("\n\n")
	case "paragraph":
		if listPrefix != "" {
			b.WriteString(listPrefix)
		}
		for _, child := range n.Content {
			renderADF(b, child, "", 0)
		}
		if listPrefix != "" {
			b.WriteString("\n")
		} else {
			b.WriteString("\n\n")
		}
	case "text":
		txt := n.Text
		for _, m := range n.Marks {
			switch m.Type {
			case "code":
				txt = "`" + txt + "`"
			case "strong":
				txt = "**" + txt + "**"
			case "em":
				txt = "_" + txt + "_"
			case "link":
				if href, ok := m.Attrs["href"].(string); ok && href != "" {
					txt = fmt.Sprintf("[%s](%s)", txt, href)
				}
			}
		}
		b.WriteString(txt)
	case "hardBreak":
		b.WriteString("\n")
	case "bulletList":
		for _, child := range n.Content {
			renderADF(b, child, "- ", 0)
		}
		b.WriteString("\n")
	case "orderedList":
		for i, child := range n.Content {
			renderADF(b, child, fmt.Sprintf("%d. ", i+1), i+1)
		}
		b.WriteString("\n")
	case "listItem":
		for i, child := range n.Content {
			pfx := listPrefix
			if i > 0 {
				pfx = "  "
			}
			renderADF(b, child, pfx, orderIdx)
		}
	case "codeBlock":
		lang, _ := n.Attrs["language"].(string)
		b.WriteString("```" + lang + "\n")
		for _, child := range n.Content {
			b.WriteString(child.Text)
		}
		b.WriteString("\n```\n\n")
	case "blockquote":
		var inner strings.Builder
		for _, child := range n.Content {
			renderADF(&inner, child, "", 0)
		}
		for _, line := range strings.Split(strings.TrimSpace(inner.String()), "\n") {
			b.WriteString("> " + line + "\n")
		}
		b.WriteString("\n")
	case "rule":
		b.WriteString("---\n\n")
	case "inlineCard":
		if url, ok := n.Attrs["url"].(string); ok && url != "" {
			b.WriteString(url)
		}
	case "mention":
		if txt, ok := n.Attrs["text"].(string); ok {
			b.WriteString(txt)
		}
	case "table":
		for _, row := range n.Content {
			renderADF(b, row, "", 0)
		}
		b.WriteString("\n")
	case "tableRow":
		cells := make([]string, 0, len(n.Content))
		for _, cell := range n.Content {
			var cb strings.Builder
			for _, child := range cell.Content {
				renderADF(&cb, child, "", 0)
			}
			cells = append(cells, strings.ReplaceAll(strings.TrimSpace(cb.String()), "\n", " "))
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	default:
		for _, child := range n.Content {
			renderADF(b, child, listPrefix, orderIdx)
		}
	}
}
