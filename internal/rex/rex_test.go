package rex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rtuszik/sex/internal/execx"
)

type call struct {
	args  []string
	stdin map[string]any
}

// fake answers each rex invocation with the next canned output.
type fake struct {
	calls   []call
	outputs []string
	errs    []error
}

func (f *fake) Run(_ context.Context, cmd execx.Cmd) ([]byte, error) {
	c := call{args: cmd.Args}
	if len(cmd.Stdin) > 0 && cmd.Stdin[0] == '{' {
		_ = json.Unmarshal(cmd.Stdin, &c.stdin)
	}
	f.calls = append(f.calls, c)
	i := len(f.calls) - 1
	var out string
	var err error
	if i < len(f.outputs) {
		out = f.outputs[i]
	}
	if i < len(f.errs) {
		err = f.errs[i]
	}
	return []byte(out), err
}

func newClient(outputs ...string) (*Client, *fake) {
	f := &fake{outputs: outputs}
	return New(f, "rex"), f
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSessions(t *testing.T) {
	c, f := newClient(`{"sessions":[{"session_id":"session:1","label":"api"}]}`)
	got, err := c.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "session:1" || got[0].Label != "api" {
		t.Fatalf("got %+v", got)
	}
	if strings.Join(f.calls[0].args, " ") != "--autostart=false api call session.list -" {
		t.Fatalf("args %v", f.calls[0].args)
	}
}

func TestAppClientsFiltersApps(t *testing.T) {
	c, _ := newClient(`{"clients":[{"client_id":"client:cli"},{"client_id":"client:x","info":{"kind":"cli"}},{"client_id":"client:app","info":{"kind":"app","name":"Rex","label":"Mac"}}]}`)
	got, err := c.AppClients(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (AppClient{ID: "client:app", Name: "Rex", Label: "Mac"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestCreateRequest(t *testing.T) {
	c, f := newClient(`{"session_id":"session:new","initial_windows":[{"window_id":"window:1"},{"window_id":"window:2"}]}`)
	got, err := c.Create(context.Background(), CreateOpts{Label: "api", Windows: []Window{
		{Cwd: "/src/api", Input: "nvim\n"},
		{Label: "git", Cwd: "/src/api"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != "session:new" || strings.Join(got.WindowIDs, ",") != "window:1,window:2" {
		t.Fatalf("got %+v", got)
	}
	want := `{"initial_windows":[{"layout":{"block":{"flavor":"com.superlogical.terminal.shell","options":{"cwd":"/src/api","initial_input":"nvim\n"}}}},{"layout":{"block":{"flavor":"com.superlogical.terminal.shell","options":{"cwd":"/src/api"}}},"window_label":"git"}],"label":"api"}`
	if gotReq := mustJSON(t, f.calls[0].stdin); gotReq != want {
		t.Fatalf("request\n got %s\nwant %s", gotReq, want)
	}
}

func TestCreatePanes(t *testing.T) {
	c, f := newClient(`{"session_id":"session:new","initial_windows":[{"window_id":"window:1","block_ids":["block:1","block:2","block:3"]}]}`)
	got, err := c.Create(context.Background(), CreateOpts{Windows: []Window{
		{Cwd: "/src", Input: "nvim\n", Panes: []string{"make dev\n", ""}, Layout: "main-vertical"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.BlockIDs) != 1 || strings.Join(got.BlockIDs[0], ",") != "block:1,block:2,block:3" {
		t.Fatalf("got %+v", got)
	}
	shell := func(input string) string {
		if input != "" {
			input = `,"initial_input":"` + input + `"`
		}
		return `{"block":{"flavor":"com.superlogical.terminal.shell","options":{"cwd":"/src"` + input + `}}}`
	}
	want := `{"initial_windows":[{"layout":{"split":{"after":{"split":{"after":` + shell("") + `,"before":` + shell(`make dev\n`) +
		`,"direction":"vertical","ratio":0.5}},"before":` + shell(`nvim\n`) + `,"direction":"horizontal","ratio":0.5}}}],"label":""}`
	if gotReq := mustJSON(t, f.calls[0].stdin); gotReq != want {
		t.Fatalf("request\n got %s\nwant %s", gotReq, want)
	}
}

// shape prints a layout as h(...) and v(...) groups of pane cwds.
func shape(n node) string {
	if n.Block != nil {
		return n.Block.Options.Cwd
	}
	return n.Split.Direction[:1] + "(" + shape(n.Split.Before) + " " + shape(n.Split.After) + ")"
}

func TestArrange(t *testing.T) {
	panes := func(n int) []node {
		var out []node
		for i := range n {
			out = append(out, terminal(string(rune('a'+i)), ""))
		}
		return out
	}
	tests := []struct {
		layout string
		n      int
		want   string
	}{
		{"", 1, "a"},
		{"", 3, "h(a h(b c))"},
		{"even-horizontal", 2, "h(a b)"},
		{"even-vertical", 3, "v(a v(b c))"},
		{"main-vertical", 1, "a"},
		{"main-vertical", 3, "h(a v(b c))"},
		{"main-horizontal", 3, "v(a h(b c))"},
		{"tiled", 1, "a"},
		{"tiled", 2, "v(a b)"},
		{"tiled", 3, "v(h(a b) c)"},
		{"tiled", 4, "v(h(a b) h(c d))"},
		{"tiled", 5, "v(h(a b) v(h(c d) e))"},
	}
	for _, tt := range tests {
		if got := shape(arrange(panes(tt.n), tt.layout)); got != tt.want {
			t.Errorf("%s/%d: got %s, want %s", tt.layout, tt.n, got, tt.want)
		}
	}
	if got := arrange(panes(3), "even-vertical").Split.Ratio; got != 1.0/3 {
		t.Errorf("ratio %v", got)
	}
	if !ValidLayout("") || !ValidLayout("tiled") || ValidLayout("3d4f,80x24,0,0") {
		t.Error("ValidLayout")
	}
}

func TestSimpleCalls(t *testing.T) {
	ctx := context.Background()
	c, f := newClient("{}", "{}", "{}", "{}")
	if err := c.FocusWindow(ctx, "session:1", "window:1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Destroy(ctx, "session:1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Select(ctx, "client:1", "session:1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Perform(ctx, "client:1", "noop", nil); err != nil {
		t.Fatal(err)
	}
	wants := []string{
		`api call session.focus_window - {"session_id":"session:1","window_id":"window:1"}`,
		`api call session.destroy - {"session_id":"session:1"}`,
		`api call client.perform - {"action":"session.select","args":{"session_id":"session:1"},"client_id":"client:1"}`,
		`api call client.perform - {"action":"noop","client_id":"client:1"}`,
	}
	for i, want := range wants {
		got := strings.Join(f.calls[i].args, " ") + " " + mustJSON(t, f.calls[i].stdin)
		if got != want {
			t.Fatalf("call %d\n got %s\nwant %s", i, got, want)
		}
	}
}

func TestCapture(t *testing.T) {
	c, f := newClient("screen\n")
	got, err := c.Capture(context.Background(), "session:1", "block:1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "screen\n" || strings.Join(f.calls[0].args, " ") != "--autostart=false capture -s session:1 -b block:1 --format vt --trim" {
		t.Fatalf("got %q, args %v", got, f.calls[0].args)
	}
}

func TestSnapshot(t *testing.T) {
	c, f := newClient(`{"sessions":[{"session_id":"session:1","label":"a","block_id":"block:1","first_window_id":"window:1","cwd":"/a","shown_at":"2026-10-25T21:18:11.424871+01:00"},{"session_id":"session:2","label":"b"}]}`)
	got, err := c.Snapshot(context.Background(), "client:1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Cwd != "/a" || got[0].ShownAt.IsZero() || !got[1].ShownAt.IsZero() {
		t.Fatalf("got %+v", got)
	}
	if strings.Join(f.calls[0].args, " ") != `--autostart=false do - --args {"client":"client:1"}` {
		t.Fatalf("args %v", f.calls[0].args)
	}
}

func TestByRecent(t *testing.T) {
	now := time.Now()
	in := []Snapshot{{ID: "old", ShownAt: now.Add(-time.Hour)}, {ID: "none"}, {ID: "new", ShownAt: now}, {ID: "none2"}}
	got := ByRecent(in)
	var ids []string
	for _, s := range got {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "new,old,none,none2" || in[0].ID != "old" {
		t.Fatalf("got %v", ids)
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	refused := &execx.Error{Stderr: `Error: stream response "control-1" failed: Rex.app is not accepting actions. Turn on Remote Control in its Settings under Rex Server. (status=403 code=refused)`}
	f := &fake{errs: []error{refused}}
	c := New(f, "rex")
	err := c.Select(ctx, "client:1", "session:1")
	if !IsRemoteControlOff(err) {
		t.Fatalf("err = %v, want refused", err)
	}
	if want := "rex: Rex.app is not accepting actions. Turn on Remote Control in its Settings under Rex Server. (status=403 code=refused)"; err.Error() != want {
		t.Fatalf("message %q", err.Error())
	}

	plain := errors.New("exec: not found")
	c = New(&fake{errs: []error{plain}}, "rex")
	if _, err := c.Sessions(ctx); !errors.Is(err, plain) || IsCode(err, "refused") {
		t.Fatalf("err = %v", err)
	}

	c = New(&fake{errs: []error{&execx.Error{Stderr: "Error: boom"}}}, "rex")
	if _, err := c.Sessions(ctx); err == nil || err.Error() != "rex: boom" || !IsCode(err, "") {
		t.Fatalf("err = %v", err)
	}

	for _, out := range []string{"not json"} {
		c, _ = newClient(out, out, out, out)
		if _, err := c.Sessions(ctx); err == nil {
			t.Fatal("want decode error")
		}
		if _, err := c.Snapshot(ctx, ""); err == nil {
			t.Fatal("want decode error")
		}
	}
	c = New(&fake{errs: []error{plain, plain, plain, plain}}, "rex")
	if _, err := c.Snapshot(ctx, ""); err == nil {
		t.Fatal("want error")
	}
	if _, err := c.AppClients(ctx); err == nil {
		t.Fatal("want error")
	}
	if _, err := c.Create(ctx, CreateOpts{}); err == nil {
		t.Fatal("want error")
	}
	if err := c.Call(ctx, "x", func() {}, nil); err == nil {
		t.Fatal("want marshal error")
	}
}

func TestFindBin(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_BIN_DIR", dir)
	if got := FindBin(); got != bin {
		t.Fatalf("got %s, want %s", got, bin)
	}
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("PATH", dir)
	if got := FindBin(); got != bin {
		t.Fatalf("got %s, want %s", got, bin)
	}
	t.Setenv("PATH", "")
	t.Setenv("HOME", t.TempDir())
	if got := FindBin(); got != "rex" {
		t.Fatalf("got %s, want rex", got)
	}
}

func TestBlockOwner(t *testing.T) {
	c, f := newClient(`{"columns":80,"owner":"client:app"}`)
	got, err := c.BlockOwner(context.Background(), "session:1", "block:1")
	if err != nil || got != "client:app" {
		t.Fatalf("got %q, err %v", got, err)
	}
	want := `--autostart=false api call block.method - {"args":{},"block_id":"block:1","method":"size","session_id":"session:1"}`
	if got := strings.Join(f.calls[0].args, " ") + " " + mustJSON(t, f.calls[0].stdin); got != want {
		t.Fatalf("call\n got %s\nwant %s", got, want)
	}
	c = New(&fake{errs: []error{errors.New("down")}}, "rex")
	if _, err := c.BlockOwner(context.Background(), "s", "b"); err == nil {
		t.Fatal("want error")
	}
}

func TestWhoami(t *testing.T) {
	c, f := newClient(`{"session_id":"session:1","window_id":"window:1","block_id":"block:1","api_revision":24}`)
	got, err := c.Whoami(context.Background())
	if err != nil || got != (Location{SessionID: "session:1", WindowID: "window:1", BlockID: "block:1"}) {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if got := strings.Join(f.calls[0].args, " "); got != "--autostart=false whoami --json" {
		t.Fatalf("args %s", got)
	}
	if _, err := New(&fake{outputs: []string{"nope"}}, "rex").Whoami(context.Background()); err == nil || !strings.Contains(err.Error(), "decoding whoami") {
		t.Fatalf("err %v", err)
	}
	if _, err := New(&fake{errs: []error{errors.New("down")}}, "rex").Whoami(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestMutatingCallsMayAutostart(t *testing.T) {
	c, f := newClient("{}")
	if err := c.Destroy(context.Background(), "session:1"); err != nil {
		t.Fatal(err)
	}
	if f.calls[0].args[0] == "--autostart=false" {
		t.Fatal("destroy must not disable autostart")
	}
}

func TestIsUnreachable(t *testing.T) {
	err := exec.Command("sh", "-c", "exit 4").Run()
	wrapped := wrap(&execx.Error{Stderr: "Error: no Rex server is running at /x.sock, and autostart is disabled", Err: err})
	if !IsUnreachable(wrapped) {
		t.Fatalf("want unreachable: %#v", wrapped)
	}
	other := wrap(&execx.Error{Stderr: "Error: boom", Err: exec.Command("sh", "-c", "exit 1").Run()})
	if IsUnreachable(other) || IsUnreachable(errors.New("plain")) {
		t.Fatal("only exit status 4 is unreachable")
	}
}

func TestPluginInfo(t *testing.T) {
	c, f := newClient(`{"bin":"/bin/sex","version":"v0.2.0"}`)
	info, err := c.PluginInfo(context.Background())
	if err != nil || info.Version != "v0.2.0" || info.Bin != "/bin/sex" {
		t.Fatalf("info %+v, err %v", info, err)
	}
	if strings.Join(f.calls[0].args, " ") != "--autostart=false do sex_version" {
		t.Fatalf("args %v", f.calls[0].args)
	}
	c, _ = newClient("nope")
	if _, err := c.PluginInfo(context.Background()); err == nil {
		t.Fatal("want decode error")
	}
	c = New(&fake{errs: []error{errors.New("no action")}}, "rex")
	if _, err := c.PluginInfo(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestActivityCalls(t *testing.T) {
	c, f := newClient(`{"entries":[{"session_id":"session:1","window_index":2,"block_id":"block:1","records":[{"state":"working","updated_at":"2026-10-31T16:19:09+01:00"}]}]}`, "{}", "{}")
	got, err := c.Activity(context.Background())
	if err != nil || len(got) != 1 || got[0].WindowPos != 2 || got[0].Records[0].State != "working" {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if f.calls[0].args[0] != "--autostart=false" {
		t.Fatalf("args %v", f.calls[0].args)
	}
	if err := c.FocusBlock(context.Background(), "session:1", "block:1"); err != nil {
		t.Fatal(err)
	}
	if err := c.SelectWindow(context.Background(), "client:1", "session:1", "window:1"); err != nil {
		t.Fatal(err)
	}
	want := `api call client.perform - {"action":"session.select","args":{"session_id":"session:1","window_id":"window:1"},"client_id":"client:1"}`
	if got := strings.Join(f.calls[2].args, " ") + " " + mustJSON(t, f.calls[2].stdin); got != want {
		t.Fatalf("got %s", got)
	}
	c, _ = newClient("nope")
	if _, err := c.Activity(context.Background()); err == nil {
		t.Fatal("want decode error")
	}
	c = New(&fake{errs: []error{errors.New("down")}}, "rex")
	if _, err := c.Activity(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

// Lua encodes an empty table as an object, as rex do returns with no activity or sessions.
func TestEmptyLuaLists(t *testing.T) {
	c, _ := newClient(`{"entries":{}}`)
	if got, err := c.Activity(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	c, _ = newClient(`{"sessions":{}}`)
	if got, err := c.Snapshot(context.Background(), ""); err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	c, _ = newClient(`{"entries":{"a":1}}`)
	if _, err := c.Activity(context.Background()); err == nil {
		t.Fatal("want decode error")
	}
}
