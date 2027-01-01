package runtime

import (
	"slices"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
)

// routeIndex indexes a single HTTP method's registered handlers in a segment
// prefix trie so ServeHTTP only runs matchAndEscape on candidate handlers
// whose literal prefix segments can match the request path.
//
// Invariants:
//   - Every handler registered via Handle is stored in the trie at the node
//     reached by walking its prefix segment ops (OpLitPush / OpPush) up to the
//     first OpPushM (deep wildcard) or end of ops.
//   - Handlers without OpPushM are stored in node.exact and only match requests
//     with the exact same segment count.
//   - Handlers with OpPushM are stored in node.deepWildcards and are collected
//     for any request reaching that node (at depth <= len(components)), since
//     OpPushM can match zero or more segments.
//   - Verb patterns (pat.Verb() != "") can strip a ":<verb>" suffix from the
//     last path component. At the final segment, if lastPathComponent contains
//     ':', lookup also checks literal children for every colon-delimited prefix
//     so verb patterns whose final prefix segment is a literal are never missed.
//   - Because routeIndex is a tree and every branch key checked at each node is
//     distinct, lookup never returns duplicate handlers and returns candidates
//     ordered identically to ServeMux.handlers[method] (verb patterns before
//     verbless patterns, newest registration first within each group).
type routeIndex struct {
	root routeNode
}

type routeNode struct {
	literals      map[string]*routeNode
	wildcard      *routeNode
	exact         []*handler
	deepWildcards []*handler
}

func (idx *routeIndex) insert(h *handler) {
	node := &idx.root
	hasDeepWildcard := false
	for _, op := range h.pat.ops {
		switch op.code {
		case utilities.OpLitPush:
			lit := h.pat.pool[op.operand]
			if node.literals == nil {
				node.literals = make(map[string]*routeNode)
			}
			next := node.literals[lit]
			if next == nil {
				next = &routeNode{}
				node.literals[lit] = next
			}
			node = next
		case utilities.OpPush:
			if node.wildcard == nil {
				node.wildcard = &routeNode{}
			}
			node = node.wildcard
		case utilities.OpPushM:
			hasDeepWildcard = true
		}
		if hasDeepWildcard {
			break
		}
	}
	if hasDeepWildcard {
		node.deepWildcards = append(node.deepWildcards, h)
	} else {
		node.exact = append(node.exact, h)
	}
}

// lookup appends all candidate handlers for pathComponents into dst and sorts
// them into the exact precedence order of ServeMux.handlers[method].
func (idx *routeIndex) lookup(pathComponents []string, dst []*handler) []*handler {
	if idx == nil {
		return dst
	}
	dst = idx.walk(&idx.root, pathComponents, 0, dst)
	if len(dst) > 1 {
		sortHandlersByPrecedence(dst)
	}
	return dst
}

func (idx *routeIndex) walk(node *routeNode, pathComponents []string, depth int, dst []*handler) []*handler {
	if len(node.deepWildcards) > 0 {
		remaining := len(pathComponents) - depth
		for _, h := range node.deepWildcards {
			if remaining >= h.pat.tailLen {
				dst = append(dst, h)
			}
		}
	}
	if depth == len(pathComponents) {
		if len(node.exact) > 0 {
			dst = append(dst, node.exact...)
		}
		return dst
	}

	seg := pathComponents[depth]
	isLast := depth == len(pathComponents)-1

	if node.literals != nil {
		if next := node.literals[seg]; next != nil {
			dst = idx.walk(next, pathComponents, depth+1, dst)
		}
		// At the last segment, a verb pattern may match a prefix before ":<verb>".
		// Check every non-empty prefix before ':' against literal children.
		// Because each prefix is strictly shorter than seg and all colon offsets
		// are distinct, no literal child is visited twice.
		if isLast && strings.IndexByte(seg, ':') > 0 {
			for i := 1; i < len(seg); i++ {
				if seg[i] == ':' {
					if next := node.literals[seg[:i]]; next != nil {
						dst = idx.walk(next, pathComponents, depth+1, dst)
					}
				}
			}
		}
	}
	if node.wildcard != nil {
		dst = idx.walk(node.wildcard, pathComponents, depth+1, dst)
	}
	return dst
}

// handlerBefore reports whether a precedes b in ServeMux.handlers[method].
// Verb patterns always precede verbless patterns; within each group, more
// recently registered handlers (higher seq) precede earlier ones.
func handlerBefore(a, b *handler) bool {
	aVerb := a.pat.Verb() != ""
	bVerb := b.pat.Verb() != ""
	if aVerb != bVerb {
		return aVerb
	}
	return a.seq > b.seq
}

func sortHandlersByPrecedence(hs []*handler) {
	if len(hs) <= 16 {
		// Insertion sort avoids closure overhead for the common small candidate slice.
		for i := 1; i < len(hs); i++ {
			cur := hs[i]
			j := i - 1
			for j >= 0 && handlerBefore(cur, hs[j]) {
				hs[j+1] = hs[j]
				j--
			}
			hs[j+1] = cur
		}
		return
	}
	slices.SortFunc(hs, func(a, b *handler) int {
		if handlerBefore(a, b) {
			return -1
		}
		if handlerBefore(b, a) {
			return 1
		}
		return 0
	})
}
