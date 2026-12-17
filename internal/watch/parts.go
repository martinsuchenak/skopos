package watch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// RecordBudget is the most a watch tool answers in one call. An agent CLI
// refuses a tool result much larger than this (Claude Code: 25k tokens),
// and a refused record leaves the watch working without it, so a record
// over it is answered in parts (Parts).
const RecordBudget = 60_000

// firstParts are put in a cut record's overview before anything else:
// what the watch is asked to act on.
var firstParts = []string{"to_value", "earlier_watches"}

// PartInfo names one part a cut record left out of its overview.
type PartInfo struct {
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
	Pages int    `json:"pages"`
}

// partNote is the overview's note on how to read the rest.
const partNote = "The record is too large for one answer. What fits is here; read each part listed in parts with the same tool and part = its name (page = 2, 3 … for the next pages). Read every part before you judge the item."

// Parts answers a record within RecordBudget. Without part: the whole
// record when it fits, else an overview — the parts that fit (to_value
// and earlier_watches first, then the smallest) plus the list of the
// others. With part: that part's page (from 1), an array cut between
// its elements, anything else (or one element over the budget) cut
// into pieces of its JSON text.
func Parts(v any, part string, page int) (json.RawMessage, error) {
	whole, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	parts, err := splitParts(whole)
	if err != nil {
		return nil, err
	}
	if part == "" {
		if len(whole) <= RecordBudget {
			return whole, nil
		}
		return overview(parts)
	}
	raw, ok := parts[part]
	if !ok {
		return nil, fmt.Errorf("%w: no part %q (the parts: %s)", ErrInvalidInput, part, strings.Join(partNames(parts), ", "))
	}
	pages := pagesOf(raw)
	if page < 1 {
		page = 1
	}
	if page > len(pages) {
		return nil, fmt.Errorf("%w: part %s has %d page(s)", ErrInvalidInput, part, len(pages))
	}
	return json.Marshal(map[string]any{"part": part, "page": page, "pages": len(pages), "value": pages[page-1]})
}

// splitParts flattens a record's top level, with report and period one
// level further down ("report.runs").
func splitParts(whole []byte) (map[string]json.RawMessage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(whole, &top); err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	for k, raw := range top {
		if k == "report" || k == "period" {
			var inner map[string]json.RawMessage
			if json.Unmarshal(raw, &inner) == nil {
				for ik, iraw := range inner {
					out[k+"."+ik] = iraw
				}
				continue
			}
		}
		out[k] = raw
	}
	return out, nil
}

func partNames(parts map[string]json.RawMessage) []string {
	names := make([]string, 0, len(parts))
	for k := range parts {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// overview fits what it can of the record within the budget.
func overview(parts map[string]json.RawMessage) (json.RawMessage, error) {
	order := make([]string, 0, len(parts))
	for _, k := range firstParts {
		if _, ok := parts[k]; ok {
			order = append(order, k)
		}
	}
	rest := partNames(parts)
	sort.SliceStable(rest, func(i, j int) bool { return len(parts[rest[i]]) < len(parts[rest[j]]) })
	for _, k := range rest {
		if k != "to_value" && k != "earlier_watches" {
			order = append(order, k)
		}
	}
	// Room for the note and the list of parts left out.
	room := RecordBudget - len(partNote) - 100*len(parts) - 200
	in := map[string]json.RawMessage{}
	var out []PartInfo
	for _, k := range order {
		raw := parts[k]
		if len(raw)+len(k)+4 <= room {
			in[k] = raw
			room -= len(raw) + len(k) + 4
			continue
		}
		out = append(out, PartInfo{Name: k, Bytes: len(raw), Pages: len(pagesOf(raw))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return json.Marshal(map[string]any{"note": partNote, "record": in, "parts": out})
}

// pagesOf cuts one part into pages within the budget.
func pagesOf(raw json.RawMessage) []json.RawMessage {
	limit := RecordBudget - 200
	if len(raw) <= limit {
		return []json.RawMessage{raw}
	}
	var elems []json.RawMessage
	if json.Unmarshal(raw, &elems) != nil {
		return textPages(raw, limit)
	}
	var pages []json.RawMessage
	var cur []json.RawMessage
	size := 2
	flush := func() {
		if len(cur) > 0 {
			b, _ := json.Marshal(cur)
			pages = append(pages, b)
			cur, size = nil, 2
		}
	}
	for _, e := range elems {
		if len(e)+2 > limit {
			flush()
			pages = append(pages, textPages(e, limit)...)
			continue
		}
		if size+len(e)+1 > limit {
			flush()
		}
		cur = append(cur, e)
		size += len(e) + 1
	}
	flush()
	return pages
}

// textPages cuts JSON text that cannot be cut between elements into
// strings; the pages joined in order are the text. Escaping a string
// grows it (quotes and backslashes double), so a piece is a third of
// the limit.
func textPages(raw json.RawMessage, limit int) []json.RawMessage {
	var c bytes.Buffer
	if json.Compact(&c, raw) == nil {
		raw = c.Bytes()
	}
	step := limit / 3
	var pages []json.RawMessage
	for len(raw) > 0 {
		end := min(step, len(raw))
		for end < len(raw) && !utf8.RuneStart(raw[end]) {
			end--
		}
		b, _ := json.Marshal(map[string]string{"text_piece": string(raw[:end])})
		pages = append(pages, b)
		raw = raw[end:]
	}
	return pages
}
