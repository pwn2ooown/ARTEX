package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// The open-intent backlog cap refuses planner-origin add_intent once the frontier is
// at/over the limit, never blocks human-origin (operator / main-agent) intents, lifts
// the moment the cap is disabled, and is unlimited when no resolver is wired (the zero
// value — so every existing ToolSet construction is unaffected). Feature: queue controls.
func TestIntentCapGatesPlannerOnly(t *testing.T) {
	s := guardTaskStore(t)
	for _, summary := range []string{
		"seeded open exploration direction against the public login form",
		"seeded open exploration direction against the password reset flow",
		"seeded open exploration direction against the file upload endpoint",
	} {
		addGuardNode(t, s, db.KindIntent, map[string]any{"summary": summary}, "open")
	}
	if n, err := s.CountOpenIntents(); err != nil || n != 3 {
		t.Fatalf("seed: open=%d err=%v, want 3", n, err)
	}

	// Planner at/over the cap (limit 3, open 3) is refused and adds nothing.
	planner := NewToolSet(s, "planner")
	planner.SetIntentCap(func() (bool, int) { return true, 3 })
	res := callGuardTool(t, planner.addIntent(), `{"summary":"probe the login form for weak credential handling"}`)
	if !res.IsError || !strings.Contains(res.Flatten(), "backlog cap") {
		t.Fatalf("planner over cap: want a refusal naming the cap, got IsError=%v %q", res.IsError, res.Flatten())
	}
	if n, _ := s.CountOpenIntents(); n != 3 {
		t.Fatalf("a refused planner add must not insert: open=%d, want 3", n)
	}

	// Human-origin add_intent (operator / main-agent chat) is exempt over the same cap.
	human := NewToolSet(s, "human")
	human.SetIntentCap(func() (bool, int) { return true, 3 })
	res = callGuardTool(t, human.addIntent(), `{"summary":"operator-directed review of the admin authorization checks"}`)
	if res.IsError {
		t.Fatalf("human-origin add over cap must be exempt, got error %q", res.Flatten())
	}
	if n, _ := s.CountOpenIntents(); n != 4 {
		t.Fatalf("human add: open=%d, want 4", n)
	}

	// Disabling the cap lets the planner add again (now 4 open, no limit).
	planner.SetIntentCap(func() (bool, int) { return false, 0 })
	res = callGuardTool(t, planner.addIntent(), `{"summary":"enumerate the admin API surface for missing authorization"}`)
	if res.IsError {
		t.Fatalf("cap disabled: planner add should succeed, got %q", res.Flatten())
	}

	// No resolver wired at all = unlimited (the zero value; every pre-existing ToolSet).
	bare := NewToolSet(s, "planner")
	res = callGuardTool(t, bare.addIntent(), `{"summary":"check the file upload endpoint for unrestricted file types"}`)
	if res.IsError {
		t.Fatalf("no cap resolver: planner add should succeed, got %q", res.Flatten())
	}
}

// Under the cap (open < limit) the planner adds normally — the gate only bites at/over
// the limit, so a bounded frontier is never throttled.
func TestIntentCapAllowsPlannerUnderLimit(t *testing.T) {
	s := guardTaskStore(t)
	addGuardNode(t, s, db.KindIntent, map[string]any{"summary": "seeded open direction against the search endpoint"}, "open")

	planner := NewToolSet(s, "planner")
	planner.SetIntentCap(func() (bool, int) { return true, 5 })
	res := callGuardTool(t, planner.addIntent(), `{"summary":"test the search endpoint for reflected injection"}`)
	if res.IsError {
		t.Fatalf("planner under cap (1/5) should succeed, got %q", res.Flatten())
	}
	if n, _ := s.CountOpenIntents(); n != 2 {
		t.Fatalf("under-cap add: open=%d, want 2", n)
	}
}
