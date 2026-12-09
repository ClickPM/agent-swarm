package store

// Canonical JSON schemas per design/SPEC.md section 3.

type Goal struct {
	Title string `json:"title"`
	Line  string `json:"line"`
}

type Thread struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Goal    string   `json:"goal"`
	Members []string `json:"members"`
}

type Plan struct {
	RunID         string              `json:"run_id"`
	ProjectSlug   string              `json:"project_slug"`
	ProjectDir    string              `json:"project_dir"`
	Runtime       string              `json:"runtime"`
	T3Mode        string              `json:"t3_mode"`
	CoordThreadID string              `json:"coord_thread_id"`
	CoordBlockID  string              `json:"coord_block_id"`
	BoardBlockID  string              `json:"board_block_id"`
	CreatedAt     string              `json:"created_at"`
	Status        string              `json:"status"`
	Goal          Goal                `json:"goal"`
	Threads       []Thread            `json:"threads"`
	Ownership     map[string][]string `json:"ownership"`
}

type Member struct {
	ID            string         `json:"id"`
	RoleGroup     string         `json:"role_group"`
	InstanceIndex int            `json:"instance_index"`
	Agent         string         `json:"agent"`
	Provider      string         `json:"provider"`
	Model         string         `json:"model"`
	Options       map[string]any `json:"options"`
	Isolation     string         `json:"isolation"`
	Branch        string         `json:"branch"`
	WorktreePath  string         `json:"worktree_path"`
	RexWindowID   string         `json:"rex_window_id"`
	RexBlockID    string         `json:"rex_block_id"`
	TmuxPaneID    string         `json:"tmux_pane_id,omitempty"`
	T3ThreadID    string         `json:"t3_thread_id"`
	T3TaskID      string         `json:"t3_task_id"`
	Status        string         `json:"status"`
	Round         int            `json:"round"`
	LastSeq       int64          `json:"last_seq"`
	ReadSeq       int64          `json:"read_seq"`
	Note          string         `json:"note"`
	UpdatedAt     string         `json:"updated_at"`
}

type Roster struct {
	UpdatedAt string   `json:"updated_at"`
	Members   []Member `json:"members"`
}

type PostMeta struct {
	Sticky   bool `json:"sticky"`
	Redacted int  `json:"redacted,omitempty"`
}

type Post struct {
	Seq     int64    `json:"seq"`
	Ts      string   `json:"ts"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Channel string   `json:"channel"`
	Tag     string   `json:"tag"`
	Body    string   `json:"body"`
	Meta    PostMeta `json:"meta"`
}

type ServerInfo struct {
	PID            int    `json:"pid"`
	ProcessStart   string `json:"process_start,omitempty"`
	RunID          string `json:"run_id"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Token          string `json:"token"`
	URL            string `json:"url"`
	Runtime        string `json:"runtime"`
	T3PushEnabled  bool   `json:"t3_push_enabled"`
	CoordThreadID  string `json:"coord_thread_id,omitempty"`
	IdleTimeoutSec int64  `json:"idle_timeout_sec,omitempty"`
	StartedAt      string `json:"started_at"`
}

type GraphNode struct {
	ID         string `json:"id"`
	RoleGroup  string `json:"role_group"`
	Status     string `json:"status"`
	Broadcasts int    `json:"broadcasts"`
}

type GraphEdge struct {
	From           string `json:"from"`
	To             string `json:"to"`
	Count          int    `json:"count"`
	Broadcast      bool   `json:"broadcast"`
	BroadcastCount int    `json:"broadcast_count,omitempty"`
	LastSeq        int64  `json:"last_seq"`
}

type Graph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

var AllowedTags = map[string]bool{
	"plan": true, "brief": true, "result": true, "review": true,
	"broadcast": true, "blocker": true, "monitor": true, "escalate": true,
	"done": true, "note": true,
}

func ValidTag(tag string) bool { return AllowedTags[tag] }
