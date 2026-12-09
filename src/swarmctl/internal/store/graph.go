package store

import "sort"

// BuildGraph derives the @mention graph from roster and posts.
func BuildGraph(roster *Roster, posts []Post) Graph {
	g := Graph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	byID := map[string]*GraphNode{}
	members := []Member{}
	if roster != nil {
		members = roster.Members
	}
	for _, m := range members {
		byID[m.ID] = &GraphNode{ID: m.ID, RoleGroup: m.RoleGroup, Status: m.Status}
	}
	ensure := func(id string) *GraphNode {
		if n, ok := byID[id]; ok {
			return n
		}
		n := &GraphNode{ID: id, RoleGroup: "", Status: ""}
		byID[id] = n
		return n
	}
	type edgeKey struct{ from, to string }
	edges := map[edgeKey]*GraphEdge{}
	for _, p := range posts {
		ensure(p.From)
		if p.Tag == "broadcast" {
			byID[p.From].Broadcasts++
		}
		for _, t := range p.To {
			if t == "all" {
				ensure("all")
			}
			k := edgeKey{p.From, t}
			e, ok := edges[k]
			if !ok {
				e = &GraphEdge{From: p.From, To: t}
				edges[k] = e
			}
			e.Count++
			if p.Tag == "broadcast" {
				e.Broadcast = true
				e.BroadcastCount++
			}
			if p.Seq > e.LastSeq {
				e.LastSeq = p.Seq
			}
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g.Nodes = append(g.Nodes, *byID[id])
	}
	keys := make([]edgeKey, 0, len(edges))
	for k := range edges {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].from != keys[j].from {
			return keys[i].from < keys[j].from
		}
		return keys[i].to < keys[j].to
	})
	for _, k := range keys {
		g.Edges = append(g.Edges, *edges[k])
	}
	return g
}
