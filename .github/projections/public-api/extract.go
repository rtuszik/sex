// public-api extractor: cobra tree and JSON fields via a compiled probe; Lua plugin scanned as text.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type request struct {
	Projection struct {
		Definition struct {
			Inputs inputs `json:"inputs"`
		} `json:"definition"`
	} `json:"projection"`
	Inputs     *inputs `json:"inputs"`
	Repository struct {
		Root    string `json:"root"`
		Project string `json:"project"`
	} `json:"repository"`
}

type inputs struct {
	Plugin  string            `json:"plugin"`
	Loaders []string          `json:"loaders"`
	Outputs map[string]string `json:"outputs"`
}

type location struct {
	Line int `json:"line"`
}

type evidence struct {
	Kind     string    `json:"kind"`
	Source   string    `json:"source"`
	Location *location `json:"location,omitempty"`
}

type entity struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Label      string         `json:"label"`
	Confidence string         `json:"confidence,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	Evidence   []evidence     `json:"evidence,omitempty"`
}

type relationship struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	From       string `json:"from"`
	To         string `json:"to"`
	Confidence string `json:"confidence,omitempty"`
}

type extraction struct {
	ProtocolVersion int            `json:"protocolVersion"`
	Schema          string         `json:"schema"`
	Entities        []entity       `json:"entities"`
	Relationships   []relationship `json:"relationships"`
}

type probeFlag struct {
	Name       string `json:"name"`
	Shorthand  string `json:"shorthand"`
	Type       string `json:"type"`
	Default    string `json:"default"`
	Usage      string `json:"usage"`
	Hidden     bool   `json:"hidden"`
	Persistent bool   `json:"persistent"`
}

type probeCommand struct {
	Path    string      `json:"path"`
	Use     string      `json:"use"`
	Aliases []string    `json:"aliases"`
	Short   string      `json:"short"`
	Hidden  bool        `json:"hidden"`
	Flags   []probeFlag `json:"flags"`
}

type probeField struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	OmitEmpty bool   `json:"omitempty"`
}

type probeResult struct {
	Commands []probeCommand          `json:"commands"`
	Types    map[string][]probeField `json:"types"`
}

const modulePath = "github.com/rtuszik/sex"

const probeHead = `package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/rtuszik/sex/internal/cli"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
%s)

type flag struct {
	Name       string ` + "`json:\"name\"`" + `
	Shorthand  string ` + "`json:\"shorthand\"`" + `
	Type       string ` + "`json:\"type\"`" + `
	Default    string ` + "`json:\"default\"`" + `
	Usage      string ` + "`json:\"usage\"`" + `
	Hidden     bool   ` + "`json:\"hidden\"`" + `
	Persistent bool   ` + "`json:\"persistent\"`" + `
}

type command struct {
	Path    string   ` + "`json:\"path\"`" + `
	Use     string   ` + "`json:\"use\"`" + `
	Aliases []string ` + "`json:\"aliases\"`" + `
	Short   string   ` + "`json:\"short\"`" + `
	Hidden  bool     ` + "`json:\"hidden\"`" + `
	Flags   []flag   ` + "`json:\"flags\"`" + `
}

type field struct {
	Name      string ` + "`json:\"name\"`" + `
	Type      string ` + "`json:\"type\"`" + `
	OmitEmpty bool   ` + "`json:\"omitempty\"`" + `
}

var timeType = reflect.TypeOf(time.Time{})

func jsonType(t reflect.Type) string {
	switch {
	case t == timeType:
		return "string (time)"
	case t.Kind() == reflect.Pointer:
		return jsonType(t.Elem()) + " | null"
	case t.Kind() == reflect.String:
		return "string"
	case t.Kind() == reflect.Bool:
		return "boolean"
	case t.Kind() >= reflect.Int && t.Kind() <= reflect.Float64:
		return "number"
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		return "array"
	case t.Kind() == reflect.Map || t.Kind() == reflect.Struct:
		return "object"
	}
	return t.Kind().String()
}

func fields(t reflect.Type) []field {
	var out []field
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if f.Anonymous && tag == "" && f.Type.Kind() == reflect.Struct {
			out = append(out, fields(f.Type)...)
			continue
		}
		if !f.IsExported() || tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		out = append(out, field{Name: name, Type: jsonType(f.Type), OmitEmpty: strings.Contains(","+opts+",", ",omitempty,")})
	}
	return out
}

func collect(set *pflag.FlagSet, persistent bool, out *[]flag) {
	set.VisitAll(func(f *pflag.Flag) {
		*out = append(*out, flag{f.Name, f.Shorthand, f.Value.Type(), f.DefValue, f.Usage, f.Hidden, persistent})
	})
}

func walk(c *cobra.Command, out *[]command) {
	var flags []flag
	collect(c.LocalNonPersistentFlags(), false, &flags)
	collect(c.PersistentFlags(), true, &flags)
	*out = append(*out, command{c.CommandPath(), c.Use, c.Aliases, c.Short, c.Hidden, flags})
	for _, sub := range c.Commands() {
		walk(sub, out)
	}
}

func main() {
	var commands []command
	walk(cli.NewRoot("probe"), &commands)
	types := map[string][]field{}
%s	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"commands": commands, "types": types})
}
`

func fail(err error) {
	_, _ = fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// appTypes lists the struct types internal/app declares, so the probe names only those that exist.
func appTypes(dir string) map[string]bool {
	found := map[string]bool{}
	pkgs, err := parser.ParseDir(token.NewFileSet(), dir, func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		return found
	}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for name, obj := range file.Scope.Objects {
				if spec, ok := obj.Decl.(*ast.TypeSpec); ok {
					if _, isStruct := spec.Type.(*ast.StructType); isStruct {
						found[name] = true
					}
				}
			}
		}
	}
	return found
}

func runProbe(root string, outputs map[string]string) (probeResult, error) {
	var res probeResult
	known := appTypes(filepath.Join(root, "internal", "app"))
	var imports, reflects strings.Builder
	var names []string
	for _, t := range outputs {
		if known[t] {
			names = append(names, t)
		}
	}
	sort.Strings(names)
	if len(names) > 0 {
		imports.WriteString("\t\"" + modulePath + "/internal/app\"\n")
	}
	for _, t := range names {
		fmt.Fprintf(&reflects, "\ttypes[%q] = fields(reflect.TypeOf(app.%s{}))\n", t, t)
	}
	tmp, err := os.MkdirTemp("", "sex-public-api-probe")
	if err != nil {
		return res, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	src := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(src, []byte(fmt.Sprintf(probeHead, imports.String(), reflects.String())), 0o600); err != nil {
		return res, err
	}
	overlay, err := json.Marshal(map[string]any{"Replace": map[string]string{
		filepath.Join(root, "projectionsprobe", "main.go"): src,
	}})
	if err != nil {
		return res, err
	}
	overlayPath := filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(overlayPath, overlay, 0o600); err != nil {
		return res, err
	}
	cmd := exec.Command("go", "run", "-overlay", overlayPath, "./projectionsprobe")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "GOTOOLCHAIN=local", "GOPROXY=off")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return res, fmt.Errorf("probe: %w", err)
	}
	return res, json.Unmarshal(out, &res)
}

var (
	reTopFunc   = regexp.MustCompile(`(?m)^(?:local\s+)?function\s+([\w.:]+)\s*\(`)
	reAction    = regexp.MustCompile(`rex\.action\s*\(?\s*\{`)
	reStrField  = regexp.MustCompile(`(?m)^\s*(name|title|category|keywords)\s*=\s*"([^"]*)"`)
	reArgv      = regexp.MustCompile(`argv\(opts,\s*([^)]*)\)`)
	reArgvTable = regexp.MustCompile(`\{\s*opts\.bin,\s*([^}]*)\}`)
	rePicker    = regexp.MustCompile(`open_picker\(opts,\s*ctx,\s*(?:"[^"]*",\s*)?\{([^}]*)\}\)`)
	reExec      = regexp.MustCompile(`rex\.exec\s*\(?\s*\{\s*\w+,\s*([^}]*)\}`)
	reString    = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	reFlag      = regexp.MustCompile(`"(--[a-z][a-z0-9-]*)"`)
	reOpt       = regexp.MustCompile(`\bopts\.([a-z_]+)`)
	reOptAssign = regexp.MustCompile(`(?m)\bopts\.([a-z_]+)\s*=\s*(.+)$`)
	reRead      = regexp.MustCompile(`\bit\.([a-z_]+)`)
)

// luaFunc is a top-level function: its body runs from its header to the next top-level header.
type luaFunc struct {
	name string
	body string
}

func topFuncs(src string) []luaFunc {
	idx := reTopFunc.FindAllStringSubmatchIndex(src, -1)
	var out []luaFunc
	for i, m := range idx {
		end := len(src)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		out = append(out, luaFunc{name: src[m[2]:m[3]], body: src[m[0]:end]})
	}
	return out
}

// helperUse is what a block uses through the local helpers it calls, transitively.
type helperUse struct {
	flags   map[string]bool
	options map[string]bool
}

func helpers(funcs []luaFunc) func(text string) helperUse {
	calls := map[string][]string{}
	direct := map[string]helperUse{}
	for _, f := range funcs {
		direct[f.name] = helperUse{set(reFlag, f.body), set(reOpt, f.body)}
		for _, g := range funcs {
			if g.name != f.name && strings.Contains(f.body, g.name+"(") {
				calls[f.name] = append(calls[f.name], g.name)
			}
		}
	}
	return func(text string) helperUse {
		use := helperUse{map[string]bool{}, map[string]bool{}}
		seen := map[string]bool{}
		var visit func(string)
		visit = func(name string) {
			if seen[name] {
				return
			}
			seen[name] = true
			for k := range direct[name].flags {
				use.flags[k] = true
			}
			for k := range direct[name].options {
				use.options[k] = true
			}
			for _, c := range calls[name] {
				visit(c)
			}
		}
		for _, f := range funcs {
			if !strings.HasPrefix(f.name, "M.") && regexp.MustCompile(`\b`+regexp.QuoteMeta(f.name)+`\(`).MatchString(text) {
				visit(f.name)
			}
		}
		return use
	}
}

func set(re *regexp.Regexp, s string) map[string]bool {
	out := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		out[m[1]] = true
	}
	return out
}

func literals(s string) []string {
	var out []string
	for _, m := range reString.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// block returns the text of the table that opens at src[open], skipping strings.
func block(src string, open int) string {
	depth := 0
	for i := open; i < len(src); i++ {
		switch src[i] {
		case '"':
			for i++; i < len(src) && src[i] != '"'; i++ {
				if src[i] == '\\' {
					i++
				}
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[open : i+1]
			}
		}
	}
	return src[open:]
}

func lineOf(src string, offset int) int {
	return strings.Count(src[:offset], "\n") + 1
}

type graph struct {
	entities map[string]entity
	rels     map[string]relationship
	commands map[string]probeCommand
}

func (g *graph) add(e entity) {
	if _, ok := g.entities[e.ID]; !ok {
		g.entities[e.ID] = e
	}
}

func (g *graph) link(kind, from, to, confidence string) {
	id := kind + ":" + from + "->" + to
	g.rels[id] = relationship{ID: id, Kind: kind, From: from, To: to, Confidence: confidence}
}

func commandID(path string) string { return "command:" + path }

func flagID(path, name string) string { return "flag:" + path + " --" + name }

// resolveFlag finds where a flag the plugin passes is declared: on the command, or persistent on an ancestor.
func (g *graph) resolveFlag(path, token string) string {
	short := !strings.HasPrefix(token, "--")
	name := strings.TrimLeft(token, "-")
	name, _, _ = strings.Cut(name, "=")
	for p := path; ; {
		if c, ok := g.commands[p]; ok {
			for _, f := range c.Flags {
				if (p == path || f.Persistent) && ((short && f.Shorthand == name) || (!short && f.Name == name)) {
					return flagID(p, f.Name)
				}
			}
		}
		i := strings.LastIndex(p, " ")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	id := "flag:" + path + " " + token
	g.add(entity{ID: id, Kind: "unknown-flag", Label: token, Confidence: "inferred",
		Data: map[string]any{"declared": false, "command": path}})
	return id
}

// invocation is one call of the sex binary from Lua: its command path and the flags it passes.
type invocation struct {
	path  string
	flags []string
	json  bool
}

func (g *graph) parseInvocation(tokens []string, extra map[string]bool) invocation {
	inv := invocation{path: "sex"}
	positional := true
	flags := map[string]bool{}
	for _, t := range tokens {
		if t == "--" {
			break
		}
		if strings.HasPrefix(t, "-") {
			positional = false
			flags[t] = true
			continue
		}
		if positional {
			inv.path += " " + t
		}
	}
	for f := range extra {
		flags[f] = true
	}
	for f := range flags {
		inv.flags = append(inv.flags, f)
		if f == "--json" || f == "-j" {
			inv.json = true
		}
	}
	sort.Strings(inv.flags)
	if _, ok := g.commands[inv.path]; !ok {
		g.add(entity{ID: commandID(inv.path), Kind: "unknown-command", Label: inv.path, Confidence: "inferred",
			Data: map[string]any{"declared": false}})
	}
	return inv
}

func (g *graph) wire(from string, inv invocation, reads []string, outputs map[string]string) {
	g.link("runs", from, commandID(inv.path), "inferred")
	for _, f := range inv.flags {
		g.link("passes", from, g.resolveFlag(inv.path, f), "inferred")
	}
	if !inv.json {
		return
	}
	for _, r := range reads {
		id := "field:" + inv.path + " ." + r
		if _, ok := g.entities[id]; !ok {
			g.add(entity{ID: id, Kind: "unknown-field", Label: r, Confidence: "inferred",
				Data: map[string]any{"declared": false, "command": inv.path, "typed": outputs[inv.path] != ""}})
		}
		g.link("reads", from, id, "inferred")
	}
}

// scanPlugin adds the plugin, its actions and the invocations they make.
func (g *graph) scanPlugin(src, path string, outputs map[string]string) {
	g.add(entity{ID: "plugin", Kind: "plugin", Label: "Rex plugin",
		Data: map[string]any{"path": path}, Evidence: []evidence{{Kind: "file", Source: path}}})
	uses := helpers(topFuncs(src))
	for _, loc := range reAction.FindAllStringIndex(src, -1) {
		text := block(src, loc[1]-1)
		fields := map[string]string{}
		for _, m := range reStrField.FindAllStringSubmatch(text, -1) {
			if _, seen := fields[m[1]]; !seen {
				fields[m[1]] = m[2]
			}
		}
		if fields["name"] == "" {
			continue
		}
		id := "action:" + fields["name"]
		g.add(entity{ID: id, Kind: "action", Label: fields["name"], Confidence: "inferred",
			Data:     map[string]any{"title": fields["title"], "category": fields["category"], "keywords": fields["keywords"]},
			Evidence: []evidence{{Kind: "file", Source: path, Location: &location{Line: lineOf(src, loc[0])}}}})
		g.link("registers", "plugin", id, "inferred")
		use := uses(text)
		var reads []string
		for r := range set(reRead, text) {
			reads = append(reads, r)
		}
		sort.Strings(reads)
		var calls []string
		rest := text
		for _, re := range []*regexp.Regexp{reArgv, rePicker, reArgvTable} {
			for _, m := range re.FindAllStringSubmatch(rest, -1) {
				calls = append(calls, m[1])
			}
			rest = re.ReplaceAllString(rest, "")
		}
		// flags appended outside the call, e.g. argv[#argv + 1] = "--client"
		extra := set(reFlag, rest)
		for f := range use.flags {
			extra[f] = true
		}
		for _, c := range calls {
			g.wire(id, g.parseInvocation(literals(c), extra), reads, outputs)
		}
		for o := range use.options {
			g.link("configures", "option:"+o, id, "inferred")
		}
		for o := range set(reOpt, text) {
			g.link("configures", "option:"+o, id, "inferred")
		}
	}
}

func readFile(root, rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(b), true
}

// luaOptions returns setup options: read by the plugin or loader, with defaults from `opts.x = opts.x or v`.
func luaOptions(sources []string) (map[string]bool, map[string]string) {
	read := map[string]bool{}
	public := map[string]bool{}
	assigned := map[string]bool{}
	defaults := map[string]string{}
	for _, src := range sources {
		for k := range set(reOpt, src) {
			read[k] = true
		}
		for _, m := range reOptAssign.FindAllStringSubmatch(src, -1) {
			name, rhs := m[1], strings.TrimSpace(m[2])
			if def, ok := strings.CutPrefix(rhs, "opts."+name+" or "); ok {
				public[name] = true
				defaults[name] = def
			} else if strings.HasPrefix(rhs, "opts."+name+" or") {
				public[name] = true
			} else if !strings.HasPrefix(rhs, "=") {
				assigned[name] = true
			}
		}
		for _, m := range regexp.MustCompile(`\bopts\.([a-z_]+)\s+or\b`).FindAllStringSubmatch(src, -1) {
			public[m[1]] = true
		}
	}
	for k := range read {
		if !assigned[k] {
			public[k] = true
		}
	}
	return public, defaults
}

func main() {
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		fail(err)
	}
	in := req.Projection.Definition.Inputs
	if req.Inputs != nil && req.Inputs.Plugin != "" {
		in = *req.Inputs
	}
	if in.Plugin == "" || in.Outputs == nil {
		fail(errors.New("definition inputs need plugin and outputs"))
	}
	root := filepath.Join(req.Repository.Root, filepath.FromSlash(req.Repository.Project))
	// overlay keys must match the path go resolves (macOS /var -> /private/var)
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	probe, err := runProbe(root, in.Outputs)
	if err != nil {
		fail(err)
	}
	g := &graph{entities: map[string]entity{}, rels: map[string]relationship{}, commands: map[string]probeCommand{}}
	for _, c := range probe.Commands {
		g.commands[c.Path] = c
	}

	for _, c := range probe.Commands {
		aliases := c.Aliases
		if aliases == nil {
			aliases = []string{}
		}
		g.add(entity{ID: commandID(c.Path), Kind: "command", Label: c.Path,
			Data:     map[string]any{"use": c.Use, "aliases": aliases, "short": c.Short, "hidden": c.Hidden},
			Evidence: []evidence{{Kind: "file", Source: "internal/cli"}}})
		if i := strings.LastIndex(c.Path, " "); i > 0 {
			g.link("subcommand", commandID(c.Path[:i]), commandID(c.Path), "")
		}
		for _, f := range c.Flags {
			label := "--" + f.Name
			if f.Shorthand != "" {
				label += ", -" + f.Shorthand
			}
			id := flagID(c.Path, f.Name)
			g.add(entity{ID: id, Kind: "flag", Label: label,
				Data: map[string]any{"shorthand": f.Shorthand, "type": f.Type, "default": f.Default,
					"usage": f.Usage, "hidden": f.Hidden, "persistent": f.Persistent},
				Evidence: []evidence{{Kind: "file", Source: "internal/cli"}}})
			g.link("declares", commandID(c.Path), id, "")
		}
	}
	for path, typ := range in.Outputs {
		if _, ok := g.commands[path]; !ok {
			continue
		}
		for _, f := range probe.Types[typ] {
			id := "field:" + path + " ." + f.Name
			g.add(entity{ID: id, Kind: "json-field", Label: f.Name,
				Data:     map[string]any{"type": f.Type, "omitempty": f.OmitEmpty, "struct": "app." + typ},
				Evidence: []evidence{{Kind: "file", Source: "internal/app"}}})
			g.link("outputs", commandID(path), id, "")
		}
	}

	var luaSources []string
	if src, ok := readFile(root, in.Plugin); ok {
		luaSources = append(luaSources, src)
		g.scanPlugin(src, in.Plugin, in.Outputs)
	}

	for _, rel := range in.Loaders {
		src, ok := readFile(root, rel)
		if !ok {
			continue
		}
		luaSources = append(luaSources, src)
		g.add(entity{ID: "loader", Kind: "loader", Label: "require(\"sex\").setup", Confidence: "inferred",
			Data: map[string]any{"path": rel}, Evidence: []evidence{{Kind: "file", Source: rel}}})
		for _, m := range reExec.FindAllStringSubmatch(src, -1) {
			g.wire("loader", g.parseInvocation(literals(m[1]), nil), nil, in.Outputs)
		}
		if _, ok := g.entities["plugin"]; ok {
			g.link("loads", "loader", "plugin", "inferred")
		}
		for o := range set(reOpt, src) {
			g.link("configures", "option:"+o, "loader", "inferred")
		}
		break
	}

	public, defaults := luaOptions(luaSources)
	for o := range public {
		data := map[string]any{}
		if d, ok := defaults[o]; ok {
			data["default"] = d
		}
		g.add(entity{ID: "option:" + o, Kind: "option", Label: o, Confidence: "inferred", Data: data})
	}
	for id, r := range g.rels {
		if _, ok := g.entities[r.From]; !ok {
			delete(g.rels, id)
		}
	}

	out := extraction{Schema: "graph/v0", Entities: []entity{}, Relationships: []relationship{}}
	for _, e := range g.entities {
		out.Entities = append(out.Entities, e)
	}
	for _, r := range g.rels {
		out.Relationships = append(out.Relationships, r)
	}
	sort.Slice(out.Entities, func(i, j int) bool { return out.Entities[i].ID < out.Entities[j].ID })
	sort.Slice(out.Relationships, func(i, j int) bool { return out.Relationships[i].ID < out.Relationships[j].ID })
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fail(err)
	}
}
