package rules

import (
	"reflect"
	"testing"
)

func TestChainMatchRulesAttribution(t *testing.T) {
	c, err := NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save([]Rule{{ID: "user-rule", Enabled: true, Type: TypeHighlight,
		Match: Match{Host: "*.example.com", Path: `^/api/`, Methods: []string{"GET"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveSubRules([]Rule{{ID: "one-0", Enabled: true, Type: TypeHostBlock,
		Match: Match{Host: "blocked.example"}}}); err != nil {
		t.Fatal(err)
	}
	got := c.MatchRules("www.example.com", "/api/items", "GET")
	if !reflect.DeepEqual(got, []string{"user-rule"}) {
		t.Fatalf("user match=%v", got)
	}
	got = c.MatchRules("blocked.example", "/", "GET")
	if !reflect.DeepEqual(got, []string{"sub-one-0"}) {
		t.Fatalf("sub match=%v", got)
	}
	if got := c.MatchRules("www.example.com", "/other", "GET"); len(got) != 0 {
		t.Fatalf("path mismatch=%v", got)
	}
	if got := c.MatchRules("www.example.com", "/api/items", "POST"); len(got) != 0 {
		t.Fatalf("method mismatch=%v", got)
	}
}
