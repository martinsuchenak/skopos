package watch

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPartsSmallRecordIsWhole(t *testing.T) {
	v := map[string]any{"report": map[string]any{"brief": "short"}, "to_value": []string{"p1"}}
	out, err := Parts(v, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(v)
	if !bytes.Equal(out, want) {
		t.Fatalf("got %s, want %s", out, want)
	}
}

func TestPartsLargeRecordComesInParts(t *testing.T) {
	big := strings.Repeat("ž\"x\\", 30_000) // grows when escaped, multi-byte
	var runs []map[string]string
	for i := range 400 {
		runs = append(runs, map[string]string{"id": strings.Repeat("r", 10) + string(rune('a'+i%26)), "summary": strings.Repeat("s", 500)})
	}
	v := map[string]any{
		"report": map[string]any{
			"brief": "the brief",
			"plan":  map[string]string{"text": big},
			"runs":  runs,
		},
		"to_value":        []map[string]string{{"id": "old-proposal"}},
		"earlier_watches": []string{"w1"},
		"settings":        map[string]string{"config": "c"},
	}
	out, err := Parts(v, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > RecordBudget {
		t.Fatalf("overview is %d bytes, over the budget", len(out))
	}
	var ov struct {
		Note   string                     `json:"note"`
		Record map[string]json.RawMessage `json:"record"`
		Parts  []PartInfo                 `json:"parts"`
	}
	if err := json.Unmarshal(out, &ov); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"to_value", "earlier_watches", "settings", "report.brief"} {
		if _, ok := ov.Record[k]; !ok {
			t.Errorf("overview lacks %s: %s", k, out)
		}
	}
	listed := map[string]PartInfo{}
	for _, p := range ov.Parts {
		listed[p.Name] = p
	}
	if listed["report.plan"].Pages < 2 || listed["report.runs"].Pages < 2 {
		t.Fatalf("parts: %+v", ov.Parts)
	}

	whole, _ := json.Marshal(v)
	all, _ := splitParts(whole)
	// The text pieces of plan join into its JSON text.
	var text strings.Builder
	for page := 1; page <= listed["report.plan"].Pages; page++ {
		out, err := Parts(v, "report.plan", page)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > RecordBudget {
			t.Fatalf("plan page %d is %d bytes", page, len(out))
		}
		var p struct {
			Value struct {
				Piece string `json:"text_piece"`
			} `json:"value"`
		}
		if err := json.Unmarshal(out, &p); err != nil {
			t.Fatal(err)
		}
		text.WriteString(p.Value.Piece)
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, all["report.plan"])
	if text.String() != compact.String() {
		t.Fatal("the plan's pieces do not join into the plan")
	}
	// The run pages hold every run once, in order.
	var got []map[string]string
	for page := 1; page <= listed["report.runs"].Pages; page++ {
		out, err := Parts(v, "report.runs", page)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > RecordBudget {
			t.Fatalf("runs page %d is %d bytes", page, len(out))
		}
		var p struct {
			Value []map[string]string `json:"value"`
		}
		if err := json.Unmarshal(out, &p); err != nil {
			t.Fatal(err)
		}
		got = append(got, p.Value...)
	}
	if len(got) != len(runs) || got[399]["id"] != runs[399]["id"] {
		t.Fatalf("runs back: %d", len(got))
	}
	if _, err := Parts(v, "report.nothing", 1); err == nil {
		t.Fatal("an unknown part was answered")
	}
	if _, err := Parts(v, "report.runs", 99); err == nil {
		t.Fatal("a page past the end was answered")
	}
}
