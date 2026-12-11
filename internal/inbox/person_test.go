package inbox

import (
	"testing"

	"github.com/martinsuchenak/skopos/internal/auth"
)

// The person an item is made for: whose personal preferences its runs get.
func TestPersonFor(t *testing.T) {
	cases := []struct {
		name string
		p    *auth.Principal
		want string
	}{
		{"a key with a person", &auth.Principal{KeyID: "k", Person: "alex"}, "alex"},
		{"a delegate acting for someone", &auth.Principal{KeyID: "k", Person: "bot", OnBehalfOf: "sam"}, "sam"},
		{"the root key, its owner", &auth.Principal{Root: true, Person: "martin"}, "martin"},
		{"a key with no person", &auth.Principal{KeyID: "k"}, ""},
		{"the Slack relay", &auth.Principal{Root: true, KeyID: "slack-relay", Approver: true}, ""},
		{"a schedule", &auth.Principal{Root: true, KeyID: "schedule", OnBehalfOf: "schedule nightly"}, ""},
		{"a run's token", &auth.Principal{KeyID: "run:r", Run: &auth.RunIdentity{ID: "r"}}, ""},
		{"no principal", nil, ""},
	}
	for _, c := range cases {
		if got := personFor(c.p); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
