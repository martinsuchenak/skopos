package qa

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// AnswersInput is what an action carries as answers: a list of answers by
// question id, or free text the server reads against the open questions.
// JSON: an array of {question_id, option, text}, or a string.
type AnswersInput struct {
	Text  string
	Items []AnswerItem
	// Notes are the action's notes (approval notes, review notes): lines
	// in them that answer open questions are recorded as answers; the rest
	// stays notes. Set by the server, not read from JSON.
	Notes string
	// Revision is the plan revision the action approves (a candidate of a
	// plan round): its planner's open set is the one a bare "1) a" answers
	// when several sets are open. Set by the server, not read from JSON.
	Revision string
}

// AnswerItem answers one question by id.
type AnswerItem struct {
	QuestionID string `json:"question_id"`
	Option     string `json:"option,omitempty"`
	Text       string `json:"text,omitempty"`
	// Replaces names the current answer a correction replaces (required to
	// answer an answered question again).
	Replaces string `json:"replaces,omitempty"`
}

func (in *AnswersInput) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		in.Text = s
		return nil
	}
	return json.Unmarshal(b, &in.Items)
}

func (in AnswersInput) MarshalJSON() ([]byte, error) {
	if len(in.Items) > 0 {
		return json.Marshal(in.Items)
	}
	return json.Marshal(in.Text)
}

// Empty reports whether there is nothing to record.
func (in AnswersInput) Empty() bool { return strings.TrimSpace(in.Text) == "" && len(in.Items) == 0 }

// Match says what the server made of one line of free text (or one item):
// a linked answer (QuestionID set) or part of a general answer (General).
type Match struct {
	Line       string `json:"line,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	SetID      string `json:"set_id,omitempty"`
	N          int    `json:"n,omitempty"`
	Option     string `json:"option,omitempty"`
	Replaces   string `json:"replaces,omitempty"`
	General    bool   `json:"general,omitempty"`
	// Asked names whose question it is (Set.Asked) when several sets were
	// open, so a reply can say "solve@claude 1".
	Asked string `json:"asked,omitempty"`
}

var (
	toLabel    = regexp.MustCompile(`^\s*To\s+(.+?)\s*:\s*$`)
	numberLine = regexp.MustCompile(`^\s*(?:([^\s\d][^\s]*)\s+)?(\d+)\s*[.)]\s*(.*)$`)
	answerLine = regexp.MustCompile(`^\s+Answer:\s*(.*)$`)
	optionPick = regexp.MustCompile(`^\(?([a-z])(?:\)|\.|,|:|\s*[—–-](?:\s|$)|$)\s*(.*)$`)
	leadingSep = regexp.MustCompile(`^\s*[—–:,-]\s*`)
)

// matched is the matcher's result: linked answers, general text per set,
// what stays notes (notes mode), and the line-by-line report.
type matched struct {
	answers []Answer // Kind answer: QuestionID, SetID, Option, Text
	general map[string]string
	notes   string
	report  []Match
}

// matchOpts says how matchText reads: notes (lines that answer nothing stay
// notes), the set a bare number answers first (preferred, a set id),
// answered (questions the same action answers by id: not open for the
// text), and lenient (the rules of before: a bare number answers only the
// set in context, and nothing is refused — for replaying history, where
// nobody can be asked and the result must not change).
type matchOpts struct {
	notes     bool
	preferred string
	answered  map[string]bool
	lenient   bool
}

// ErrAmbiguous: a numbered answer line could answer a question of more than
// one open set. Wraps ErrInvalidInput.
var ErrAmbiguous = fmt.Errorf("%w: ambiguous answer", ErrInvalidInput)

// matchText reads free text against the open sets (§3.3):
//
//   - "1) a", "1. b — words", "2) Redis": a linked answer to question n of
//     the set in context (the only open set, or the one a "To <label>:"
//     line or a "<label> 1) a" prefix names; else the preferred set when it
//     has an open question n; else the one open set that has one — two or
//     more = refused, ErrAmbiguous, unless lenient); a letter is an option
//     when that question has one, the rest is the answer's text;
//   - "1. <question text>" followed by "   Answer: …" (the dashboard's
//     rendering) reads the same;
//   - an indented line continues the answer above it;
//   - anything else is a general answer to the set in context (every open
//     set when none is), or in notes mode stays notes.
func matchText(open []Set, text string, o matchOpts) (matched, error) {
	notesMode := o.notes
	m := matched{general: map[string]string{}}
	var ctxSet *Set
	if len(open) == 1 {
		ctxSet = &open[0]
	}
	var preferred *Set
	for i := range open {
		if !o.lenient && o.preferred != "" && open[i].ID == o.preferred {
			preferred = &open[i]
		}
	}
	openN := func(s *Set, n int) *Question {
		if s == nil {
			return nil
		}
		var q *Question
		for j := range s.Questions {
			if s.Questions[j].N == n && s.Questions[j].State == StateOpen && !o.answered[s.Questions[j].ID] {
				q = &s.Questions[j]
			}
		}
		return q
	}
	generalLines := map[string][]string{}
	var noteLines []string
	last := -1 // index in m.answers of the answer an indented line continues
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	byLabel := func(label string) *Set {
		for i := range open {
			if strings.EqualFold(open[i].Asked(), label) || (open[i].Label != "" && strings.EqualFold(open[i].Label, label)) {
				return &open[i]
			}
		}
		return nil
	}
	rest := func(line string) {
		if strings.TrimSpace(line) == "" && len(generalLines) == 0 && len(noteLines) == 0 {
			return
		}
		if notesMode {
			noteLines = append(noteLines, line)
			return
		}
		targets := open
		if ctxSet != nil {
			targets = []Set{*ctxSet}
		}
		for _, s := range targets {
			generalLines[s.ID] = append(generalLines[s.ID], line)
		}
		if strings.TrimSpace(line) != "" {
			m.report = append(m.report, Match{Line: strings.TrimSpace(line), General: true})
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if g := toLabel.FindStringSubmatch(line); g != nil {
			if s := byLabel(g[1]); s != nil {
				ctxSet, last = s, -1
				continue
			}
		}
		if last >= 0 && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && strings.TrimSpace(line) != "" && !answerLine.MatchString(line) {
			m.answers[last].Text = strings.TrimSpace(m.answers[last].Text + " " + strings.TrimSpace(line))
			continue
		}
		g := numberLine.FindStringSubmatch(line)
		if g == nil {
			last = -1
			rest(line)
			continue
		}
		set := ctxSet
		n := atoi(g[2])
		if g[1] != "" {
			set = byLabel(g[1])
		} else if set == nil && !o.lenient {
			set = pickSet(open, preferred, n, openN)
			// Several sets could own the line. As an answer it is refused;
			// in notes, only a line that picks an option one of them has
			// reads as an answer — "1. keep the old endpoint" stays a note.
			if who := askersOf(open, n, openN); set == nil && len(who) > 1 && (!notesMode || picksOption(open, n, strings.TrimSpace(g[3]), openN)) {
				return matched{}, ambiguous(strings.TrimSpace(line), n, who)
			}
		}
		q := openN(set, n)
		if q == nil {
			last = -1
			rest(line)
			continue
		}
		body := strings.TrimSpace(g[3])
		// The dashboard's rendering: "1. <question>" then "   Answer: …".
		if i+1 < len(lines) && answerLine.MatchString(lines[i+1]) && (body == "" || strings.HasPrefix(norm(body), norm(q.Text)[:min(len(norm(q.Text)), 20)])) {
			body = strings.TrimSpace(answerLine.FindStringSubmatch(lines[i+1])[1])
			i++
		} else if norm(body) == norm(q.Text) {
			// The question restated, with no answer on the line.
			last = -1
			rest(line)
			continue
		}
		a := Answer{Kind: KindAnswer, QuestionID: q.ID, SetID: set.ID}
		if o := optionPick.FindStringSubmatch(body); o != nil && len(q.Options) > 0 {
			if idx := int(o[1][0] - 'a'); idx < len(q.Options) {
				a.Option = o[1]
				body = o[2]
				if opt := q.Options[idx]; strings.HasPrefix(strings.ToLower(body), strings.ToLower(opt)) {
					body = body[len(opt):]
				}
				body = leadingSep.ReplaceAllString(body, "")
			}
		}
		a.Text = strings.TrimSpace(body)
		if a.Option == "" && a.Text == "" {
			last = -1
			rest(line)
			continue
		}
		// A later line for the same question wins.
		replacedAt := -1
		for k := range m.answers {
			if m.answers[k].QuestionID == q.ID {
				replacedAt = k
			}
		}
		if replacedAt >= 0 {
			m.answers[replacedAt] = a
			last = replacedAt
		} else {
			m.answers = append(m.answers, a)
			last = len(m.answers) - 1
		}
		mt := Match{Line: strings.TrimSpace(line), QuestionID: q.ID, SetID: set.ID, N: q.N, Option: a.Option}
		if len(open) > 1 {
			mt.Asked = whoAsked(*set)
		}
		m.report = append(m.report, mt)
	}
	for id, ls := range generalLines {
		if t := strings.TrimSpace(strings.Join(ls, "\n")); t != "" {
			m.general[id] = t
		}
	}
	m.notes = strings.TrimSpace(strings.Join(noteLines, "\n"))
	return m, nil
}

// pickSet is the set a bare "n) …" answers when no set is in context: the
// preferred set when it has an open question n, else the only open set that
// has one (nil when none or several do).
func pickSet(open []Set, preferred *Set, n int, openN func(*Set, int) *Question) *Set {
	if openN(preferred, n) != nil {
		return preferred
	}
	var found *Set
	for i := range open {
		if openN(&open[i], n) != nil {
			if found != nil {
				return nil
			}
			found = &open[i]
		}
	}
	return found
}

// picksOption reports whether body starts with an option letter that an
// open question n of some set has ("a", "(b)", "c — words").
func picksOption(open []Set, n int, body string, openN func(*Set, int) *Question) bool {
	o := optionPick.FindStringSubmatch(body)
	if o == nil {
		return false
	}
	idx := int(o[1][0] - 'a')
	for i := range open {
		if q := openN(&open[i], n); q != nil && idx < len(q.Options) {
			return true
		}
	}
	return false
}

// askersOf names the open sets that have an open question n.
func askersOf(open []Set, n int, openN func(*Set, int) *Question) []string {
	var who []string
	for i := range open {
		if openN(&open[i], n) != nil {
			who = append(who, whoAsked(open[i]))
		}
	}
	return who
}

// whoAsked is Set.Asked with a word for a set that names nobody.
func whoAsked(s Set) string {
	if a := s.Asked(); a != "" {
		return a
	}
	if s.Asker == AskerPlanner {
		return "the planner"
	}
	return "the " + s.Asker
}

// ambiguous is the refusal for a numbered line several sets could own: it
// says how to name the set (a "<label> n) …" prefix works only for a label
// without spaces; a "To <label>:" line above always does).
func ambiguous(line string, n int, who []string) error {
	var ways []string
	for _, w := range who {
		if !strings.ContainsAny(w, " \t") {
			ways = append(ways, fmt.Sprintf("“%s %d) …”", w, n))
		}
	}
	ways = append(ways, fmt.Sprintf("a line “To %s:” above it", who[0]))
	return fmt.Errorf("%w: “%s” could answer question %d of %s; say whose question it is: %s",
		ErrAmbiguous, line, n, joinOr(who), strings.Join(ways, " or "))
}

func joinOr(xs []string) string {
	if len(xs) <= 1 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " or " + xs[len(xs)-1]
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
