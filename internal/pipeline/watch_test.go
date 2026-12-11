package pipeline

import "testing"

func TestNormalizeWatchModes(t *testing.T) {
	for in, want := range map[string]string{"": WatchOff, "Close": WatchClose, "close, outcome": WatchOutcome, "outcome": WatchOutcome,
		"period": "period", "period,close": "close,period", "outcome,period": "close,outcome,period", "off": WatchOff} {
		got, err := normalizeWatch(&WatchSettings{Mode: in})
		if err != nil || got.Mode != want {
			t.Fatalf("%q: %+v %v", in, got, err)
		}
	}
	if _, err := normalizeWatch(&WatchSettings{Mode: "always"}); err == nil {
		t.Fatal("an unknown mode is refused")
	}
	if !(&WatchSettings{Mode: WatchOutcome}).On() || (&WatchSettings{Mode: WatchClose}).OnOutcome() {
		t.Fatal("close,outcome is on at close; close alone not at the outcome")
	}
	if p := (&WatchSettings{Mode: "period"}); !p.OnPeriod() || p.On() {
		t.Fatal("period alone watches weekly, not at close")
	}
}
