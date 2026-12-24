package store

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RunSummary is a lightweight overview of a swarm run for listing and pickers.
type RunSummary struct {
	RunID        string `json:"run_id"`
	ProjectSlug  string `json:"project_slug"`
	ProjectDir   string `json:"project_dir"`
	Title        string `json:"title"`
	Line         string `json:"line,omitempty"`
	Runtime      string `json:"runtime"`
	Status       string `json:"status"`
	CreatedAt    string `json:"created_at"`
	BoardBlockID string `json:"board_block_id,omitempty"`
	CoordBlockID string `json:"coord_block_id,omitempty"`
	MemberCount  int    `json:"member_count"`
	WorkingCount int    `json:"working_count"`
	DoneCount    int    `json:"done_count"`
	ErrorCount   int    `json:"error_count"`
	Latest       bool   `json:"latest,omitempty"`
}

// ListRuns scans <SWARM_HOME>/runs/*/*/plan.json and returns summaries sorted
// newest-first. statusFilter may be "", "all", "active", "completed", etc.
func ListRuns(statusFilter string, limit int) ([]RunSummary, error) {
	runsBase := filepath.Join(SwarmHome(), "runs")
	projEntries, err := os.ReadDir(runsBase)
	if err != nil {
		if os.IsNotExist(err) {
			return []RunSummary{}, nil
		}
		return nil, err
	}
	latestID, _ := ReadLatestRun()
	filter := strings.ToLower(strings.TrimSpace(statusFilter))

	out := []RunSummary{}
	for _, proj := range projEntries {
		if !proj.IsDir() {
			continue
		}
		projDir := filepath.Join(runsBase, proj.Name())
		runEntries, err := os.ReadDir(projDir)
		if err != nil {
			continue
		}
		for _, re := range runEntries {
			if !re.IsDir() {
				continue
			}
			runDir := filepath.Join(projDir, re.Name())
			plan, err := LoadPlan(runDir)
			if err != nil {
				continue
			}
			if filter != "" && filter != "all" && !strings.EqualFold(plan.Status, filter) {
				continue
			}
			item := RunSummary{
				RunID:        plan.RunID,
				ProjectSlug:  plan.ProjectSlug,
				ProjectDir:   plan.ProjectDir,
				Title:        plan.Goal.Title,
				Line:         plan.Goal.Line,
				Runtime:      plan.Runtime,
				Status:       plan.Status,
				CreatedAt:    plan.CreatedAt,
				BoardBlockID: plan.BoardBlockID,
				CoordBlockID: plan.CoordBlockID,
				Latest:       latestID != "" && plan.RunID == latestID,
			}
			if roster, err := LoadRoster(runDir); err == nil {
				item.MemberCount = len(roster.Members)
				for _, m := range roster.Members {
					switch m.Status {
					case "working":
						item.WorkingCount++
					case "done":
						item.DoneCount++
					case "error", "blocked":
						item.ErrorCount++
					}
				}
			}
			out = append(out, item)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].RunID > out[j].RunID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
