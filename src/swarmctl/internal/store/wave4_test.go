package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWave4SanitizeTerminalSequencesAndInline(t *testing.T) {
	in := "pre\x1b[31mRED\x1b[0m\x1b]8;;http://evil\aLINK\x1b]8;;\x1b\\mid\u0090dcs\x1b\\end\r\nnext\rlast\tTab\x00\x7f\u0085中文"
	got := SanitizeTerminal(in)
	if strings.ContainsAny(got, "\x1b\x00\x7f\r") || strings.Contains(got, "31m") || strings.Contains(got, "dcs") || strings.Contains(got, "\u0085") {
		t.Fatalf("SanitizeTerminal left control content: %q", got)
	}
	if !strings.Contains(got, "preRED") || !strings.Contains(got, "LINK") || !strings.Contains(got, "中文") || !strings.Contains(got, "nextlast") {
		t.Fatalf("SanitizeTerminal removed printable content: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("SanitizeTerminal produced invalid UTF-8")
	}
	inline := SanitizeTerminalInline("a\nb\tc\x1b[2J")
	if strings.ContainsAny(inline, "\n\t") || inline != "a b c" {
		t.Fatalf("SanitizeTerminalInline = %q", inline)
	}
}

func TestWave4MaxRecordBytesAndIncompleteTailRepair(t *testing.T) {
	runDir, _ := newTestRun(t)
	if _, err := AppendPost(runDir, PostInput{From: "human", To: []string{"all"}, Tag: "note", Body: strings.Repeat("x", MaxRecordBytes)}); err == nil {
		t.Fatal("oversized post was accepted")
	}
	first, err := AppendPost(runDir, PostInput{From: "human", To: []string{"all"}, Tag: "note", Body: "first"})
	if err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(runDir, "board.jsonl")
	f, err := os.OpenFile(board, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":999,"ts":"bad"`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := AppendPost(runDir, PostInput{From: "human", To: []string{"all"}, Tag: "note", Body: "second"})
	if err != nil {
		t.Fatalf("AppendPost after corrupt tail: %v", err)
	}
	if second.Seq != first.Seq+1 {
		t.Fatalf("second seq = %d, want %d", second.Seq, first.Seq+1)
	}
	posts, err := ReadPosts(runDir, ReadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 || posts[0].Body != "first" || posts[1].Body != "second" {
		t.Fatalf("posts after tail repair = %+v", posts)
	}
	data, err := os.ReadFile(board)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "999") || len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("board tail was not repaired: %q", data)
	}
}

func TestWave4StrictIDsAndLiteralFindRunDir(t *testing.T) {
	_, plan := newTestRun(t)
	for _, bad := range []string{"*", "?", "[abc]", "a/b", "a\\b", ".hidden", "-dash", "_lead", strings.Repeat("a", 65), "bad..dot", "中文"} {
		if err := ValidateRunID(bad); err == nil {
			t.Errorf("ValidateRunID(%q) succeeded", bad)
		}
		if got, err := FindRunDir(bad); err == nil {
			t.Errorf("FindRunDir(%q) = %q, want error", bad, got)
		}
	}
	for _, good := range []string{plan.RunID, "abc", "A.b_c-1"} {
		if err := ValidateRunID(good); err != nil {
			t.Errorf("ValidateRunID(%q): %v", good, err)
		}
	}
}

func TestWave4DigestUnreadRecipientNewestFirstAndHardCap(t *testing.T) {
	runDir, _ := newTestRun(t)
	if _, err := UpdateRoster(runDir, func(r *Roster) error {
		r.Members = append(r.Members, Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mk := func(from string, to []string, tag, body string) *Post {
		p, err := AppendPost(runDir, PostInput{From: from, To: to, Tag: tag, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldBC := mk("human", []string{"all"}, "broadcast", "old broadcast")
	mk("impl-2", []string{"verifier"}, "note", "irrelevant mention")
	newBC := mk("human", []string{"implementer"}, "broadcast", "new broadcast")
	mk("impl-2", []string{"impl-1"}, "note", "direct mention")
	mk("impl-1", []string{"coordinator"}, "result", "self result")
	mk("impl-2", []string{"verifier"}, "note", "context only")

	res, err := Digest(runDir, "impl-1", oldBC.Seq, 6000)
	if err != nil {
		t.Fatal(err)
	}
	if res.LatestSeq != 6 {
		t.Fatalf("LatestSeq = %d, want exact snapshot seq 6", res.LatestSeq)
	}
	if len(res.Broadcasts) != 1 || res.Broadcasts[0].Seq != newBC.Seq {
		t.Fatalf("broadcast bucket = %+v, want only unread relevant newest broadcast", res.Broadcasts)
	}
	if strings.Contains(res.Text, "old broadcast") {
		t.Fatalf("read broadcast leaked into digest:\n%s", res.Text)
	}
	if strings.Index(res.Text, "new broadcast") > strings.Index(res.Text, "direct mention") {
		t.Fatalf("broadcast not before mention:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "self result") || !strings.Contains(res.Text, "context only") {
		t.Fatalf("missing mention/context lines:\n%s", res.Text)
	}

	for _, maxChars := range []int{1, 2, 7, 40, 120, 300} {
		res, err := Digest(runDir, "impl-1", 0, maxChars)
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(res.Text) {
			t.Fatalf("maxChars %d produced invalid UTF-8", maxChars)
		}
		if got := utf8.RuneCountInString(res.Text); got > maxChars {
			t.Fatalf("maxChars %d produced %d runes: %q", maxChars, got, res.Text)
		}
	}

	// CJK truncation must never split a rune.
	cjkRun, _ := newTestRun(t)
	if _, err := AppendPost(cjkRun, PostInput{From: "human", To: []string{"all"}, Tag: "broadcast", Body: strings.Repeat("中文内容", 100)}); err != nil {
		t.Fatal(err)
	}
	for max := 40; max < 180; max += 17 {
		res, err := Digest(cjkRun, "impl-1", 0, max)
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(res.Text) || utf8.RuneCountInString(res.Text) > max {
			t.Fatalf("CJK digest max %d invalid/too long (%d): %q", max, utf8.RuneCountInString(res.Text), res.Text)
		}
	}
}

func TestWave4AppendPostRejectsInvalidSenderAndTargets(t *testing.T) {
	runDir, _ := newTestRun(t)
	for _, in := range []PostInput{
		{From: "bad/name", To: []string{"all"}, Tag: "note", Body: "x"},
		{From: "human", To: []string{"bad/target"}, Tag: "note", Body: "x"},
		{From: "human", To: []string{"bad..target"}, Tag: "note", Body: "x"},
	} {
		if _, err := AppendPost(runDir, in); err == nil {
			t.Fatalf("invalid post accepted: %+v", in)
		}
	}
}

func TestWave4RenderPostLineBudgetSinglePassCap(t *testing.T) {
	p := Post{Seq: 1, Ts: "2026-01-01T00:00:00Z", From: "impl-1", To: []string{"coordinator"}, Tag: "result", Body: strings.Repeat("中", 500)}
	for budget := 20; budget < 180; budget += 13 {
		line, truncated := renderPostLineBudget(p, budget)
		if !utf8.ValidString(line) || utf8.RuneCountInString(line) > budget {
			t.Fatalf("budget %d line length %d invalid: %q", budget, utf8.RuneCountInString(line), line)
		}
		if !truncated {
			t.Fatalf("budget %d long body not truncated", budget)
		}
	}
}

func TestWave4JSONLineHelpersStillParse(t *testing.T) {
	// Guard against accidental newline corruption in JSONL writes.
	runDir, _ := newTestRun(t)
	post, err := AppendPost(runDir, PostInput{From: "human", To: []string{"all"}, Tag: "note", Body: "line\nbreak"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(runDir, "board.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Post
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Seq != post.Seq || decoded.Body != post.Body {
		t.Fatalf("decoded = %+v, want %+v", decoded, post)
	}
}

func TestWave4DigestTruncationNoticeReservedWithEmptyBuckets(t *testing.T) {
	runDir, _ := newTestRun(t)
	broadcast, err := AppendPost(runDir, PostInput{
		From: "human", To: []string{"all"}, Tag: "broadcast", Body: strings.Repeat("long broadcast body ", 80),
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Digest(runDir, "impl-1", broadcast.Seq-1, 320)
	if err != nil {
		t.Fatal(err)
	}
	if got := utf8.RuneCountInString(res.Text); got > 320 {
		t.Fatalf("digest length = %d, want <= 320:\n%s", got, res.Text)
	}
	if !strings.Contains(res.Text, "_(truncated: use `swarmctl read` for full history)_") {
		t.Fatalf("truncation notice was chopped or missing:\n%s", res.Text)
	}
	if strings.Contains(res.Text, "## Recent Board Context") {
		t.Fatalf("empty lower-priority section stole broadcast budget:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "## Active Broadcasts") {
		t.Fatalf("broadcast section missing:\n%s", res.Text)
	}
}
