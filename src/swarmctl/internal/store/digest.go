package store

import (
	"fmt"
	"sort"
	"strings"
)

type DigestResult struct {
	RunID          string `json:"run_id"`
	For            string `json:"for"`
	SinceSeq       int64  `json:"since_seq"`
	LatestSeq      int64  `json:"latest_seq"`
	BroadcastCount int    `json:"broadcast_count"`
	MentionCount   int    `json:"mention_count"`
	ContextCount   int    `json:"context_count"`
	Truncated      bool   `json:"truncated"`
	Text           string `json:"text"`
	Broadcasts     []Post `json:"broadcasts"`
	Mentions       []Post `json:"mentions"`
	Recent         []Post `json:"recent"`
}

func renderPostLine(p Post) string {
	targets := make([]string, len(p.To))
	for i, t := range p.To {
		targets[i] = "@" + SanitizeTerminalInline(t)
	}
	return fmt.Sprintf("- `#%d` [%s] @%s → %s — %s (%s)", p.Seq, SanitizeTerminalInline(p.Tag), SanitizeTerminalInline(p.From), strings.Join(targets, ","), SanitizeTerminalInline(p.Body), SanitizeTerminalInline(p.Ts))
}

// renderPostLineBudget renders a post line in a single O(1) rune-slicing pass,
// truncating only the body so the complete line fits budget when possible.
func renderPostLineBudget(p Post, budget int) (string, bool) {
	if budget <= 0 {
		return "", true
	}
	full := renderPostLine(p)
	if runeLen(full) <= budget {
		return full, false
	}
	empty := p
	empty.Body = ""
	overhead := runeLen(renderPostLine(empty))
	avail := budget - overhead - 3
	if avail > 0 {
		bodyRunes := []rune(SanitizeTerminalInline(p.Body))
		if len(bodyRunes) > avail {
			pp := p
			pp.Body = strings.TrimRight(string(bodyRunes[:avail]), " ") + "..."
			line := renderPostLine(pp)
			if runeLen(line) <= budget {
				return line, true
			}
		}
	}
	r := []rune(full)
	if len(r) > budget {
		r = r[:budget]
	}
	return string(r), true
}

func runeLen(s string) int { return len([]rune(s)) }

func hardCapRunes(s string, max int) string {
	if max < 0 {
		max = 0
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}

// Digest produces a token-efficient incremental brief for one member. Text is
// hard-capped at maxChars runes, including headers and truncation notices.
func Digest(runDir, forMember string, sinceSeq int64, maxChars int) (*DigestResult, error) {
	if maxChars <= 0 {
		maxChars = 6000
	}
	forMember = NormalizeID(forMember)
	plan, _ := LoadPlan(runDir)
	roster, _ := LoadRoster(runDir)
	posts, err := ReadPosts(runDir, ReadFilter{})
	if err != nil {
		return nil, err
	}
	roleGroup := ""
	if roster != nil {
		for _, m := range roster.Members {
			if m.ID == forMember {
				roleGroup = m.RoleGroup
				break
			}
		}
	}
	relevant := func(p Post) bool {
		for _, t := range p.To {
			nt := NormalizeID(t)
			if nt == forMember || nt == "all" || (roleGroup != "" && nt == roleGroup) {
				return true
			}
		}
		return false
	}

	b1seen := map[int64]bool{}
	b1 := []Post{}
	for _, p := range posts {
		if p.Seq > sinceSeq && (p.Tag == "broadcast" || p.Meta.Sticky) && relevant(p) && !b1seen[p.Seq] {
			b1seen[p.Seq] = true
			b1 = append(b1, p)
		}
	}
	// Newest unread broadcasts get priority.
	sort.Slice(b1, func(i, j int) bool { return b1[i].Seq > b1[j].Seq })

	b2seen := map[int64]bool{}
	b2 := []Post{}
	for _, p := range posts {
		if p.Seq > sinceSeq && !b1seen[p.Seq] && (relevant(p) || NormalizeID(p.From) == forMember) {
			b2seen[p.Seq] = true
			b2 = append(b2, p)
		}
	}

	rest := []Post{}
	for _, p := range posts {
		if p.Seq > sinceSeq && !b1seen[p.Seq] && !b2seen[p.Seq] {
			rest = append(rest, p)
		}
	}

	runID := ""
	if plan != nil {
		runID = plan.RunID
	}
	safeRunID := SanitizeTerminalInline(runID)
	safeForMember := SanitizeTerminalInline(forMember)
	header := fmt.Sprintf("# Swarm Digest — run %s for @%s (since #%d)\n\n", safeRunID, safeForMember, sinceSeq)
	if plan == nil {
		header = fmt.Sprintf("# Swarm Digest for @%s (since #%d)\n\n", safeForMember, sinceSeq)
	}
	truncNotice := "\n_(truncated: use `swarmctl read` for full history)_\n"
	latest := int64(0)
	for _, p := range posts {
		if p.Seq > latest {
			latest = p.Seq
		}
	}

	lineFor := func(p Post) string { return renderPostLine(p) + "\n" }
	section := func(title string, lines []string) string {
		var sb strings.Builder
		sb.WriteString(title)
		if len(lines) == 0 {
			sb.WriteString("- (none)\n")
		} else {
			for _, line := range lines {
				sb.WriteString(line)
			}
		}
		return sb.String()
	}
	fullB1 := make([]string, 0, len(b1))
	for _, p := range b1 {
		fullB1 = append(fullB1, lineFor(p))
	}
	fullB2 := make([]string, 0, len(b2))
	for _, p := range b2 {
		fullB2 = append(fullB2, lineFor(p))
	}
	fullB3 := make([]string, 0, len(rest))
	for _, p := range rest {
		fullB3 = append(fullB3, lineFor(p))
	}
	full := header + section("## Active Broadcasts (Pinned)\n\n", fullB1) + "\n" +
		section("## Mentions & Relevant Updates\n\n", fullB2) + "\n" +
		section("## Recent Board Context\n\n", fullB3)
	if runeLen(full) <= maxChars {
		return &DigestResult{RunID: runID, For: forMember, SinceSeq: sinceSeq, LatestSeq: latest,
			BroadcastCount: len(b1), MentionCount: len(b2), ContextCount: len(rest), Truncated: false,
			Text: full, Broadcasts: b1, Mentions: b2, Recent: rest}, nil
	}

	// Truncated path: allocate strictly in priority order. Lower-priority
	// section headers are only emitted after at least one entry in that section
	// is known to fit, so empty sections can never starve active broadcasts.
	var sb strings.Builder
	remaining := maxChars
	appendCapped := func(s string) bool {
		if remaining <= 0 {
			return false
		}
		n := runeLen(s)
		if n <= remaining {
			sb.WriteString(s)
			remaining -= n
			return true
		}
		sb.WriteString(hardCapRunes(s, remaining))
		remaining = 0
		return false
	}
	result := func() *DigestResult {
		return &DigestResult{RunID: runID, For: forMember, SinceSeq: sinceSeq, LatestSeq: latest,
			BroadcastCount: len(b1), Truncated: true, Text: hardCapRunes(sb.String(), maxChars),
			Broadcasts: b1, Mentions: []Post{}, Recent: []Post{}}
	}

	appendCapped(header)
	if remaining == 0 {
		return result(), nil
	}
	b1Header := "## Active Broadcasts (Pinned)\n\n"
	appendCapped(b1Header)
	if remaining == 0 {
		return result(), nil
	}

	mentionsHeader := "\n## Mentions & Relevant Updates\n\n"
	recentHeader := "\n## Recent Board Context\n\n"
	noneLine := "- (none)\n"
	shortTrunc := "\n_(truncated)_\n"
	firstB1Len := 0
	if len(b1) > 0 {
		firstB1Len = runeLen(lineFor(b1[0]))
	}
	notice := ""
	if len(b1) > 0 {
		minB1Full := firstB1Len
		if minB1Full > 96 {
			minB1Full = 96
		}
		minB1Short := firstB1Len
		if minB1Short > 80 {
			minB1Short = 80
		}
		if remaining >= runeLen(truncNotice)+minB1Full {
			notice = truncNotice
		} else if remaining >= runeLen(shortTrunc)+minB1Short {
			notice = shortTrunc
		}
	} else {
		if remaining >= runeLen(truncNotice)+80 {
			notice = truncNotice
		} else if remaining >= runeLen(shortTrunc)+40 {
			notice = shortTrunc
		}
	}
	noticeReserve := runeLen(notice)

	// B1: active broadcasts are newest-first and are never displaced by lower
	// priority headers.
	if len(b1) == 0 {
		if remaining-noticeReserve >= runeLen(noneLine) {
			appendCapped(noneLine)
		}
	} else {
		for _, p := range b1 {
			avail := remaining - noticeReserve
			if avail <= 1 {
				break
			}
			line, _ := renderPostLineBudget(p, avail-1)
			if line == "" || runeLen(line+"\n") > avail {
				break
			}
			appendCapped(line + "\n")
		}
	}

	includedMentions := []Post{}
	if len(b2) > 0 {
		availAfterHdr := remaining - noticeReserve - runeLen(mentionsHeader)
		if availAfterHdr > 1 {
			type mentionLine struct {
				post Post
				line string
			}
			selected := []mentionLine{}
			projected := availAfterHdr
			for _, p := range b2 {
				if projected <= 1 {
					break
				}
				line, _ := renderPostLineBudget(p, projected-1)
				if line == "" || runeLen(line+"\n") > projected {
					break
				}
				selected = append(selected, mentionLine{post: p, line: line})
				projected -= runeLen(line + "\n")
			}
			if len(selected) > 0 {
				appendCapped(mentionsHeader)
				for _, entry := range selected {
					appendCapped(entry.line + "\n")
					includedMentions = append(includedMentions, entry.post)
				}
			}
		}
	}

	selectedRecent := []Post{}
	if len(rest) > 0 {
		availAfterHdr := remaining - noticeReserve - runeLen(recentHeader)
		if availAfterHdr > 1 {
			type recentLine struct {
				index int
				post  Post
				line  string
			}
			selected := []recentLine{}
			projected := availAfterHdr
			for ix := len(rest) - 1; ix >= 0; ix-- {
				p := rest[ix]
				if projected <= 1 {
					break
				}
				line, _ := renderPostLineBudget(p, projected-1)
				if line == "" || runeLen(line+"\n") > projected {
					break
				}
				selected = append(selected, recentLine{index: ix, post: p, line: line})
				projected -= runeLen(line + "\n")
			}
			if len(selected) > 0 {
				sort.Slice(selected, func(i, j int) bool { return selected[i].index < selected[j].index })
				appendCapped(recentHeader)
				for _, entry := range selected {
					appendCapped(entry.line + "\n")
					selectedRecent = append(selectedRecent, entry.post)
				}
			}
		}
	}

	if notice != "" && runeLen(notice) <= remaining {
		appendCapped(notice)
	}

	text := hardCapRunes(sb.String(), maxChars)
	return &DigestResult{
		RunID: runID, For: forMember, SinceSeq: sinceSeq, LatestSeq: latest,
		BroadcastCount: len(b1), MentionCount: len(includedMentions), ContextCount: len(selectedRecent),
		Truncated: true, Text: text, Broadcasts: b1, Mentions: includedMentions, Recent: selectedRecent,
	}, nil
}
