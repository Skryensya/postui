package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func tempHome(t *testing.T) {
	t.Helper()
	t.Setenv("POSTUI_HOME", t.TempDir())
}

// api is a small server: POST /login gives a token, GET /me needs it.
func api(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			b, _ := io.ReadAll(r.Body)
			if r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "need json", 415)
				return
			}
			var in struct{ User string }
			json.Unmarshal(b, &in)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":{"token":"tok-` + in.User + `","items":[{"name":"Ana"},{"name":"Bo"}]}}`))
		case "/me":
			if r.Header.Get("Authorization") != "Bearer tok-ana" {
				http.Error(w, "nope", 401)
				return
			}
			w.Header().Set("X-Id", "42")
			w.Write([]byte(`{"id":42,"name":"Ana"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestChecks(t *testing.T) {
	r := &Result{Status: 201, Millis: 120, Body: `{"data":{"id":7,"tags":["a","b"],"items":[{"n":"x"}]},"ok":true}`,
		Headers: [][2]string{{"Content-Type", "application/json; charset=utf-8"}}}
	cases := map[string]bool{
		"status == 201": true, "status 201": true, "status < 400": true, "status == 200": false, "status>=200": true,
		"time < 500": true, "time < 100": false,
		"body contains \"id\"": true, "body contains nope": false, "body !contains nope": true,
		"header Content-Type contains json": true, "header X-Missing exists": false, "header X-Missing !exists": true,
		"json data.id == 7": true, "json data.id != 7": false, "json data.id > 3": true, "json ok == true": true,
		"json data.tags contains \"a\"": true, "json data.tags contains c": false, "json data.items.0.n == x": true,
		"json data.items[0].n == \"x\"": true, "json data.items.length == 1": true, "json data.nope exists": false,
		"json data.id": true, "nonsense here": false,
	}
	for c, want := range cases {
		res, _ := runChecks([]string{c}, r)
		if len(res) != 1 || res[0].OK != want {
			t.Errorf("%q: got %+v, want ok=%v", c, res, want)
		}
	}
	res, set := runChecks([]string{"# a comment", "set id = data.id", "set ct = header Content-Type", "set tags = data.tags"}, r)
	if len(res) != 3 || set["id"] != "7" || !strings.HasPrefix(set["ct"], "application/json") || set["tags"] != `["a","b"]` {
		t.Fatalf("set: %+v %v", res, set)
	}
}

func TestVars(t *testing.T) {
	t.Setenv("POSTUI_TEST_SECRET", "s3")
	v := Vars{Env: map[string]string{"host": "env.example", "user": "ana"}, Suite: map[string]string{"host": "suite.example", "path": "/x", "pass": "pw"}}
	got, missing := v.expand("https://{{host}}{{ path }}?k={{$env.POSTUI_TEST_SECRET}}&m={{nope}}")
	if got != "https://env.example/x?k=s3&m={{nope}}" || len(missing) != 1 || missing[0] != "nope" {
		t.Fatalf("got %q missing %v", got, missing)
	}
	got, _ = v.expand("Basic {{$basic {{user}}:{{pass}}}}")
	if got != "Basic YW5hOnB3" {
		t.Fatalf("basic: %q", got)
	}
	if u, _ := v.expand("{{$uuid}}"); len(u) != 36 {
		t.Fatalf("uuid %q", u)
	}
}

func TestSuiteRunChainsToken(t *testing.T) {
	tempHome(t)
	srv := api(t)
	s := &Suite{Name: "Auth", Vars: map[string]string{"base": srv.URL}, Requests: []*Request{
		{ID: "a", Name: "Login", Method: "POST", URL: "{{base}}/login", Body: `{"user":"ana"}`,
			Checks: []string{"status == 200", "set token = data.token", "json data.items.1.name == Bo"}},
		{ID: "b", Name: "Me", Method: "GET", URL: "{{base}}/me", Headers: []Header{{Key: "Authorization", Value: "Bearer {{token}}"}, {Key: "X-Off", Value: "1", Off: true}},
			Checks: []string{"status == 200", "json id == 42", "header X-Id == 42"}},
		{ID: "c", Name: "Missing", Method: "GET", URL: "{{base}}/nope", Checks: []string{"status == 200"}},
	}}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	res := runSuite(context.Background(), s, nil, nil)
	if !res[0].passed() || !res[1].passed() || res[2].passed() {
		t.Fatalf("results: %+v\n%+v\n%+v", res[0], res[1], res[2])
	}
	rep := suiteReport(s, res)
	if !strings.Contains(rep, "2 pasaron, 1 fallaron") || !strings.Contains(rep, "llegó: 404") {
		t.Fatal(rep)
	}
}

func TestNetworkErrorInWords(t *testing.T) {
	r := send(context.Background(), &Request{Method: "GET", URL: "http://127.0.0.1:1/x"}, Vars{})
	if !strings.Contains(r.Error, "conexión rechazada") {
		t.Fatalf("%q", r.Error)
	}
	r = send(context.Background(), &Request{Method: "GET", URL: ""}, Vars{})
	if r.Error == "" {
		t.Fatal("empty url should say so")
	}
}

func TestStoreRoundTripAndNeverOverwrite(t *testing.T) {
	tempHome(t)
	a := &Suite{Name: "Pagos API"}
	b := &Suite{Name: "pagos api!"} // same slug: must not overwrite
	a.save()
	b.save()
	if a.slug == b.slug {
		t.Fatalf("same slug %q", a.slug)
	}
	// a hand-edited file without ids or methods still loads
	os.WriteFile(filepath.Join(suitesDir(), "hand.json"), []byte(`{"name":"Á mano","requests":[{"url":"x"},{"url":"y","id":"dup"},{"url":"z","id":"dup"}]}`), 0o600)
	suites, err := loadSuites()
	if err != nil || len(suites) != 3 {
		t.Fatalf("%v %d", err, len(suites))
	}
	h := findSuite(suites, "a mano")
	if h == nil || h.Requests[0].Method != "GET" || h.Requests[0].ID == "" || h.Requests[1].ID == h.Requests[2].ID {
		t.Fatalf("%+v", h)
	}
	if _, r := h.find("2"); r == nil || r.URL != "y" {
		t.Fatal("find by position")
	}
}

func TestImportPostman(t *testing.T) {
	tempHome(t)
	coll := `{
	 "info": {"name": "Tienda", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	 "variable": [{"key": "base_url", "value": "https://api.tienda.dev"}],
	 "auth": {"type": "bearer", "bearer": [{"key": "token", "value": "{{token}}"}]},
	 "item": [
	  {"name": "Productos", "item": [
	   {"name": "Listar", "request": {"method": "GET", "url": {"raw": "{{base_url}}/products?page=1"}},
	    "event": [{"listen": "test", "script": {"exec": ["pm.test('ok', function () {", "  pm.response.to.have.status(200);", "});"]}}]},
	   {"name": "Crear", "request": {"method": "POST", "url": "{{base_url}}/products", "header": [{"key": "X-Trace", "value": "1"}],
	    "body": {"mode": "raw", "raw": "{\"name\": \"x\"}"}}}
	  ]},
	  {"name": "Login", "request": {"method": "POST", "url": "{{base_url}}/login", "auth": {"type": "noauth"},
	   "body": {"mode": "urlencoded", "urlencoded": [{"key": "u", "value": "a"}]}}}
	 ]}`
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(coll), 0o600)
	s, notes, err := importPostman(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Tienda" || len(s.Requests) != 3 || s.Vars["base_url"] != "https://api.tienda.dev" {
		t.Fatalf("%+v", s)
	}
	l := s.Requests[0]
	if l.Name != "Productos / Listar" || len(l.Checks) != 1 || l.Checks[0] != "status == 200" {
		t.Fatalf("listar: %+v", l)
	}
	if len(l.Headers) != 1 || l.Headers[0].Value != "Bearer {{token}}" {
		t.Fatalf("inherited auth: %+v", l.Headers)
	}
	if c := s.Requests[1]; c.Body != `{"name": "x"}` || len(c.Headers) != 2 {
		t.Fatalf("crear: %+v", c)
	}
	if lg := s.Requests[2]; lg.Body != "u=a" || len(lg.Headers) != 1 || lg.Headers[0].Key != "Content-Type" {
		t.Fatalf("login (noauth, urlencoded): %+v", lg)
	}
	if len(notes) != 1 {
		t.Fatalf("notes %v", notes)
	}
	// importing again never overwrites
	s2, _, _ := importPostman(path, "")
	if s2.slug == s.slug {
		t.Fatal("overwrote")
	}
}

func TestCurl(t *testing.T) {
	got := curl(&Request{Method: "POST", URL: "{{b}}/x", Headers: []Header{{Key: "A", Value: "it's"}, {Key: "Off", Value: "1", Off: true}}, Body: `{"a":1}`},
		Vars{Suite: map[string]string{"b": "http://h"}})
	want := `curl -X POST 'http://h/x' -H 'A: it'\''s' --data-raw '{"a":1}'`
	if got != want {
		t.Fatalf("\n%s\n%s", got, want)
	}
}

func TestHeadersAndVarsText(t *testing.T) {
	hs := parseHeaders("Authorization: Bearer {{t}}\n\n# X-Off: 1\nAccept:application/json")
	if len(hs) != 3 || !hs[1].Off || hs[1].Key != "X-Off" || hs[2].Value != "application/json" {
		t.Fatalf("%+v", hs)
	}
	r := &Request{Headers: hs}
	if sectionText(r, secHeaders) != "Authorization: Bearer {{t}}\n# X-Off: 1\nAccept: application/json" {
		t.Fatal(sectionText(r, secHeaders))
	}
	v := parseVars("a = 1\n# c\nb=x=y\nc: 3")
	if v["a"] != "1" || v["b"] != "x=y" || v["c"] != "3" || len(v) != 3 {
		t.Fatalf("%v", v)
	}
}

func TestMask(t *testing.T) {
	if maskVars("Bearer {{token}}") != "Bearer {{token}}" {
		t.Fatal("vars stay readable")
	}
	if got := maskVars("Bearer abcdefghijkl"); got != "Bearer ••••••••ijkl" {
		t.Fatal(got)
	}
}

// Every frame is exactly the window's height × width, at any size, in every state.
func TestScreenIsExact(t *testing.T) {
	tempHome(t)
	srv := api(t)
	s := &Suite{Name: "Una suite con un nombre larguísimo que no cabe", Vars: map[string]string{"base": srv.URL}, Requests: []*Request{
		{ID: "a", Name: "Login\ncon salto", Method: "POST", URL: "{{base}}/login", Body: `{"user":"ana"}`, Checks: []string{"set token = data.token"}},
		{ID: "b", Name: "Me 日本語 \x1b[31mrojo", Method: "DELETE", URL: "{{base}}/me", Headers: []Header{{Key: "Authorization", Value: "Bearer {{token}}"}}},
	}}
	s.save()
	m := newModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.cursor = 1
	m.activateRow(true)
	m.Update(m.sendOpen()().(tea.BatchMsg)[1]())
	if m.resp == nil || m.resp.Status != 200 {
		t.Fatalf("resp %+v", m.resp)
	}
	states := []func(){
		func() {},
		func() { m.focus = fList },
		func() { m.focus = fResp; m.rtab = rHeaders },
		func() { m.rtab = rChecks },
		func() { m.help = true },
		func() { m.help = false; m.openPalette() },
		func() { m.pal = nil; m.picker = &envPicker{} },
		func() { m.picker = nil; m.editSection(secBody) },
		func() { m.commitField(); m.editSection(secURL) },
		func() { m.commitField(); m.cursor = 0; m.focus = fList; m.deleteRow() },
		func() { m.modal = nil; m.runSuite(s) },
		func() { m.run = nil; m.edit = editSuiteVars; m.newArea("a = 1", false) },
		func() { m.edit = editNone; m.openField(editImport, "~/", "x") },
	}
	sizes := [][2]int{{100, 30}, {60, 20}, {40, 12}, {200, 50}, {20, 6}, {72, 19}}
	for si, st := range states {
		st()
		for _, sz := range sizes {
			m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			rows := strings.Split(m.View(), "\n")
			if len(rows) != sz[1] {
				t.Fatalf("state %d size %v: %d rows", si, sz, len(rows))
			}
			for i, r := range rows {
				if w := lipgloss.Width(r); w != sz[0] {
					t.Fatalf("state %d size %v row %d: width %d\n%q", si, sz, i, w, r)
				}
			}
		}
	}
}

func TestTUIDeleteAndUndo(t *testing.T) {
	tempHome(t)
	s := &Suite{Name: "S", Requests: []*Request{{ID: "a", Name: "A", Method: "GET"}, {ID: "b", Name: "B", Method: "GET"}}}
	s.save()
	m := newModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.cursor = 2 // suite header, A, B
	m.deleteRow()
	if got, _ := readSuite(s.path()); len(got.Requests) != 1 || got.Requests[0].ID != "a" {
		t.Fatalf("%+v", got.Requests)
	}
	m.undoDelete()
	if got, _ := readSuite(s.path()); len(got.Requests) != 2 || got.Requests[1].ID != "b" {
		t.Fatalf("undo: %+v", got.Requests)
	}
	// deleting a suite asks, with Cancelar chosen
	m.cursor = 0
	m.deleteRow()
	if m.modal == nil || !m.modal.danger || m.modal.sel != 0 {
		t.Fatal("suite delete must ask")
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if _, err := os.Stat(s.path()); err != nil {
		t.Fatal("enter on Cancelar deleted the suite")
	}
}

// The MCP server, end to end over an in-memory connection.
func TestMCP(t *testing.T) {
	tempHome(t)
	srv := api(t)
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	go func() {
		s := newMCPServer()
		s.Run(ctx, st)
	}()
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		if res.IsError {
			return "ERROR: " + b.String()
		}
		return b.String()
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) < 10 {
		t.Fatalf("tools: %v %d", err, len(tools.Tools))
	}
	call("set_environment", map[string]any{"name": "local", "variables": map[string]any{"base": srv.URL}, "activate": true})
	call("create_suite", map[string]any{"name": "Auth"})
	call("save_request", map[string]any{"suite": "auth", "name": "Login", "method": "post", "url": "{{base}}/login", "body": `{"user":"ana"}`, "checks": []any{"status == 200", "set token = data.token"}})
	call("save_request", map[string]any{"suite": "Auth", "name": "Me", "url": "{{base}}/me", "headers": []any{map[string]any{"key": "Authorization", "value": "Bearer {{token}}"}}, "checks": []any{"json id == 42"}})
	if out := call("run_suite", map[string]any{"suite": "Auth"}); !strings.Contains(out, "2 pasaron, 0 fallaron") {
		t.Fatal(out)
	}
	// the token went to the active environment
	envs, _ := loadEnvs()
	if envs[0].Vars["token"] != "tok-ana" {
		t.Fatalf("env %+v", envs[0].Vars)
	}
	if out := call("run_request", map[string]any{"suite": "Auth", "request": "2"}); !strings.Contains(out, "Status: 200") || !strings.Contains(out, `"name": "Ana"`) {
		t.Fatal(out)
	}
	if out := call("list_environments", nil); strings.Contains(out, "tok-ana") {
		t.Fatal("secret shown: " + out)
	}
	if out := call("get_last_response", map[string]any{"suite": "Auth", "request": "Login"}); !strings.Contains(out, "tok-ana") {
		t.Fatal(out)
	}
	if out := call("delete_suite", map[string]any{"suite": "Auth", "confirm": "auth"}); !strings.HasPrefix(out, "ERROR") {
		t.Fatal("delete without exact confirm: " + out)
	}
	if out := call("list_suites", nil); !strings.Contains(out, "Login") || !strings.Contains(out, "local (activo)") {
		t.Fatal(out)
	}
	if out := call("send_request", map[string]any{"url": srv.URL + "/nope", "checks": []any{"status == 404"}}); !strings.Contains(out, "✓ status == 404") {
		t.Fatal(out)
	}
}
