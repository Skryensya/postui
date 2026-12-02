package main

// Importing a Postman collection (v2.0/v2.1, as Postman exports it) as a suite, and copying a request as curl.
// Folders flatten into names ("Usuarios / Crear"); collection variables become the suite's; Postman's test
// scripts can't run here, so the import keeps the status a script checks when it is the usual
// pm.response.to.have.status(…) and says the rest were left out.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

type pmCollection struct {
	Info struct {
		Name        string `json:"name"`
		Description any    `json:"description"`
		Schema      string `json:"schema"`
	} `json:"info"`
	Item     []pmItem `json:"item"`
	Variable []struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	} `json:"variable"`
	Auth *pmAuth `json:"auth"`
}

type pmItem struct {
	Name    string     `json:"name"`
	Item    []pmItem   `json:"item"`
	Request *pmRequest `json:"request"`
	Event   []struct {
		Listen string `json:"listen"`
		Script struct {
			Exec any `json:"exec"`
		} `json:"script"`
	} `json:"event"`
	Auth *pmAuth `json:"auth"`
}

type pmRequest struct {
	Method string `json:"method"`
	URL    any    `json:"url"`
	Header []struct {
		Key      string `json:"key"`
		Value    string `json:"value"`
		Disabled bool   `json:"disabled"`
	} `json:"header"`
	Body *struct {
		Mode       string `json:"mode"`
		Raw        string `json:"raw"`
		URLEncoded []struct {
			Key, Value string
			Disabled   bool
		} `json:"urlencoded"`
		GraphQL *struct {
			Query     string `json:"query"`
			Variables string `json:"variables"`
		} `json:"graphql"`
	} `json:"body"`
	Auth *pmAuth `json:"auth"`
}

type pmAuth struct {
	Type   string `json:"type"`
	Bearer []struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	} `json:"bearer"`
	Basic []struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	} `json:"basic"`
	APIKey []struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	} `json:"apikey"`
}

var statusScript = regexp.MustCompile(`(?:to\.have\.status|response\.code\)?\.to\.(?:eql|equal))\((\d{3})\)`)

// importPostman reads a collection file and saves it as a new suite (never over an existing one). It says what
// it left out.
func importPostman(path, name string) (*Suite, []string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("no se pudo leer %s: %w", path, err)
	}
	var c pmCollection
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, nil, fmt.Errorf("%s no es JSON válido: %v", path, err)
	}
	if c.Info.Name == "" && len(c.Item) == 0 {
		return nil, nil, fmt.Errorf("%s no parece una colección de Postman (le falta info e item)", path)
	}
	s := &Suite{Name: firstNonEmpty(name, c.Info.Name, "Importada"), Vars: map[string]string{}}
	if d, ok := c.Info.Description.(string); ok {
		s.Description = d
	}
	for _, v := range c.Variable {
		s.Vars[v.Key] = fmt.Sprint(orEmpty(v.Value))
	}
	var notes []string
	scripts := 0
	var walk func(items []pmItem, prefix string, auth *pmAuth)
	walk = func(items []pmItem, prefix string, auth *pmAuth) {
		for _, it := range items {
			a := auth
			if it.Auth != nil {
				a = it.Auth
			}
			if it.Request == nil {
				walk(it.Item, prefix+clean1(it.Name)+" / ", a)
				continue
			}
			pr := it.Request
			if pr.Auth != nil {
				a = pr.Auth
			}
			r := &Request{ID: newID(), Name: prefix + clean1(it.Name), Method: strings.ToUpper(firstNonEmpty(pr.Method, "GET")), URL: pmURL(pr.URL)}
			for _, h := range pr.Header {
				r.Headers = append(r.Headers, Header{Key: h.Key, Value: h.Value, Off: h.Disabled})
			}
			if h, ok := pmAuthHeader(a); ok {
				r.Headers = append(r.Headers, h)
			}
			if pr.Body != nil {
				switch pr.Body.Mode {
				case "raw":
					r.Body = pr.Body.Raw
				case "urlencoded":
					var parts []string
					for _, kv := range pr.Body.URLEncoded {
						if !kv.Disabled {
							parts = append(parts, kv.Key+"="+kv.Value)
						}
					}
					r.Body = strings.Join(parts, "&")
					r.Headers = append(r.Headers, Header{Key: "Content-Type", Value: "application/x-www-form-urlencoded"})
				case "graphql":
					if pr.Body.GraphQL != nil {
						q, _ := json.Marshal(pr.Body.GraphQL.Query)
						vars := strings.TrimSpace(pr.Body.GraphQL.Variables)
						if vars == "" {
							vars = "{}"
						}
						r.Body = fmt.Sprintf(`{"query": %s, "variables": %s}`, q, vars)
					}
				case "formdata", "file":
					notes = append(notes, r.Name+": el body form-data/archivo no se importó")
				}
			}
			for _, ev := range it.Event {
				if ev.Listen != "test" {
					continue
				}
				src := scriptText(ev.Script.Exec)
				if strings.TrimSpace(src) == "" {
					continue
				}
				if m := statusScript.FindStringSubmatch(src); m != nil {
					r.Checks = append(r.Checks, "status == "+m[1])
				}
				scripts++
			}
			s.Requests = append(s.Requests, r)
		}
	}
	walk(c.Item, "", c.Auth)
	if scripts > 0 {
		notes = append(notes, fmt.Sprintf("%d scripts de test de Postman no se pueden ejecutar aquí; se conservó el status que comprueban cuando era el habitual", scripts))
	}
	suites, _ := loadSuites()
	if findSuite(suites, s.Name) != nil {
		s.Name += " (importada)"
	}
	if err := s.save(); err != nil {
		return nil, notes, err
	}
	return s, notes, nil
}

func pmURL(u any) string {
	switch t := u.(type) {
	case string:
		return t
	case map[string]any:
		if raw, ok := t["raw"].(string); ok {
			return raw
		}
	}
	return ""
}

func pmAuthHeader(a *pmAuth) (Header, bool) {
	if a == nil {
		return Header{}, false
	}
	get := func(list []struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	}, k string) string {
		for _, kv := range list {
			if kv.Key == k {
				return fmt.Sprint(orEmpty(kv.Value))
			}
		}
		return ""
	}
	switch a.Type {
	case "bearer":
		return Header{Key: "Authorization", Value: "Bearer " + get(a.Bearer, "token")}, true
	case "basic":
		return Header{Key: "Authorization", Value: "Basic " + basic(get(a.Basic, "username"), get(a.Basic, "password"))}, true
	case "apikey":
		if get(a.APIKey, "in") != "query" {
			return Header{Key: firstNonEmpty(get(a.APIKey, "key"), "X-API-Key"), Value: get(a.APIKey, "value")}, true
		}
	}
	return Header{}, false
}

func scriptText(exec any) string {
	switch t := exec.(type) {
	case string:
		return t
	case []any:
		var lines []string
		for _, l := range t {
			lines = append(lines, fmt.Sprint(l))
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func clean1(s string) string { return strings.Join(strings.Fields(s), " ") }

// curl is the request as a curl command, with the variables filled in, ready to paste in a shell.
func curl(r *Request, vars Vars) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	url, _ := vars.expand(r.URL)
	parts := []string{"curl"}
	if r.Method != "GET" {
		parts = append(parts, "-X", r.Method)
	}
	parts = append(parts, q(url))
	for _, h := range r.Headers {
		if h.Off || strings.TrimSpace(h.Key) == "" {
			continue
		}
		k, _ := vars.expand(h.Key)
		v, _ := vars.expand(h.Value)
		parts = append(parts, "-H", q(k+": "+v))
	}
	if r.Body != "" {
		b, _ := vars.expand(r.Body)
		parts = append(parts, "--data-raw", q(b))
	}
	return strings.Join(parts, " ")
}

// basic is the value of a Basic auth header. With {{variables}} in it, it can't be encoded ahead of time, so it
// uses {{$basic user:password}}, which postui encodes when it sends.
func basic(user, pass string) string {
	if strings.Contains(user+pass, "{{") {
		return "{{$basic " + user + ":" + pass + "}}"
	}
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}
