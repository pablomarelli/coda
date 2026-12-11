package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pablomarelli/coda/internal/config"
	"github.com/pablomarelli/coda/internal/workspace"
)

type repoCandidate struct {
	absPath string
	label   string
	projKey string
	score   int
}

func (m *Model) ensureDiscoveredRepos() {
	if len(m.discoveredRepos) == 0 {
		m.discoveredRepos = workspace.DiscoverRepos(m.cfg.ReposRoot())
	}
}

func (m *Model) repoCandidates() []repoCandidate {
	reposRoot := filepath.Clean(config.ExpandPath(m.cfg.ReposRoot()))
	home, _ := os.UserHomeDir()

	seen := map[string]struct{}{}
	var all []repoCandidate
	add := func(rawPath string) {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return
		}
		abs := filepath.Clean(config.ExpandPath(p))
		if _, ok := seen[abs]; ok {
			return
		}
		seen[abs] = struct{}{}

		label := displayRepoLabel(abs, reposRoot, home)
		projKey, _ := m.cfg.ProjectKeyForRepo(abs)
		all = append(all, repoCandidate{
			absPath: abs,
			label:   label,
			projKey: projKey,
		})
	}

	for _, r := range m.discoveredRepos {
		add(r)
	}
	for _, pc := range m.cfg.Projects {
		add(pc.Repo)
	}

	query := strings.TrimSpace(m.repoInput.Value())
	if query == "" {
		sort.Slice(all, func(i, j int) bool {
			return all[i].label < all[j].label
		})
		return all
	}

	var matched []repoCandidate
	for _, c := range all {
		target := c.label
		if c.projKey != "" {
			target = c.label + " " + c.projKey
		}
		if score, ok := fuzzyScore(query, target); ok {
			c.score = score
			matched = append(matched, c)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		return matched[i].label < matched[j].label
	})
	return matched
}

func displayRepoLabel(absPath, reposRoot, home string) string {
	if reposRoot != "" {
		if rel, err := filepath.Rel(reposRoot, absPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	if home != "" && strings.HasPrefix(absPath, home+string(filepath.Separator)) {
		return "~" + absPath[len(home):]
	}
	return absPath
}

func shortenHomePath(absPath string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(absPath, home+string(filepath.Separator)) {
		return "~" + absPath[len(home):]
	}
	return absPath
}

// fuzzyScore returns (score, true) when every space-separated token in query
// matches candidate as a case-insensitive subsequence, preferring exact base
// matches, contiguous runs, word boundaries, and basename hits.
func fuzzyScore(query, candidate string) (int, bool) {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return 0, true
	}
	cand := strings.ToLower(candidate)
	baseIdx := strings.LastIndexByte(cand, '/') + 1
	baseName := cand[baseIdx:]
	if sp := strings.IndexByte(baseName, ' '); sp >= 0 {
		baseName = baseName[:sp]
	}

	total := 0
	for _, tok := range tokens {
		s, ok := fuzzyTokenScore(tok, cand, baseIdx, baseName)
		if !ok {
			return 0, false
		}
		total += s
	}
	// Slight preference for shorter repo labels when match quality ties.
	total -= len(cand) / 4
	return total, true
}

func fuzzyTokenScore(tok, cand string, baseIdx int, baseName string) (int, bool) {
	if tok == "" {
		return 0, true
	}
	if baseName == tok {
		return 200, true
	}
	ti := 0
	prev := -2
	score := 0
	for ci := 0; ci < len(cand) && ti < len(tok); ci++ {
		if cand[ci] != tok[ti] {
			continue
		}
		score += 5
		if ci == prev+1 {
			score += 10
		}
		if ci == 0 || cand[ci-1] == '/' || cand[ci-1] == '-' || cand[ci-1] == '_' || cand[ci-1] == '.' || cand[ci-1] == ' ' {
			score += 8
		}
		if ci >= baseIdx {
			score += 4
		}
		prev = ci
		ti++
	}
	if ti < len(tok) {
		return 0, false
	}
	return score, true
}

func (m *Model) renderRepoPickerFooter(width int) string {
	matches := m.repoCandidates()
	total := len(m.discoveredRepos)
	if len(matches) > total {
		total = len(matches)
	}
	cursor := m.repoCursor
	if cursor >= len(matches) && len(matches) > 0 {
		cursor = len(matches) - 1
	}
	if cursor < 0 {
		cursor = 0
	}

	isUntaggedLocal := m.local != nil && m.local.Owns(m.pendingLaunch.Key) && m.pendingLaunch.ProjectKey == "LOCAL"
	title := fmt.Sprintf("Select repo for %s", m.pendingLaunch.Key)
	if !isUntaggedLocal && m.repoSaveMapping {
		title = fmt.Sprintf("Select repo for %s (saves %s mapping)", m.pendingLaunch.Key, m.pendingLaunch.ProjectKey)
	}
	count := styleMuted.Render(fmt.Sprintf("%d/%d in %s", len(matches), total, m.cfg.ReposRoot()))
	header := joinHorizontalSpread(" "+styleFooterTitle.Render(title), count+" ", width)

	maxVisible := min(7, max(3, m.height/3))
	var lines []string
	lines = append(lines, header, " "+m.repoInput.View())

	if len(matches) == 0 {
		raw := strings.TrimSpace(m.repoInput.Value())
		msg := "No git repos found under " + m.cfg.ReposRoot() + " (type a full path)"
		if raw != "" {
			msg = fmt.Sprintf("No fuzzy match for %q - enter tries it as a path", raw)
		}
		lines = append(lines, "   "+styleMuted.Render(truncate(msg, width-4)))
	} else {
		start := 0
		if cursor >= maxVisible {
			start = cursor - maxVisible + 1
		}
		end := min(len(matches), start+maxVisible)
		for i := start; i < end; i++ {
			c := matches[i]
			right := ""
			if c.projKey != "" {
				right = styleProject.Render("["+c.projKey+"]") + " "
			}
			if i == cursor {
				left := " " + styleTitleSel.Render("> "+c.label)
				row := joinHorizontalSpread(left, right, width)
				lines = append(lines, styleRowSelected.Width(width).Render(row))
			} else {
				left := "   " + styleTitle.Render(c.label)
				lines = append(lines, joinHorizontalSpread(left, right, width))
			}
		}
	}

	hint := "↑↓ select · tab fill · enter launch · esc cancel"
	if isUntaggedLocal {
		if keys := m.configuredProjectKeys(); len(keys) > 0 {
			hint = fmt.Sprintf("↑↓ select · enter launch · or type project (%s) · esc cancel", strings.Join(keys, ", "))
		}
	}
	lines = append(lines, " "+styleFooterMeta.Render(truncate(hint, width-2)))
	return strings.Join(lines, "\n")
}
