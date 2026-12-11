// upstream-contract extractor: what sex runs on rex, sesh, zoxide and git, and the fields it sends and reads.
package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type inputs struct {
	// Packages maps a client package directory to the tool it runs.
	Packages map[string]string `json:"packages"`
	// Configs maps a package directory to the config file its Unmarshal target describes.
	Configs map[string]string `json:"configs"`
}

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
	ID   string `json:"id"`
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

type extraction struct {
	ProtocolVersion int            `json:"protocolVersion"`
	Schema          string         `json:"schema"`
	Entities        []entity       `json:"entities"`
	Relationships   []relationship `json:"relationships"`
}

func fail(err error) {
	os.Stderr.WriteString(err.Error() + "\n")
	os.Exit(1)
}

type graph struct {
	entities map[string]entity
	rels     map[string]relationship
}

// add keeps the first entity per ID and merges evidence from later sightings.
func (g *graph) add(e entity) string {
	if old, ok := g.entities[e.ID]; ok {
		for _, ev := range e.Evidence {
			if !hasEvidence(old.Evidence, ev) {
				old.Evidence = append(old.Evidence, ev)
			}
		}
		g.entities[e.ID] = old
		return e.ID
	}
	g.entities[e.ID] = e
	return e.ID
}

func hasEvidence(list []evidence, ev evidence) bool {
	for _, x := range list {
		if x.Source == ev.Source && (x.Location == nil) == (ev.Location == nil) && (x.Location == nil || x.Location.Line == ev.Location.Line) {
			return true
		}
	}
	return false
}

func (g *graph) link(kind, from, to string) {
	id := kind + ":" + from + "->" + to
	g.rels[id] = relationship{ID: id, Kind: kind, From: from, To: to}
}

func at(file string, line int) []evidence {
	return []evidence{{Kind: "file", Source: file, Location: &location{Line: line}}}
}

// field is one key sex sends or reads; path uses "[]" for list elements.
type field struct {
	path string
	typ  string
}

func (g *graph) fields(kind, owner, ownerLabel string, fs []field, ev []evidence) {
	rel := map[string]string{"request-field": "sends", "response-field": "reads", "config-key": "reads"}[kind]
	prefix := map[string]string{"request-field": "sends:", "response-field": "reads:", "config-key": "config:"}[kind]
	for _, f := range fs {
		data := map[string]any{"owner": ownerLabel}
		if f.typ != "" {
			data["type"] = f.typ
		}
		id := g.add(entity{ID: prefix + ownerLabel + " ." + f.path, Kind: kind, Label: f.path, Data: data, Evidence: ev})
		g.link(rel, owner, id)
	}
}

// argv tokens: literals, "" for a value only known at run time.
func (g *graph) invocation(tool string, argv []string, ev []evidence) string {
	toolID := g.add(entity{ID: "tool:" + tool, Kind: "tool", Label: tool})
	cmd := []string{tool}
	started, done := false, false
	type use struct{ name, value string }
	var global, local []use
	for i := 0; i < len(argv); i++ {
		t := argv[i]
		switch {
		case t == "" || t == "-":
			if started {
				done = true
			}
		case strings.HasPrefix(t, "-"):
			name, value, hasValue := strings.Cut(t, "=")
			if !hasValue && i+1 < len(argv) && (argv[i+1] == "" || (started && !strings.HasPrefix(argv[i+1], "-"))) {
				i++
				value = argv[i]
			}
			if started {
				local = append(local, use{name, value})
			} else {
				global = append(global, use{name, value})
			}
		case !done:
			cmd = append(cmd, t)
			started = true
		}
	}
	path := strings.Join(cmd, " ")
	id := g.add(entity{ID: "command:" + path, Kind: "command", Label: path, Data: map[string]any{"tool": tool}, Evidence: ev})
	g.link("provides", toolID, id)
	flag := func(owner, ownerLabel string, u use) {
		data := map[string]any{"owner": ownerLabel}
		if u.value != "" {
			data["value"] = u.value
		}
		fid := g.add(entity{ID: "flag:" + ownerLabel + " " + u.name, Kind: "flag", Label: u.name, Data: data, Evidence: ev})
		g.link("declares", owner, fid)
		g.link("passes", id, fid)
	}
	for _, u := range global {
		flag(toolID, tool, u)
	}
	for _, u := range local {
		flag(id, path, u)
	}
	return id
}

// ---- Go ----

type pkg struct {
	dir    string
	tool   string
	fset   *token.FileSet
	files  map[*ast.File]string
	types  map[string]*ast.TypeSpec
	embeds map[string]string
	funcs  map[string]*ast.FuncDecl
}

func loadPkg(root, dir, tool string) *pkg {
	p := &pkg{dir: dir, tool: tool, fset: token.NewFileSet(), files: map[*ast.File]string{},
		types: map[string]*ast.TypeSpec{}, embeds: map[string]string{}, funcs: map[string]*ast.FuncDecl{}}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return nil
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		rel := path.Join(dir, name)
		f, err := parser.ParseFile(p.fset, filepath.Join(root, filepath.FromSlash(rel)), nil, parser.ParseComments)
		if err != nil {
			continue
		}
		p.files[f] = rel
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				p.funcs[d.Name.Name] = d
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.TypeSpec:
						p.types[s.Name.Name] = s
					case *ast.ValueSpec:
						if d.Doc == nil {
							continue
						}
						for _, c := range d.Doc.List {
							if file, ok := strings.CutPrefix(c.Text, "//go:embed "); ok {
								for _, n := range s.Names {
									p.embeds[n.Name] = path.Join(dir, strings.TrimSpace(file))
								}
							}
						}
					}
				}
			}
		}
	}
	return p
}

func (p *pkg) str(e ast.Expr) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, p.fset, e)
	return b.String()
}

func (p *pkg) where(n ast.Node) []evidence {
	pos := p.fset.Position(n.Pos())
	for f, rel := range p.files {
		if p.fset.File(f.Pos()).Name() == pos.Filename {
			return at(rel, pos.Line)
		}
	}
	return nil
}

func lit(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	return s, err == nil
}

// scope resolves names in one function: local types and variable declarations.
type scope struct {
	types map[string]*ast.TypeSpec
	vars  map[string]ast.Expr // type or composite literal
	adds  map[string][]ast.Expr
	keys  map[string][]ast.Expr // m["k"] = v after creation
}

func (p *pkg) scopeOf(fn *ast.FuncDecl) *scope {
	s := &scope{types: map[string]*ast.TypeSpec{}, vars: map[string]ast.Expr{}, adds: map[string][]ast.Expr{}, keys: map[string][]ast.Expr{}}
	if fn.Body == nil {
		return s
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GenDecl:
			for _, sp := range n.Specs {
				switch sp := sp.(type) {
				case *ast.TypeSpec:
					s.types[sp.Name.Name] = sp
				case *ast.ValueSpec:
					for i, name := range sp.Names {
						if sp.Type != nil {
							s.vars[name.Name] = sp.Type
						} else if i < len(sp.Values) {
							s.vars[name.Name] = sp.Values[i]
						}
					}
				}
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if ix, ok := l.(*ast.IndexExpr); ok && i < len(n.Rhs) {
					if m, ok := ix.X.(*ast.Ident); ok {
						s.keys[m.Name] = append(s.keys[m.Name], &ast.KeyValueExpr{Key: ix.Index, Value: n.Rhs[i]})
					}
				}
				id, ok := l.(*ast.Ident)
				if !ok || i >= len(n.Rhs) {
					continue
				}
				if n.Tok == token.DEFINE {
					if _, seen := s.vars[id.Name]; !seen {
						s.vars[id.Name] = n.Rhs[i]
					}
				}
				if c, ok := n.Rhs[i].(*ast.CallExpr); ok {
					if f, ok := c.Fun.(*ast.Ident); ok && f.Name == "append" && len(c.Args) > 0 {
						if a, ok := c.Args[0].(*ast.Ident); ok && a.Name == id.Name {
							s.adds[id.Name] = append(s.adds[id.Name], c.Args[1:]...)
						}
					}
				}
			}
		}
		return true
	})
	return s
}

func (p *pkg) typeSpec(sc *scope, name string) *ast.TypeSpec {
	if sc != nil {
		if t, ok := sc.types[name]; ok {
			return t
		}
	}
	return p.types[name]
}

// walk lists the keys a type encodes to, under tag ("json" or "toml").
func (p *pkg) walk(sc *scope, t ast.Expr, prefix, tag string, stack map[string]bool, out *[]field) {
	switch t := t.(type) {
	case *ast.StarExpr:
		p.walk(sc, t.X, prefix, tag, stack, out)
	case *ast.ParenExpr:
		p.walk(sc, t.X, prefix, tag, stack, out)
	case *ast.ArrayType:
		p.walk(sc, t.Elt, prefix+"[]", tag, stack, out)
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			if ts := p.typeSpec(sc, id.Name); ts != nil {
				if _, list := ts.Type.(*ast.ArrayType); list {
					p.walk(sc, t.Index, prefix+"[]", tag, stack, out)
					return
				}
			}
		}
		p.walk(sc, t.Index, prefix, tag, stack, out)
	case *ast.Ident:
		ts := p.typeSpec(sc, t.Name)
		if ts == nil || stack[t.Name] {
			return
		}
		stack[t.Name] = true
		p.walk(sc, ts.Type, prefix, tag, stack, out)
		delete(stack, t.Name)
	case *ast.StructType:
		for _, f := range t.Fields.List {
			names := []string{}
			if f.Tag != nil {
				raw, _ := strconv.Unquote(f.Tag.Value)
				if v, ok := reflectTag(raw, tag); ok {
					names = append(names, v)
				}
			}
			if len(names) == 0 {
				if len(f.Names) == 0 {
					p.walk(sc, f.Type, prefix, tag, stack, out)
					continue
				}
				for _, n := range f.Names {
					if ast.IsExported(n.Name) {
						names = append(names, n.Name)
					}
				}
			}
			for _, n := range names {
				if n == "-" {
					continue
				}
				key := strings.TrimPrefix(prefix+"."+n, ".")
				*out = append(*out, field{path: key, typ: p.kind(sc, f.Type, map[string]bool{})})
				p.walk(sc, f.Type, key, tag, stack, out)
			}
		}
	}
}

// kind names the JSON shape of a Go type, so renaming a Go type changes nothing.
func (p *pkg) kind(sc *scope, t ast.Expr, seen map[string]bool) string {
	switch t := t.(type) {
	case *ast.StarExpr:
		return p.kind(sc, t.X, seen)
	case *ast.ParenExpr:
		return p.kind(sc, t.X, seen)
	case *ast.ArrayType:
		return "list of " + p.kind(sc, t.Elt, seen)
	case *ast.MapType, *ast.StructType:
		return "object"
	case *ast.InterfaceType:
		return "any"
	case *ast.SelectorExpr:
		if p.str(t) == "time.Time" {
			return "time"
		}
		return "any"
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			if ts := p.typeSpec(sc, id.Name); ts != nil {
				if _, list := ts.Type.(*ast.ArrayType); list {
					return "list of " + p.kind(sc, t.Index, seen)
				}
			}
		}
		return "object"
	case *ast.Ident:
		switch t.Name {
		case "string":
			return "string"
		case "bool":
			return "bool"
		case "any":
			return "any"
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
			return "number"
		}
		if ts := p.typeSpec(sc, t.Name); ts != nil && !seen[t.Name] {
			seen[t.Name] = true
			return p.kind(sc, ts.Type, seen)
		}
		return "object"
	}
	return "any"
}

func reflectTag(raw, key string) (string, bool) {
	re := regexp.MustCompile(key + `:"([^"]*)"`)
	m := re.FindStringSubmatch(raw)
	if m == nil {
		return "", false
	}
	name, _, _ := strings.Cut(m[1], ",")
	return name, name != ""
}

// valueFields lists the keys of a value sex marshals: a map literal, or a variable of a struct type.
func (p *pkg) valueFields(sc *scope, e ast.Expr, prefix string) (fs []field, sub string) {
	switch e := e.(type) {
	case *ast.Ident:
		if e.Name == "nil" {
			return nil, ""
		}
		if v, ok := sc.vars[e.Name]; ok {
			fs, sub = p.valueFields(sc, v, prefix)
			if extra := sc.keys[e.Name]; len(extra) > 0 {
				more, _ := p.valueFields(sc, &ast.CompositeLit{Type: &ast.MapType{}, Elts: extra}, prefix)
				fs = append(fs, more...)
			}
			return fs, sub
		}
	case *ast.UnaryExpr:
		return p.valueFields(sc, e.X, prefix)
	case *ast.CompositeLit:
		if _, isMap := e.Type.(*ast.MapType); isMap {
			for _, el := range e.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, ok := lit(kv.Key)
				if !ok {
					continue
				}
				key := strings.TrimPrefix(prefix+"."+k, ".")
				fs = append(fs, field{path: key})
				if v, ok := lit(kv.Value); ok && k == "method" && prefix == "" {
					sub = v
				}
				if c, ok := kv.Value.(*ast.CompositeLit); ok {
					more, _ := p.valueFields(sc, c, key)
					fs = append(fs, more...)
				}
			}
			return fs, sub
		}
		if e.Type != nil {
			p.walk(sc, e.Type, prefix, "json", map[string]bool{}, &fs)
		}
	default:
		if e != nil {
			p.walk(sc, e, prefix, "json", map[string]bool{}, &fs)
		}
	}
	return fs, sub
}

// targetFields lists the keys decoded into &v.
func (p *pkg) targetFields(sc *scope, e ast.Expr, tag string) []field {
	u, ok := e.(*ast.UnaryExpr)
	if !ok {
		return nil
	}
	id, ok := u.X.(*ast.Ident)
	if !ok {
		return nil
	}
	v, ok := sc.vars[id.Name]
	if !ok {
		return nil
	}
	if c, ok := v.(*ast.CompositeLit); ok {
		v = c.Type
	}
	var fs []field
	p.walk(sc, v, "", tag, map[string]bool{}, &fs)
	return fs
}

func methodCall(c *ast.CallExpr) (string, bool) {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	if x, ok := sel.X.(*ast.Ident); ok && x.Name == "c" {
		return sel.Sel.Name, true
	}
	return "", false
}

func isVariadicStrings(fn *ast.FuncDecl) string {
	ps := fn.Type.Params.List
	if len(ps) == 0 {
		return ""
	}
	last := ps[len(ps)-1]
	if el, ok := last.Type.(*ast.Ellipsis); ok && len(last.Names) == 1 {
		if id, ok := el.Elt.(*ast.Ident); ok && id.Name == "string" {
			return last.Names[0].Name
		}
	}
	return ""
}

func (p *pkg) literalsIn(n ast.Node) []string {
	var out []string
	ast.Inspect(n, func(n ast.Node) bool {
		if s, ok := lit(asExpr(n)); ok {
			out = append(out, s)
		}
		return true
	})
	return out
}

func asExpr(n ast.Node) ast.Expr {
	e, _ := n.(ast.Expr)
	return e
}

func (p *pkg) argv(sc *scope, args []ast.Expr) []string {
	var out []string
	for _, a := range args {
		if s, ok := lit(a); ok {
			out = append(out, s)
			continue
		}
		if id, ok := a.(*ast.Ident); ok {
			if v, ok := sc.vars[id.Name]; ok {
				if c, ok := v.(*ast.CompositeLit); ok {
					out = append(out, p.argv(sc, c.Elts)...)
				}
				out = append(out, p.argv(sc, sc.adds[id.Name])...)
				continue
			}
		}
		out = append(out, "")
	}
	return out
}

// scan finds every call sex makes through its client in one package.
func (g *graph) scan(p *pkg) {
	// CLI wrappers take `args ...string` and prepend their own literals (rex --autostart=false).
	wrappers := map[string][]string{}
	for name, fn := range p.funcs {
		if isVariadicStrings(fn) != "" && fn.Recv != nil {
			wrappers[name] = p.literalsIn(fn.Body)
		}
	}
	// API calls run `api call <method> -`: through a `run` parameter (call) or a wrapper directly (older Call).
	var apiArgv []string
	callVia := map[string]string{}
	for _, name := range []string{"call", "Call"} {
		fn, ok := p.funcs[name]
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) < 3 {
				return true
			}
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "run" {
				apiArgv = p.argv(&scope{vars: map[string]ast.Expr{}}, c.Args[2:])
			}
			if m, ok := methodCall(c); ok {
				if isWrapperName(m, wrappers) {
					apiArgv = p.argv(&scope{vars: map[string]ast.Expr{}}, c.Args[2:])
					callVia[name] = m
				} else if m == "call" {
					if sel, ok := c.Args[1].(*ast.SelectorExpr); ok {
						callVia[name] = sel.Sel.Name
					}
				}
			}
			return true
		})
	}
	names := make([]string, 0, len(p.funcs))
	for n := range p.funcs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		fn := p.funcs[name]
		if fn.Body == nil || isWrapperName(name, wrappers) || name == "call" || name == "Call" {
			continue
		}
		g.scanFunc(p, fn, wrappers, apiArgv, callVia)
	}
}

func (g *graph) scanFunc(p *pkg, fn *ast.FuncDecl, wrappers map[string][]string, apiArgv []string, callVia map[string]string) {
	sc := p.scopeOf(fn)
	_, isWrapper := wrappers[fn.Name.Name]
	var lastCmd, lastScript string
	api := func(via string, c *ast.CallExpr, method string, args, out ast.Expr) {
		argv := append(append([]string{}, wrappers[via]...), apiArgv...)
		cmd := g.invocation(p.tool, argv, p.where(c))
		reqFields, sub := p.valueFields(sc, args, "")
		mid := g.method(cmd, method, p.where(c))
		g.fields("request-field", mid, method, reqFields, p.where(c))
		owner, ownerLabel := mid, method
		if sub != "" {
			owner, ownerLabel = g.blockMethod(mid, method, sub, p.where(c))
		}
		if out != nil {
			g.fields("response-field", owner, ownerLabel, p.targetFields(sc, out, "json"), p.where(c))
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if m, ok := methodCall(c); ok {
			switch {
			case wrappers[m] != nil || (m != "call" && isWrapperName(m, wrappers)):
				if len(c.Args) < 2 || isWrapper {
					break
				}
				argv := append(append([]string{}, wrappers[m]...), p.argv(sc, c.Args[2:])...)
				lastCmd = g.invocation(p.tool, argv, p.where(c))
				lastScript = ""
				if id, ok := c.Args[1].(*ast.Ident); ok {
					if file, ok := p.embeds[id.Name]; ok {
						lastScript = g.add(entity{ID: "script:" + file, Kind: "script", Label: path.Base(file),
							Data: map[string]any{"path": file}, Evidence: []evidence{{Kind: "file", Source: file}}})
						g.link("runs", lastCmd, lastScript)
					}
				}
			case m == "call" && len(c.Args) == 5:
				if method, ok := lit(c.Args[2]); ok {
					via := ""
					if sel, ok := c.Args[1].(*ast.SelectorExpr); ok {
						via = sel.Sel.Name
					}
					api(via, c, method, c.Args[3], c.Args[4])
				}
			case m == "Call" && len(c.Args) == 4:
				if method, ok := lit(c.Args[1]); ok {
					api(callVia["Call"], c, method, c.Args[2], c.Args[3])
				}
			case m == "Perform" && len(c.Args) == 4:
				if action, ok := lit(c.Args[2]); ok {
					argv := append(append([]string{}, wrappers[callVia["Call"]]...), apiArgv...)
					cmd := g.invocation(p.tool, argv, p.where(c))
					mid := g.method(cmd, "client.perform", p.where(c))
					aid := g.add(entity{ID: "action:" + action, Kind: "client-action", Label: action, Evidence: p.where(c)})
					g.link("performs", mid, aid)
					fs, _ := p.valueFields(sc, c.Args[3], "")
					g.fields("request-field", aid, action, fs, p.where(c))
				}
			}
			return true
		}
		// json.Unmarshal(out, &v) after a CLI call: the fields read from that command's output.
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && len(c.Args) == 2 {
			pkgName, _ := sel.X.(*ast.Ident)
			if pkgName == nil || sel.Sel.Name != "Unmarshal" {
				return true
			}
			tag := pkgName.Name
			if tag == "toml" {
				if file := g.configFile(p.dir); file != "" {
					cid := g.add(entity{ID: "config:" + file, Kind: "config-file", Label: file, Data: map[string]any{"tool": p.tool}})
					g.link("provides", g.add(entity{ID: "tool:" + p.tool, Kind: "tool", Label: p.tool}), cid)
					g.fields("config-key", cid, file, p.targetFields(sc, c.Args[1], "toml"), p.where(c))
				}
				return true
			}
			if tag != "json" || lastCmd == "" {
				return true
			}
			owner, label := lastCmd, g.entities[lastCmd].Label
			if lastScript != "" {
				owner, label = lastScript, g.entities[lastScript].Label
			}
			g.fields("response-field", owner, label, p.targetFields(sc, c.Args[1], "json"), p.where(c))
		}
		return true
	})
	// Commands built as execx.Cmd{Name: ..., Args: ...} outside the wrappers.
	if isWrapper {
		return
	}
	built := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok || p.str(cl.Type) != "execx.Cmd" {
			return true
		}
		tool := p.tool
		var args ast.Expr
		for _, el := range cl.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch p.str(kv.Key) {
			case "Name":
				if s, ok := lit(kv.Value); ok {
					tool = s
				}
			case "Args":
				args = kv.Value
			}
		}
		if args == nil {
			return true
		}
		var argv []string
		if l, ok := args.(*ast.CompositeLit); ok {
			argv = p.argv(sc, l.Elts)
		} else {
			argv = p.argv(sc, []ast.Expr{args})
		}
		lastCmd = g.invocation(tool, argv, p.where(cl))
		built = true
		return true
	})
	// A decode in a function that builds an execx.Cmd belongs to that command.
	if built {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && len(c.Args) == 2 && sel.Sel.Name == "Unmarshal" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "json" {
					g.fields("response-field", lastCmd, g.entities[lastCmd].Label, p.targetFields(sc, c.Args[1], "json"), p.where(c))
				}
			}
			return true
		})
	}
}

func isWrapperName(m string, wrappers map[string][]string) bool {
	_, ok := wrappers[m]
	return ok
}

var configFiles map[string]string

func (g *graph) configFile(dir string) string { return configFiles[dir] }

func (g *graph) method(cmd, name string, ev []evidence) string {
	id := g.add(entity{ID: "method:" + name, Kind: "api-method", Label: name, Evidence: ev})
	g.link("calls", cmd, id)
	return id
}

func (g *graph) blockMethod(mid, method, sub string, ev []evidence) (string, string) {
	label := method + " " + sub
	id := g.add(entity{ID: "method:" + label, Kind: "block-method", Label: sub, Data: map[string]any{"via": method}, Evidence: ev})
	g.link("invokes", mid, id)
	return id, label
}

// ---- Lua ----

var (
	reLuaCall   = regexp.MustCompile(`^\s*(?:local\s+(\w+)(?:\s*,\s*\w+)?\s*=\s*)?rex\.call\("([^"]+)"\s*,\s*(.+)\)\s*$`)
	reLuaFor    = regexp.MustCompile(`for\s+[\w_]+\s*,\s*(\w+)\s+in\s+ipairs\((.+)\)\s+do`)
	reLuaOrNil  = regexp.MustCompile(`\(\s*(\w+(?:\.\w+)*)\s+or\s+\{\}\s*\)`)
	reLuaChain  = regexp.MustCompile(`\b(\w+)((?:\.\w+)+)(\s*=[^=])?`)
	reLuaKey    = regexp.MustCompile(`(\w+)\s*=\s*("[^"]*"|[^,}]+)`)
	reLuaTable  = regexp.MustCompile(`^\s*local\s+(\w+)\s*=\s*(\{.*\})\s*$`)
	reLuaSet    = regexp.MustCompile(`^\s*(\w+)\.(\w+)\s*=\s*"([^"]*)"\s*$`)
	reLuaSetAny = regexp.MustCompile(`^\s*(\w+)\.(\w+)\s*=`)
)

type alias struct{ owner, label, prefix string }

// topKeys returns the top-level keys of a one-line Lua table literal.
func topKeys(table string) map[string]string {
	keys := map[string]string{}
	depth := 0
	var top strings.Builder
	for _, r := range strings.TrimSpace(table) {
		switch r {
		case '{':
			depth++
			if depth == 1 {
				continue
			}
		case '}':
			depth--
		}
		if depth == 1 {
			top.WriteRune(r)
		}
	}
	for _, m := range reLuaKey.FindAllStringSubmatch(top.String(), -1) {
		keys[m[1]] = strings.TrimSpace(m[2])
	}
	return keys
}

func (g *graph) scanLua(script, file string, src string) {
	tables := map[string]map[string]string{}
	aliases := map[string]alias{}
	resolve := func(expr string) (alias, bool) {
		expr = reLuaOrNil.ReplaceAllString(strings.TrimSpace(expr), "$1")
		expr = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(expr), "or {}"))
		parts := strings.Split(expr, ".")
		a, ok := aliases[parts[0]]
		if !ok {
			return alias{}, false
		}
		for _, p := range parts[1:] {
			a.prefix = strings.TrimPrefix(a.prefix+"."+p, ".")
		}
		return a, true
	}
	for i, line := range strings.Split(src, "\n") {
		ev := at(file, i+1)
		code, _, _ := strings.Cut(line, "--")
		if m := reLuaTable.FindStringSubmatch(code); m != nil {
			tables[m[1]] = topKeys(m[2])
		}
		if m := reLuaSet.FindStringSubmatch(code); m != nil {
			if t, ok := tables[m[1]]; ok {
				t[m[2]] = strconv.Quote(m[3])
			}
		} else if m := reLuaSetAny.FindStringSubmatch(code); m != nil {
			if t, ok := tables[m[1]]; ok {
				t[m[2]] = ""
			}
		}
		if m := reLuaFor.FindStringSubmatch(code); m != nil {
			if a, ok := resolve(m[2]); ok {
				g.fields("response-field", a.owner, a.label, []field{{path: a.prefix}}, ev)
				a.prefix += "[]"
				aliases[m[1]] = a
			}
		}
		flat := reLuaOrNil.ReplaceAllString(code, "$1")
		for _, m := range reLuaChain.FindAllStringSubmatch(flat, -1) {
			a, ok := aliases[m[1]]
			if !ok || m[3] != "" {
				continue
			}
			p := a.prefix
			for _, part := range strings.Split(strings.TrimPrefix(m[2], "."), ".") {
				p = strings.TrimPrefix(p+"."+part, ".")
				g.fields("response-field", a.owner, a.label, []field{{path: p}}, ev)
			}
		}
		if m := reLuaCall.FindStringSubmatch(code); m != nil {
			method, arg := m[2], strings.TrimSpace(m[3])
			keys := topKeys(arg)
			if t, ok := tables[arg]; ok {
				keys = t
			}
			mid := g.method(script, method, ev)
			var fs []field
			sub := ""
			for k, v := range keys {
				fs = append(fs, field{path: k})
				if k == "method" {
					sub, _ = strconv.Unquote(v)
				}
			}
			sort.Slice(fs, func(a, b int) bool { return fs[a].path < fs[b].path })
			g.fields("request-field", mid, method, fs, ev)
			owner, label := mid, method
			if sub != "" {
				owner, label = g.blockMethod(mid, method, sub, ev)
			}
			if m[1] != "" {
				aliases[m[1]] = alias{owner: owner, label: label}
			}
			continue
		}
	}
}

func extract(root string, in inputs) extraction {
	configFiles = in.Configs
	g := &graph{entities: map[string]entity{}, rels: map[string]relationship{}}
	dirs := make([]string, 0, len(in.Packages))
	for d := range in.Packages {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		p := loadPkg(root, d, in.Packages[d])
		if p == nil {
			continue
		}
		g.scan(p)
	}
	for id, e := range g.entities {
		if e.Kind != "script" {
			continue
		}
		file, _ := e.Data["path"].(string)
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err == nil {
			g.scanLua(id, file, string(b))
		}
	}

	out := extraction{Schema: "graph/v0", Entities: []entity{}, Relationships: []relationship{}}
	for _, e := range g.entities {
		sort.Slice(e.Evidence, func(i, j int) bool {
			a, b := e.Evidence[i], e.Evidence[j]
			if a.Source != b.Source {
				return a.Source < b.Source
			}
			return a.Location != nil && (b.Location == nil || a.Location.Line < b.Location.Line)
		})
		out.Entities = append(out.Entities, e)
	}
	for _, r := range g.rels {
		out.Relationships = append(out.Relationships, r)
	}
	sort.Slice(out.Entities, func(i, j int) bool { return out.Entities[i].ID < out.Entities[j].ID })
	sort.Slice(out.Relationships, func(i, j int) bool { return out.Relationships[i].ID < out.Relationships[j].ID })
	return out
}

func main() {
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		fail(err)
	}
	in := req.Projection.Definition.Inputs
	if req.Inputs != nil {
		in = *req.Inputs
	}
	root, err := filepath.EvalSymlinks(filepath.Join(req.Repository.Root, req.Repository.Project))
	if err != nil {
		fail(err)
	}
	out := extract(root, in)
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fail(err)
	}
}
