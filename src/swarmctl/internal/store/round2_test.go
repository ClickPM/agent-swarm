package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRound2BuildOwnerOnlySDDLValidation(t *testing.T) {
	sid := "S-1-5-21-1000-2000-3000-1001"
	got, err := BuildOwnerOnlySDDL(sid)
	if err != nil {
		t.Fatalf("valid SID rejected: %v", err)
	}
	if got != "D:P(A;;GA;;;"+sid+")" {
		t.Fatalf("SDDL = %q", got)
	}
	for _, bad := range []string{
		"", "   ", "not-a-sid", "S-", "S-1", "S-1-x", " S-1-2 ",
		"S-1-2);(A;;GA;;;WD)", "S-1-2;(A)", "S-1-2(A)", "S-1-2\n(A;;GA;;;S-1-3)",
	} {
		if got, err := BuildOwnerOnlySDDL(bad); err == nil {
			t.Errorf("malformed/injection SID %q accepted as %q", bad, got)
		}
	}
}

func TestRound2AppendPostMalformedRosterFailsBeforeBoardWrite(t *testing.T) {
	runDir, _ := newTestRun(t)
	board := filepath.Join(runDir, "board.jsonl")
	before, beforeErr := os.ReadFile(board)
	if err := os.WriteFile(filepath.Join(runDir, "roster.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "must not land"}); err == nil {
		t.Fatal("malformed roster accepted")
	}
	after, afterErr := os.ReadFile(board)
	if beforeErr != nil {
		if !os.IsNotExist(afterErr) {
			t.Fatalf("board appeared despite pre-write roster failure: %v", afterErr)
		}
	} else if string(after) != string(before) {
		t.Fatalf("board changed despite pre-write roster failure")
	}
}

func TestRound2AppendPostRosterWriteFailureRollsBackBoard(t *testing.T) {
	runDir, _ := newTestRun(t)
	rosterPath := filepath.Join(runDir, "roster.json")
	validRoster, err := os.ReadFile(rosterPath)
	if err != nil {
		t.Fatal(err)
	}
	first, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "first"})
	if err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(runDir, "board.jsonl")
	before, err := os.ReadFile(board)
	if err != nil {
		t.Fatal(err)
	}
	origSize := int64(len(before))

	testAfterBoardAppendHook = func() error {
		rosterPath := filepath.Join(runDir, "roster.json")
		if err := os.Remove(rosterPath); err != nil {
			return err
		}
		if err := os.Mkdir(rosterPath, 0o755); err != nil {
			return err
		}
		return nil
	}
	t.Cleanup(func() { testAfterBoardAppendHook = nil })
	_, err = AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "phantom"})
	if err == nil {
		t.Fatal("roster write failure unexpectedly accepted")
	}
	testAfterBoardAppendHook = nil

	after, readErr := os.ReadFile(board)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if int64(len(after)) != origSize || string(after) != string(before) {
		t.Fatalf("board was not rolled back to original bytes; before=%d after=%d", origSize, len(after))
	}
	posts, err := ReadPosts(runDir, ReadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || posts[0].Seq != first.Seq {
		t.Fatalf("phantom post remained: %+v", posts)
	}
	if err := os.Remove(rosterPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rosterPath, validRoster, 0o644); err != nil {
		t.Fatal(err)
	}

	// A direct hook failure must roll back in exactly the same way.
	HookErr := errors.New("injected post-append failure")
	testAfterBoardAppendHook = func() error { return HookErr }
	if _, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: "phantom2"}); !errors.Is(err, HookErr) {
		t.Fatalf("hook error = %v, want %v", err, HookErr)
	}
	testAfterBoardAppendHook = nil
	after, _ = os.ReadFile(board)
	if string(after) != string(before) {
		t.Fatal("hook failure left appended bytes behind")
	}
}

func TestRound2ReadPostBySeqLargeRecord(t *testing.T) {
	runDir, _ := newTestRun(t)
	post, err := AppendPost(runDir, PostInput{From: "coordinator", To: []string{"all"}, Tag: "note", Body: strings.Repeat("x", 1536*1024)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPostBySeq(runDir, post.Seq)
	if err != nil {
		t.Fatalf("ReadPostBySeq 1.5MiB: %v", err)
	}
	if got.Seq != post.Seq || len(got.Body) != 1536*1024 {
		t.Fatalf("large post mismatch seq=%d body=%d", got.Seq, len(got.Body))
	}
	if _, err := ReadPostBySeq(runDir, post.Seq+99); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing seq error = %v", err)
	}
}

func TestRound2DigestPriorityFirstNeverStarvesNewestBroadcast(t *testing.T) {
	runDir, _ := newTestRun(t)
	if _, err := UpdateRoster(runDir, func(r *Roster) error {
		r.Members = append(r.Members, Member{ID: "impl-1", RoleGroup: "implementer", InstanceIndex: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendPost(runDir, PostInput{From: "human", To: []string{"all"}, Tag: "broadcast", Body: "oldest broadcast"}); err != nil {
		t.Fatal(err)
	}
	newest, err := AppendPost(runDir, PostInput{From: "human", To: []string{"implementer"}, Tag: "broadcast", Body: "newest-critical-broadcast"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := AppendPost(runDir, PostInput{From: "impl-2", To: []string{"impl-1"}, Tag: "note", Body: strings.Repeat("lower priority mention ", 4)}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Digest(runDir, "impl-1", 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	if got := utf8.RuneCountInString(res.Text); got > 200 {
		t.Fatalf("digest length %d exceeds 200:\n%s", got, res.Text)
	}
	if !strings.Contains(res.Text, "## Active Broadcasts") || !strings.Contains(res.Text, "#"+itoa64(newest.Seq)) {
		t.Fatalf("newest broadcast was starved by lower-priority content:\n%s", res.Text)
	}
	if strings.Contains(res.Text, "## Mentions & Relevant Updates") && !strings.Contains(res.Text, "#"+itoa64(newest.Seq)) {
		t.Fatalf("mentions consumed budget before newest broadcast:\n%s", res.Text)
	}
	for _, maxChars := range []int{1, 20, 80, 120, 200, 460, 900} {
		res, err := Digest(runDir, "impl-1", 0, maxChars)
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(res.Text) || utf8.RuneCountInString(res.Text) > maxChars {
			t.Fatalf("maxChars %d produced invalid/over-cap digest (%d runes)", maxChars, utf8.RuneCountInString(res.Text))
		}
	}
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
