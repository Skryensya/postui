package main

// Checks are what Postman does with test scripts, in one line each, so they read at a glance and Claude can write
// them without a JavaScript sandbox:
//
//	status == 200            status < 400          status 201
//	time < 500               (milliseconds)
//	body contains texto
//	header Content-Type contains json              header X-Id exists
//	json data.id exists      json data.items.0.name == "Ana"      json total > 3      json tags contains "a"
//	set token = data.token   (takes a JSON path; also "set id = header X-Id")
//
// A line that starts with # is a comment and is skipped.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type CheckResult struct {
	Check string `json:"check"`
	OK    bool   `json:"ok"`
	Got   string `json:"got,omitempty"` // what the response had, when it failed
	Note  string `json:"note,omitempty"`
}

func runChecks(checks []string, r *Result) ([]CheckResult, map[string]string) {
	var out []CheckResult
	set := map[string]string{}
	var doc any
	docOK := false
	parse := func() bool {
		if !docOK {
			docOK = json.Unmarshal([]byte(r.Body), &doc) == nil
		}
		return docOK
	}
	for _, line := range checks {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		res := CheckResult{Check: line}
		n := strings.IndexFunc(line, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') })
		if n < 0 {
			n = len(line)
		}
		kind := strings.ToLower(line[:n]) // "status>=200" reads like "status >= 200"
		rest := strings.TrimSpace(line[n:])
		switch kind {
		case "status":
			op, want := splitOp(rest)
			res.Got = strconv.Itoa(r.Status)
			res.OK, res.Note = compare(float64(r.Status), true, op, want)
		case "time":
			op, want := splitOp(rest)
			res.Got = fmt.Sprint(r.Millis)
			res.OK, res.Note = compare(float64(r.Millis), true, op, want)
		case "body":
			op, want := splitOp(rest)
			if op != "contains" && op != "!contains" {
				res.Note = `usa "body contains <texto>"`
				break
			}
			has := strings.Contains(r.Body, unquote(want))
			res.OK = has == (op == "contains")
			if !res.OK {
				res.Got = short(r.Body)
			}
		case "header":
			if rest == "" {
				res.Note = "falta el nombre del header"
				break
			}
			name, more, _ := strings.Cut(rest, " ")
			val, ok := r.header(name)
			op, want := splitOp(strings.TrimSpace(more))
			res.Got = val
			if !ok {
				res.Got = "(no está)"
			}
			res.OK, res.Note = compareAny(val, ok, op, want)
		case "json":
			if !parse() {
				res.Note = "la respuesta no es JSON"
				res.Got = short(r.Body)
				break
			}
			path, more, _ := strings.Cut(rest, " ")
			val, ok := jsonPath(doc, path)
			op, want := splitOp(strings.TrimSpace(more))
			res.Got = jsonText(val, ok)
			res.OK, res.Note = compareAny(val, ok, op, want)
		case "set":
			name, src, found := strings.Cut(rest, "=")
			name, src = strings.TrimSpace(name), strings.TrimSpace(src)
			if !found || name == "" || src == "" {
				res.Note = `usa "set nombre = ruta.json" o "set nombre = header X-Algo"`
				break
			}
			var val string
			var ok bool
			if h, isHeader := strings.CutPrefix(src, "header "); isHeader {
				val, ok = r.header(strings.TrimSpace(h))
			} else {
				src = strings.TrimSpace(strings.TrimPrefix(src, "json "))
				if parse() {
					var v any
					v, ok = jsonPath(doc, src)
					if ok {
						if s, isStr := v.(string); isStr {
							val = s
						} else {
							b, _ := json.Marshal(v)
							val = string(b)
						}
					}
				}
			}
			res.OK = ok
			if ok {
				set[name] = val
				res.Got = short(val)
			} else {
				res.Note = "no se encontró " + src
			}
		default:
			res.Note = "no se entiende; empieza con status, time, body, header, json o set"
		}
		out = append(out, res)
	}
	if len(set) == 0 {
		set = nil
	}
	return out, set
}

var ops = []string{"==", "!=", ">=", "<=", ">", "<", "!contains", "contains", "!exists", "exists"}

// splitOp reads "== 200", "contains x", "exists"; a bare value means ==.
func splitOp(s string) (string, string) {
	s = strings.TrimSpace(s)
	for _, op := range ops {
		if s == op || strings.HasPrefix(s, op+" ") || (len(op) <= 2 && strings.HasPrefix(s, op) && !strings.ContainsAny(op, "abcdefghijklmnopqrstuvwxyz")) {
			return op, strings.TrimSpace(strings.TrimPrefix(s, op))
		}
	}
	if s == "" {
		return "exists", ""
	}
	return "==", s
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

func compare(got float64, ok bool, op, want string) (bool, string) {
	return compareAny(got, ok, op, want)
}

// compareAny compares a value from the response with the text of a check.
func compareAny(got any, ok bool, op, want string) (bool, string) {
	switch op {
	case "exists":
		return ok, ""
	case "!exists":
		return !ok, ""
	}
	if !ok {
		return false, "no existe"
	}
	w := unquote(want)
	switch op {
	case "contains", "!contains":
		has := false
		switch g := got.(type) {
		case []any:
			for _, it := range g {
				if jsonText(it, true) == w || fmt.Sprint(it) == w {
					has = true
				}
			}
		default:
			has = strings.Contains(textOf(got), w)
		}
		return has == (op == "contains"), ""
	case ">", "<", ">=", "<=":
		g, err1 := strconv.ParseFloat(textOf(got), 64)
		n, err2 := strconv.ParseFloat(w, 64)
		if err1 != nil || err2 != nil {
			return false, "compara números"
		}
		switch op {
		case ">":
			return g > n, ""
		case "<":
			return g < n, ""
		case ">=":
			return g >= n, ""
		}
		return g <= n, ""
	case "==", "!=":
		eq := textOf(got) == w
		if gf, err := strconv.ParseFloat(textOf(got), 64); err == nil {
			if wf, err := strconv.ParseFloat(w, 64); err == nil {
				eq = gf == wf
			}
		}
		return eq == (op == "=="), ""
	}
	return false, "operador desconocido"
}

// textOf is a value as compared: strings as they are, everything else as JSON.
func textOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case nil:
		return "null"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonText(v any, ok bool) string {
	if !ok {
		return "(no existe)"
	}
	b, _ := json.Marshal(v)
	return short(string(b))
}

// jsonPath walks "data.items.0.name" (also "data.items[0].name", and "$" or "" for the whole document).
func jsonPath(doc any, path string) (any, bool) {
	path = strings.TrimPrefix(strings.TrimPrefix(path, "$"), ".")
	path = strings.NewReplacer("[", ".", "]", "").Replace(path)
	cur := doc
	if path == "" {
		return cur, true
	}
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			continue
		}
		switch c := cur.(type) {
		case map[string]any:
			v, ok := c[part]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			if part == "length" {
				return float64(len(c)), true
			}
			i, err := strconv.Atoi(part)
			if i < 0 {
				i += len(c)
			}
			if err != nil || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

func jsonIndent(buf *bytes.Buffer, b []byte) error { return json.Indent(buf, b, "", "  ") }
