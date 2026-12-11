package main

import (
	"go/ast"
	"os"
	"path/filepath"
	"testing"
)

func newGraph() *graph {
	return &graph{entities: map[string]entity{}, rels: map[string]relationship{}}
}

func (g *graph) has(t *testing.T, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, ok := g.entities[id]; ok {
			continue
		}
		if _, ok := g.rels[id]; ok {
			continue
		}
		t.Errorf("missing %s", id)
	}
}

func TestInvocationSplitsGlobalAndCommandFlags(t *testing.T) {
	g := newGraph()
	g.invocation("sesh", []string{"-C", "", "list", "-j", "--no-cache"}, nil)
	g.invocation("rex", []string{"--autostart=false", "capture", "-s", "", "--format", "vt", "--trim"}, nil)
	g.has(t,
		"flag:sesh -C", "flag:sesh list -j", "flag:sesh list --no-cache",
		"flag:rex --autostart", "flag:rex capture -s", "flag:rex capture --format", "flag:rex capture --trim",
		"passes:command:rex capture->flag:rex --autostart",
	)
	if v := g.entities["flag:rex capture --format"].Data["value"]; v != "vt" {
		t.Errorf("--format value = %v, want vt", v)
	}
	if _, ok := g.entities["command:rex capture vt"]; ok {
		t.Error("flag value treated as subcommand")
	}
}

const rexFixture = `package rex

import (
	"context"
	_ "embed"
	"encoding/json"
)

//go:embed probe.lua
var probeScript []byte

type Location struct {
	SessionID string ` + "`json:\"session_id\"`" + `
}

type Client struct{}

func (c *Client) read(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return c.exec(ctx, stdin, append([]string{"--autostart=false"}, args...)...)
}

func (c *Client) exec(ctx context.Context, stdin []byte, args ...string) ([]byte, error) { return nil, nil }

func (c *Client) Call(ctx context.Context, method string, args, out any) error {
	_, err := c.exec(ctx, nil, "api", "call", method, "-")
	return err
}

func (c *Client) Whoami(ctx context.Context) (Location, error) {
	var loc Location
	out, _ := c.read(ctx, nil, "whoami", "--json")
	err := json.Unmarshal(out, &loc)
	return loc, err
}

func (c *Client) Focus(ctx context.Context, id string) error {
	var res struct {
		Owner string ` + "`json:\"owner\"`" + `
	}
	return c.Call(ctx, "block.method", map[string]any{"block_id": id, "method": "size"}, &res)
}

func (c *Client) Perform(ctx context.Context, id, action string, args any) error {
	req := map[string]any{"client_id": id, "action": action}
	if args != nil {
		req["args"] = args
	}
	return c.Call(ctx, "client.perform", req, nil)
}

func (c *Client) Probe(ctx context.Context) error {
	_, err := c.read(ctx, probeScript, "do", "-")
	return err
}
`

const luaFixture = `local list, err = rex.call("session.attach_all", { event_scope = "session" })
for _, s in ipairs(list.sessions or {}) do
  local view = rex.call("session.view", { session_id = s.session_id })
  for _, w in ipairs((view or {}).windows or {}) do
    local x = w.focused_block_id
  end
  for i, w in ipairs(view.windows or {}) do labels[w.window_id] = { label = w.label, index = i } end
end
`

func TestScanGoAndLua(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "rex")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"rex.go": rexFixture, "probe.lua": luaFixture} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := newGraph()
	g.scan(loadPkg(root, "internal/rex", "rex"))
	g.scanLua("script:internal/rex/probe.lua", "internal/rex/probe.lua", luaFixture)
	g.has(t,
		"command:rex whoami", "flag:rex whoami --json", "reads:rex whoami .session_id",
		"command:rex api call", "method:block.method", "sends:block.method .block_id",
		"method:block.method size", "reads:block.method size .owner",
		"runs:command:rex do->script:internal/rex/probe.lua",
		"calls:script:internal/rex/probe.lua->method:session.view",
		"sends:session.attach_all .event_scope",
		"reads:session.attach_all .sessions[].session_id",
		"reads:session.view .windows[].focused_block_id",
		"reads:session.view .windows[].label",
		"sends:client.perform .client_id", "sends:client.perform .args",
	)
}

const seshFixture = `package sesh

import (
	"context"
	"encoding/json"

	"github.com/pelletier/go-toml/v2"
	"github.com/rtuszik/sex/internal/execx"
)

type Entry struct {
	Name  string
	Score float64
}

type Config struct {
	Blacklist []string ` + "`toml:\"blacklist\"`" + `
}

type Client struct {
	run execx.Runner
	bin string
}

func (c *Client) List(ctx context.Context, live bool) ([]Entry, error) {
	var args []string
	args = append(args, "list", "-j")
	if live {
		args = append(args, "--no-cache")
	}
	out, err := c.run.Run(ctx, execx.Cmd{Name: c.bin, Args: args})
	if err != nil {
		return nil, err
	}
	var entries []Entry
	return entries, json.Unmarshal(out, &entries)
}

func LoadConfig(b []byte) (Config, error) {
	cfg := Config{}
	return cfg, toml.Unmarshal(b, &cfg)
}
`

func TestExtractSesh(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "sesh")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sesh.go"), []byte(seshFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	out := extract(root, inputs{
		Packages: map[string]string{"internal/sesh": "sesh", "internal/missing": "zoxide"},
		Configs:  map[string]string{"internal/sesh": "sesh.toml"},
	})
	g := newGraph()
	for _, e := range out.Entities {
		g.entities[e.ID] = e
	}
	for _, r := range out.Relationships {
		g.rels[r.ID] = r
	}
	g.has(t,
		"command:sesh list", "flag:sesh list -j", "flag:sesh list --no-cache",
		"reads:sesh list .[].Name", "reads:sesh list .[].Score",
		"config:sesh.toml", "config:sesh.toml .blacklist",
	)
	for i := 1; i < len(out.Entities); i++ {
		if out.Entities[i-1].ID >= out.Entities[i].ID {
			t.Fatalf("entities not sorted at %d", i)
		}
	}
}

func TestKindNamesJSONShapes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "rex")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package rex

import "time"

type list[T any] []T

type inner struct{ A string }

type Shapes struct {
	S  string ` + "`json:\"s\"`" + `
	N  *int ` + "`json:\"n\"`" + `
	B  bool ` + "`json:\"b\"`" + `
	L  []inner ` + "`json:\"l\"`" + `
	G  list[string] ` + "`json:\"g\"`" + `
	M  map[string]any ` + "`json:\"m\"`" + `
	T  time.Time ` + "`json:\"t\"`" + `
	I  interface{} ` + "`json:\"i\"`" + `
	X  inner ` + "`json:\"x\"`" + `
	No string ` + "`json:\"-\"`" + `
}
`
	if err := os.WriteFile(filepath.Join(dir, "shapes.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p := loadPkg(root, "internal/rex", "rex")
	var fs []field
	p.walk(nil, &ast.Ident{Name: "Shapes"}, "", "json", map[string]bool{}, &fs)
	got := map[string]string{}
	for _, f := range fs {
		got[f.path] = f.typ
	}
	want := map[string]string{
		"s": "string", "n": "number", "b": "bool", "l": "list of object", "l[].A": "string",
		"g": "list of string", "m": "object", "t": "time", "i": "any", "x": "object", "x.A": "string",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["No"]; ok {
		t.Error(`json:"-" field listed`)
	}
}
