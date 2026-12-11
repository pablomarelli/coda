package tui

import (
	"fmt"
	"strings"
)

func (m *Model) renderIssueDetailView(bodyHeight int) string {
	width := max(m.width, 60)
	iss := m.detailIssue

	titleLine := " " + styleKeySelected.Render(iss.Key) + "  " + styleTitleSel.Render(truncate(iss.Title, width-len(iss.Key)-16))
	header1 := joinHorizontalSpread(titleLine, styleHint.Render("esc back")+" ", width)

	hints := []string{"↑↓ scroll", "enter launch/focus", "R repo", "S split", "b bg", "t status"}
	if m.local != nil && m.local.Owns(iss.Key) {
		hints = append(hints, "e edit", "p project", "d delete")
	} else if iss.URL != "" {
		hints = append(hints, "o open")
	}
	if _, ok := m.prs[iss.Key]; ok {
		hints = append(hints, "O PR")
	}
	header2 := " " + styleHint.Render(truncate(strings.Join(hints, " · "), width-2))

	contentHeight := bodyHeight - 3
	if contentHeight < 1 {
		contentHeight = 1
	}

	var doc []string
	// Metadata lines
	meta := []string{
		fmt.Sprintf("%s %s", statusIcon(iss.StatusCategory), iss.Status),
	}
	if iss.ProjectName != "" && iss.ProjectName != iss.ProjectKey {
		meta = append(meta, fmt.Sprintf("%s (%s)", iss.ProjectKey, iss.ProjectName))
	} else if iss.ProjectKey != "" {
		meta = append(meta, iss.ProjectKey)
	}
	if iss.Type != "" && !strings.EqualFold(iss.Type, iss.ProjectKey) {
		meta = append(meta, iss.Type)
	}
	if iss.Priority != "" {
		meta = append(meta, "Priority: "+iss.Priority)
	}
	doc = append(doc, "  "+styleFooterMeta.Render(strings.Join(meta, " · ")))

	if iss.ParentKey != "" {
		doc = append(doc, "  "+styleMuted.Render("Parent: ")+styleTitle.Render(iss.ParentKey+" "+iss.ParentTitle))
	}
	if len(iss.Labels) > 0 {
		doc = append(doc, "  "+styleMuted.Render("Labels: ")+styleTitle.Render(strings.Join(iss.Labels, ", ")))
	}
	if iss.URL != "" {
		doc = append(doc, "  "+styleMuted.Render("URL: ")+stylePROpen.Render(iss.URL))
	}
	if m.local != nil && m.local.Owns(iss.Key) {
		if repo := m.local.RepoFor(iss.Key); repo != "" {
			doc = append(doc, "  "+styleMuted.Render("Repo: ")+styleTitle.Render(repo))
		}
	}
	if p, ok := m.paneForIssue(iss.Key); ok {
		doc = append(doc, "  "+styleMuted.Render("Rex pane: ")+formatPaneState(p)+"  "+styleFooterMeta.Render(fmt.Sprintf("%s · %s", p.SessionLabel, p.DisplayName())))
	}
	if wt, ok := m.worktrees[iss.Key]; ok {
		doc = append(doc, "  "+styleMuted.Render("Worktree: ")+styleTitle.Render(wt.Branch)+"  "+styleMuted.Render(wt.Path))
	}
	if pr, ok := m.prs[iss.Key]; ok {
		doc = append(doc, "  "+styleMuted.Render("PR: ")+stylePROpen.Render(fmt.Sprintf("#%d %s  %s", pr.Number, pr.State, pr.URL)))
	}

	doc = append(doc, "")
	doc = append(doc, "  "+styleGroupHeader.Render("Description"))
	wrapWidth := max(width-6, 30)
	switch {
	case m.detailLoading && strings.TrimSpace(iss.Description) == "":
		doc = append(doc, "  "+styleHint.Render("Loading full issue details..."))
	case strings.TrimSpace(iss.Description) == "":
		hint := "No description."
		if m.local != nil && m.local.Owns(iss.Key) {
			hint = "No description yet - press e to edit in $EDITOR."
		}
		doc = append(doc, "  "+styleMuted.Render(hint))
	default:
		for _, line := range wrapText(iss.Description, wrapWidth) {
			doc = append(doc, "  "+styleTitle.Render(line))
		}
	}

	if len(iss.Subtasks) > 0 {
		doc = append(doc, "", "  "+styleGroupHeader.Render(fmt.Sprintf("Subtasks (%d)", len(iss.Subtasks))))
		for _, st := range iss.Subtasks {
			doc = append(doc, fmt.Sprintf("  %s %s  %s  %s",
				statusIcon(st.StatusCategory),
				styleKey.Render(st.Key),
				styleTitle.Render(truncate(st.Title, max(wrapWidth-26, 16))),
				styleMuted.Render(st.Status),
			))
		}
	}

	if len(iss.Comments) > 0 {
		doc = append(doc, "", "  "+styleGroupHeader.Render(fmt.Sprintf("Recent Comments (%d)", len(iss.Comments))))
		start := 0
		if len(iss.Comments) > 5 {
			start = len(iss.Comments) - 5
		}
		for _, cm := range iss.Comments[start:] {
			hdr := cm.Author
			if cm.Created != "" {
				hdr += " · " + cm.Created
			}
			doc = append(doc, "  "+styleKeySelected.Render(hdr))
			for _, line := range wrapText(cm.Body, wrapWidth-2) {
				doc = append(doc, "    "+styleTitle.Render(line))
			}
			doc = append(doc, "")
		}
	}

	maxScroll := len(doc) - contentHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.detailScroll > maxScroll {
		m.detailScroll = maxScroll
	}
	if m.detailScroll < 0 {
		m.detailScroll = 0
	}

	end := min(len(doc), m.detailScroll+contentHeight)
	if len(doc) > contentHeight {
		scrollInfo := fmt.Sprintf("%d-%d/%d · esc back", m.detailScroll+1, end, len(doc))
		header1 = joinHorizontalSpread(titleLine, styleHint.Render(scrollInfo)+" ", width)
	}
	lines := []string{header1, header2, ""}
	lines = append(lines, doc[m.detailScroll:end]...)
	return padVertical(lines, bodyHeight)
}

func wrapText(s string, width int) []string {
	if width < 10 {
		width = 10
	}
	var out []string
	for _, rawLine := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(rawLine)
		cur := ""
		for _, w := range words {
			if cur == "" {
				cur = w
			} else if len(cur)+1+len(w) <= width {
				cur += " " + w
			} else {
				out = append(out, cur)
				cur = w
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	return out
}
