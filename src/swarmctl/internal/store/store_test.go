package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func newTestRun(t *testing.T) (string, *Plan) {
	t.Helper()
	t.Setenv("SWARM_HOME", t.TempDir())
	runDir, plan, err := InitRun(InitOptions{
		ProjectDir: t.TempDir(),
		Title:      "store test",
		Runtime:    "standalone",
		T3Mode:     "wave",
	})
	if err != nil {
		t.Fatalf("InitRun: %v", err)
	}
	return runDir, plan
}

func TestAppendPostConcurrentSequencesAreStrictAndUncorrupted(t *testing.T) {
	runDir, _ := newTestRun(t)

	const count = 20
	results := make(chan struct {
		post *Post
		err  error
	}, count)
	var wg sync.WaitGroup
	for i := 1; i <= count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			post, err := AppendPost(runDir, PostInput{
				From: fmt.Sprintf("worker-%d", i),
				To:   []string{"all"},
				Tag:  "note",
				Body: fmt.Sprintf("message-%d-你好", i),
			})
			results <- struct {
				post *Post
				err  error
			}{post: post, err: err}
		}(i)
	}
	wg.Wait()
	close(results)

	seen := map[int64]bool{}
	for result := range results {
		if result.err != nil {
			t.Fatalf("AppendPost: %v", result.err)
		}
		if result.post == nil {
			t.Fatal("AppendPost returned nil post without error")
		}
		if seen[result.post.Seq] {
			t.Fatalf("duplicate sequence #%d", result.post.Seq)
		}
		seen[result.post.Seq] = true
	}

	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatalf("read board: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != count {
		t.Fatalf("board has %d lines, want %d", len(lines), count)
	}
	seqs := make([]int, 0, len(lines))
	for i, line := range lines {
		var post Post
		if err := json.Unmarshal([]byte(line), &post); err != nil {
			t.Fatalf("line %d is corrupt: %v", i+1, err)
		}
		if post.Seq != int64(i+1) {
			t.Fatalf("line %d has seq %d, want %d", i+1, post.Seq, i+1)
		}
		seqs = append(seqs, int(post.Seq))
	}
	sort.Ints(seqs)
	for i, seq := range seqs {
		if seq != i+1 {
			t.Fatalf("sequence set = %v, want strict 1..%d", seqs, count)
		}
	}
}

func TestFindRunDirRejectsPathTraversal(t *testing.T) {
	runDir, plan := newTestRun(t)
	got, err := FindRunDir(plan.RunID)
	if err != nil {
		t.Fatalf("FindRunDir(valid): %v", err)
	}
	if got != runDir {
		t.Fatalf("FindRunDir(valid) = %q, want %q", got, runDir)
	}

	for _, bad := range []string{"../etc", "..\\etc", "/etc", "nested/run", "", "foo..bar"} {
		t.Run(bad, func(t *testing.T) {
			if got, err := FindRunDir(bad); err == nil {
				t.Fatalf("FindRunDir(%q) = %q, want error", bad, got)
			}
		})
	}
}

func TestAppendPostTagValidationAndNormalization(t *testing.T) {
	runDir, _ := newTestRun(t)
	if _, err := AppendPost(runDir, PostInput{From: "human", Tag: "not-a-tag", Body: "bad"}); err == nil {
		t.Fatal("invalid tag was accepted")
	}
	posts, err := ReadPosts(runDir, ReadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 0 {
		t.Fatalf("invalid post was persisted: %+v", posts)
	}

	for tag := range AllowedTags {
		post, err := AppendPost(runDir, PostInput{From: " @coordinator ", To: []string{" @all ", "@worker-1,worker-1"}, Tag: tag, Body: tag})
		if err != nil {
			t.Fatalf("valid tag %q rejected: %v", tag, err)
		}
		if post.From != "coordinator" {
			t.Fatalf("sender normalization = %q, want coordinator", post.From)
		}
		if strings.Join(post.To, ",") != "all,worker-1" {
			t.Fatalf("target normalization = %v, want [all worker-1]", post.To)
		}
		if post.Channel != "main" {
			t.Fatalf("default channel = %q, want main", post.Channel)
		}
		if tag == "broadcast" && !post.Meta.Sticky {
			t.Fatal("broadcast post was not automatically sticky")
		}
	}
}

func TestNormalizeIDAndTargets(t *testing.T) {
	cases := map[string]string{
		"@impl-1":   "impl-1",
		"  @impl-1": "impl-1",
		"impl-1":    "impl-1",
		"@@impl-1":  "@impl-1",
		"   ":       "",
	}
	for input, want := range cases {
		if got := NormalizeID(input); got != want {
			t.Errorf("NormalizeID(%q) = %q, want %q", input, got, want)
		}
	}
	got, err := NormalizeTargets([]string{" @all ", "@impl-1,impl-1", "@verifier"})
	if err != nil {
		t.Fatalf("NormalizeTargets valid input: %v", err)
	}
	if strings.Join(got, ",") != "all,impl-1,verifier" {
		t.Fatalf("NormalizeTargets = %v", got)
	}
	got, err = NormalizeTargets(nil)
	if err != nil || strings.Join(got, ",") != "all" {
		t.Fatalf("NormalizeTargets(nil) = %v, %v; want [all]", got, err)
	}
	for _, bad := range [][]string{
		{""},
		{"   "},
		{"@"},
		{"@@coordinator"},
		{"impl-1,"},
		{",impl-1"},
		{"bad target"},
		{"-flag"},
		{"valid", ""},
	} {
		if _, err := NormalizeTargets(bad); err == nil {
			t.Errorf("NormalizeTargets(%q) accepted, want error", bad)
		}
	}
	// invalid targets must never reach the board
	runDir, _ := newTestRun(t)
	for _, bad := range [][]string{{"@"}, {"@@coordinator"}, {"impl-1,"}, {"   "}} {
		if _, err := AppendPost(runDir, PostInput{From: "human", To: bad, Tag: "note", Body: "x"}); err == nil {
			t.Errorf("AppendPost to %q accepted", bad)
		}
	}
}

func TestDigestPinsBroadcastsAndTruncatesRuneSafely(t *testing.T) {
	runDir, _ := newTestRun(t)
	if _, err := AppendPost(runDir, PostInput{
		From: "coordinator", To: []string{"all"}, Tag: "broadcast",
		Body: strings.Repeat("中文广播内容", 30),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendPost(runDir, PostInput{
		From: "coordinator", To: []string{"impl-1"}, Tag: "brief", Body: "请优先完成接口实现",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendPost(runDir, PostInput{
		From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: strings.Repeat("已完成中文结果", 20),
	}); err != nil {
		t.Fatal(err)
	}

	const maxChars = 460
	result, err := Digest(runDir, "@impl-1", 0, maxChars)
	if err != nil {
		t.Fatalf("Digest: %v", err)
	}
	if !utf8.ValidString(result.Text) {
		t.Fatal("Digest produced invalid UTF-8")
	}
	if got := utf8.RuneCountInString(result.Text); got > maxChars {
		t.Fatalf("Digest length = %d runes, maxChars = %d; text:\n%s", got, maxChars, result.Text)
	}
	if len(result.Broadcasts) != 1 || result.Broadcasts[0].Tag != "broadcast" {
		t.Fatalf("broadcasts = %+v, want pinned broadcast", result.Broadcasts)
	}
	pinned := strings.Index(result.Text, "## Active Broadcasts")
	mention := strings.Index(result.Text, "## Mentions & Relevant Updates")
	if pinned < 0 || mention < 0 || pinned > mention {
		t.Fatalf("broadcast section is not pinned first:\n%s", result.Text)
	}
	if !result.Truncated {
		t.Fatal("small maxChars digest was not marked truncated")
	}
}

func TestBuildGraph(t *testing.T) {
	roster := &Roster{Members: []Member{
		{ID: "coordinator", RoleGroup: "coordinator", Status: "working"},
		{ID: "impl-1", RoleGroup: "implementer", Status: "done"},
	}}
	posts := []Post{
		{Seq: 1, From: "coordinator", To: []string{"all"}, Tag: "broadcast"},
		{Seq: 2, From: "impl-1", To: []string{"coordinator"}, Tag: "result"},
		{Seq: 3, From: "impl-1", To: []string{"coordinator"}, Tag: "note"},
	}
	graph := BuildGraph(roster, posts)
	if len(graph.Nodes) != 3 {
		t.Fatalf("nodes = %+v, want coordinator/impl-1/all", graph.Nodes)
	}
	if graph.Nodes[0].ID != "all" || graph.Nodes[1].ID != "coordinator" || graph.Nodes[2].ID != "impl-1" {
		t.Fatalf("nodes not sorted: %+v", graph.Nodes)
	}
	if graph.Nodes[1].Broadcasts != 1 {
		t.Fatalf("coordinator broadcasts = %d, want 1", graph.Nodes[1].Broadcasts)
	}
	if len(graph.Edges) != 2 {
		t.Fatalf("edges = %+v, want 2", graph.Edges)
	}
	if graph.Edges[0].From != "coordinator" || graph.Edges[0].To != "all" || !graph.Edges[0].Broadcast {
		t.Fatalf("broadcast edge = %+v", graph.Edges[0])
	}
	if graph.Edges[1].Count != 2 || graph.Edges[1].LastSeq != 3 {
		t.Fatalf("mention edge = %+v", graph.Edges[1])
	}
}
