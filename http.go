package main

// Sending a request: {{variables}} are filled in (built-ins, then the environment, then the suite), the request
// goes out, and the response comes back with its time and size. Checks then run on it (checks.go).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

var varRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// Vars is the set of variables a request sees: the environment's win over the suite's.
type Vars struct {
	Env   map[string]string
	Suite map[string]string
}

func (v Vars) lookup(name string) (string, bool) {
	switch {
	case name == "$timestamp":
		return fmt.Sprint(time.Now().Unix()), true
	case name == "$isoTimestamp":
		return time.Now().UTC().Format(time.RFC3339), true
	case name == "$uuid" || name == "$guid":
		return uuid(), true
	case name == "$randomInt":
		n, _ := rand.Int(rand.Reader, big.NewInt(1000))
		return n.String(), true
	case strings.HasPrefix(name, "$basic "): // Basic auth from "user:password", encoded when sent
		return base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(strings.TrimPrefix(name, "$basic ")))), true
	case strings.HasPrefix(name, "$env."): // from the shell, so a secret never has to live in a file
		val, ok := os.LookupEnv(strings.TrimPrefix(name, "$env."))
		return val, ok
	}
	if val, ok := v.Env[name]; ok {
		return val, true
	}
	val, ok := v.Suite[name]
	return val, ok
}

// expand fills in the {{variables}} of s and says which ones it didn't know. A variable may hold others, or
// sit inside one ({{$basic {{user}}:{{pass}}}}), so it goes a few rounds until nothing changes.
func (v Vars) expand(s string) (string, []string) {
	var missing []string
	for range 4 {
		missing = missing[:0]
		out := varRe.ReplaceAllStringFunc(s, func(m string) string {
			name := varRe.FindStringSubmatch(m)[1]
			if val, ok := v.lookup(name); ok {
				return val
			}
			missing = append(missing, name)
			return m
		})
		if out == s {
			break
		}
		s = out
	}
	return s, dedupe(missing)
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Result is a response, as shown and as saved.
type Result struct {
	Method     string            `json:"method"`
	URL        string            `json:"url"`
	Status     int               `json:"status"`
	StatusText string            `json:"status_text"`
	Headers    [][2]string       `json:"headers"`
	Body       string            `json:"body"`
	Truncated  bool              `json:"truncated,omitempty"`
	Millis     int64             `json:"time_ms"`
	Size       int               `json:"size_bytes"`
	At         time.Time         `json:"at"`
	Error      string            `json:"error,omitempty"`
	Checks     []CheckResult     `json:"checks,omitempty"`
	Set        map[string]string `json:"set,omitempty"` // variables the checks set
	Missing    []string          `json:"missing_variables,omitempty"`
}

func (r *Result) header(name string) (string, bool) {
	for _, h := range r.Headers {
		if strings.EqualFold(h[0], name) {
			return h[1], true
		}
	}
	return "", false
}

func (r *Result) passed() bool {
	if r.Error != "" {
		return false
	}
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

var client = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("más de 10 redirecciones")
		}
		return nil
	},
}

const maxBody = 20 << 20

// send fills in the variables, sends the request, and runs its checks. It never returns nil: a request that
// couldn't go out comes back with Error said in words.
func send(ctx context.Context, req *Request, vars Vars) *Result {
	url, m1 := vars.expand(strings.TrimSpace(req.URL))
	body, m2 := vars.expand(req.Body)
	res := &Result{Method: req.Method, URL: url, At: time.Now()}
	missing := append(m1, m2...)
	type kv struct{ k, v string }
	var headers []kv
	for _, h := range req.Headers {
		if h.Off || strings.TrimSpace(h.Key) == "" {
			continue
		}
		k, mk := vars.expand(h.Key)
		val, mv := vars.expand(h.Value)
		missing = append(missing, mk...)
		missing = append(missing, mv...)
		headers = append(headers, kv{strings.TrimSpace(k), val})
	}
	res.Missing = dedupe(missing)

	if url == "" {
		res.Error = "La petición no tiene URL."
		return res
	}
	if len(m1) > 0 { // said before Go's URL parser says it in its own words
		res.Error = "La URL usa variables sin valor: " + strings.Join(dedupe(m1), ", ") + ". Dales valor en el entorno o en la suite (V en la TUI)."
		return res
	}
	if !strings.Contains(url, "://") {
		if strings.HasPrefix(url, "localhost") || strings.HasPrefix(url, "127.") {
			url = "http://" + url
		} else {
			url = "https://" + url
		}
		res.URL = url
	}

	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	hr, err := http.NewRequestWithContext(ctx, req.Method, url, rd)
	if err != nil {
		res.Error = "La URL no es válida: " + err.Error()
		return res
	}
	hasCT := false
	for _, h := range headers {
		hr.Header.Add(h.k, h.v)
		if strings.EqualFold(h.k, "Content-Type") {
			hasCT = true
		}
	}
	if body != "" && !hasCT { // like Postman's "raw → JSON": a body that looks like JSON is sent as JSON
		t := strings.TrimSpace(body)
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			hr.Header.Set("Content-Type", "application/json")
		}
	}
	if hr.Header.Get("User-Agent") == "" {
		hr.Header.Set("User-Agent", "postui/"+version)
	}

	start := time.Now()
	resp, err := client.Do(hr)
	if err != nil {
		res.Millis = time.Since(start).Milliseconds()
		res.Error = netError(err, ctx)
		return res
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	res.Millis = time.Since(start).Milliseconds()
	if len(b) > maxBody {
		b = b[:maxBody]
		res.Truncated = true
	}
	if err != nil && ctx.Err() == nil {
		res.Error = "La respuesta se cortó: " + err.Error()
	}
	res.Status = resp.StatusCode
	res.StatusText = strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))
	res.Body = string(b)
	res.Size = len(b)
	keys := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range resp.Header[k] {
			res.Headers = append(res.Headers, [2]string{k, v})
		}
	}
	res.Checks, res.Set = runChecks(req.Checks, res)
	return res
}

// netError says why a request didn't go out, in words, with what to try.
func netError(err error, ctx context.Context) string {
	if ctx.Err() == context.Canceled {
		return "Cancelada."
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "connection refused"):
		return "Nadie responde en esa dirección (conexión rechazada). ¿Está el servidor encendido y en ese puerto?"
	case strings.Contains(s, "no such host"):
		return "No existe ese dominio. Revisa la URL o tu conexión."
	case strings.Contains(s, "Client.Timeout") || strings.Contains(s, "deadline exceeded"):
		return "El servidor no respondió en 60 s."
	case strings.Contains(s, "certificate"):
		return "El certificado del servidor no es válido: " + s
	case strings.Contains(s, "unsupported protocol scheme"):
		return "La URL debe empezar con http:// o https://."
	}
	return "No se pudo enviar: " + s
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// runSuite sends every request of the suite in order. Variables a request sets ("set token = …") are there for
// the ones after it, and are written to the environment (or the suite, without one) as Postman does.
func runSuite(ctx context.Context, s *Suite, env *Env, each func(i int, r *Result)) []*Result {
	vars := Vars{Suite: copyMap(s.Vars)}
	if env != nil {
		vars.Env = copyMap(env.Vars)
	}
	out := make([]*Result, len(s.Requests))
	for i, req := range s.Requests {
		if ctx.Err() != nil {
			break
		}
		r := send(ctx, req, vars)
		for k, v := range r.Set {
			if env != nil {
				vars.Env[k] = v
			} else {
				vars.Suite[k] = v
			}
		}
		out[i] = r
		if each != nil {
			each(i, r)
		}
	}
	return out
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// prettyBody indents JSON; anything else comes back as it is.
func prettyBody(body string) string {
	t := bytes.TrimSpace([]byte(body))
	if len(t) == 0 || (t[0] != '{' && t[0] != '[') {
		return body
	}
	var buf bytes.Buffer
	if err := jsonIndent(&buf, t); err != nil {
		return body
	}
	return buf.String()
}

func humanSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func humanTime(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.2f s", float64(ms)/1000)
}
