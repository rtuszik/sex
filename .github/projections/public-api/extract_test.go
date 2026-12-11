package main

import "testing"

func newGraph(paths ...string) *graph {
	g := &graph{entities: map[string]entity{}, rels: map[string]relationship{}, commands: map[string]probeCommand{}}
	for _, p := range paths {
		g.commands[p] = probeCommand{Path: p}
		g.add(entity{ID: commandID(p), Kind: "command", Label: p})
	}
	return g
}

func TestParseInvocationRemovedChild(t *testing.T) {
	g := newGraph("sex", "sex activity")
	inv := g.parseInvocation([]string{"activity", "pick", "--json"}, nil)
	if inv.path != "sex activity pick" {
		t.Fatalf("path = %q, want %q", inv.path, "sex activity pick")
	}
	if e, ok := g.entities[commandID("sex activity pick")]; !ok || e.Kind != "unknown-command" {
		t.Fatalf("want unknown-command for sex activity pick, got %+v", e)
	}
}

func TestParseInvocationStopsAtFlagsAndSeparator(t *testing.T) {
	g := newGraph("sex", "sex connect")
	inv := g.parseInvocation([]string{"connect", "--print", "value", "--", "target"}, nil)
	if inv.path != "sex connect" {
		t.Fatalf("path = %q, want %q", inv.path, "sex connect")
	}
	if len(inv.flags) != 1 || inv.flags[0] != "--print" {
		t.Fatalf("flags = %v, want [--print]", inv.flags)
	}
	if _, ok := g.entities[commandID("sex connect value")]; ok {
		t.Fatal("flag value treated as subcommand")
	}
}

func TestScanPluginPickerForms(t *testing.T) {
	src := `
rex.action({
    name = "sex_pick",
    run = function(ctx)
        open_picker(opts, ctx, { "pick" })
    end,
})
rex.action({
    name = "sex_activity",
    run = function(ctx)
        open_picker(opts, ctx, "sex activity", { "activity", "pick" })
    end,
})
`
	g := newGraph("sex", "sex pick", "sex activity", "sex activity pick")
	g.scanPlugin(src, "plugin/sex.lua", nil)
	for _, want := range []string{
		"runs:action:sex_pick->command:sex pick",
		"runs:action:sex_activity->command:sex activity pick",
	} {
		if _, ok := g.rels[want]; !ok {
			t.Errorf("missing relationship %s", want)
		}
	}
}
