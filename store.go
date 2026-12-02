package main

// Everything postui keeps lives in ~/.postui (or $POSTUI_HOME), as files a person can read and edit by hand:
//
//	suites/<slug>.json   one suite (a Postman collection): its variables and its requests, in order
//	envs/<slug>.json     one environment: variables that win over the suite's
//	last/<slug>/<id>.json the last response of each request, so it is there after a restart
//	state.json           what the TUI remembers: panel width, what was open, the active environment
//	errors.log           one line per error, rotated past 1 MB
//
// The TUI and the MCP server read and write the same files, so a request Claude adds shows up in the open TUI.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

type Header struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Off   bool   `json:"disabled,omitempty"`
}

type Request struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Method  string   `json:"method"`
	URL     string   `json:"url"`
	Headers []Header `json:"headers,omitempty"`
	Body    string   `json:"body,omitempty"`
	// Checks are one-line rules run on the response (see checks.go): "status == 200", "json data.id exists",
	// "set token = data.token".
	Checks []string `json:"checks,omitempty"`
}

type Suite struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Vars        map[string]string `json:"variables,omitempty"`
	Requests    []*Request        `json:"requests"`

	slug  string    // the file name, without .json
	mtime time.Time // when the file was last read or written
}

type Env struct {
	Name string            `json:"name"`
	Vars map[string]string `json:"variables"`
	slug string
}

// State is what the TUI remembers between runs. Nothing private: names and numbers of columns.
type State struct {
	Suite       string          `json:"suite,omitempty"`
	Request     string          `json:"request,omitempty"`
	Env         string          `json:"env,omitempty"`
	SideW       int             `json:"sidebar_width,omitempty"`
	Tab         int             `json:"tab,omitempty"`
	Focus       int             `json:"focus,omitempty"`
	Collapsed   map[string]bool `json:"collapsed,omitempty"`
	ShowSecrets bool            `json:"show_secrets,omitempty"`
}

var Methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

func home() string {
	if h := os.Getenv("POSTUI_HOME"); h != "" {
		return h
	}
	d, err := os.UserHomeDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, ".postui")
}

func suitesDir() string { return filepath.Join(home(), "suites") }
func envsDir() string   { return filepath.Join(home(), "envs") }

// writeFile writes atomically (a temporary file renamed over the old one) and private to the person: suites and
// environments hold tokens.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	os.Chmod(tmp.Name(), 0o600)
	return os.Rename(tmp.Name(), path)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(b, '\n'))
}

// fold makes text comparable: no accents, no capitals. "Petición" and "peticion" are the same word.
func fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// slugify turns a name into a file name: "Pagos API v2" → "pagos-api-v2".
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range fold(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if s == "" {
		s = "suite"
	}
	return s
}

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- suites ----

func loadSuites() ([]*Suite, error) {
	entries, err := os.ReadDir(suitesDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Suite
	var bad []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		s, err := readSuite(filepath.Join(suitesDir(), e.Name()))
		if err != nil {
			bad = append(bad, e.Name()+": "+err.Error())
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return fold(out[i].Name) < fold(out[j].Name) })
	if len(bad) > 0 {
		return out, fmt.Errorf("no se pudo leer %s", strings.Join(bad, "; "))
	}
	return out, nil
}

func readSuite(path string) (*Suite, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Suite
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("JSON inválido (%v)", err)
	}
	s.slug = strings.TrimSuffix(filepath.Base(path), ".json")
	if s.Name == "" {
		s.Name = s.slug
	}
	if st, err := os.Stat(path); err == nil {
		s.mtime = st.ModTime()
	}
	s.normalize()
	return &s, nil
}

// normalize fills what a hand-edited file may leave out: ids, methods, names.
func (s *Suite) normalize() {
	seen := map[string]bool{}
	for i, r := range s.Requests {
		if r == nil {
			s.Requests[i] = &Request{}
			r = s.Requests[i]
		}
		if r.ID == "" || seen[r.ID] {
			r.ID = newID()
		}
		seen[r.ID] = true
		r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
		if r.Method == "" {
			r.Method = "GET"
		}
		if r.Name == "" {
			r.Name = r.Method + " " + r.URL
		}
	}
}

func (s *Suite) path() string { return filepath.Join(suitesDir(), s.slug+".json") }

func (s *Suite) save() error {
	if s.slug == "" {
		s.slug = freeSlug(suitesDir(), slugify(s.Name))
	}
	if s.Requests == nil {
		s.Requests = []*Request{}
	}
	if err := writeJSON(s.path(), s); err != nil {
		return err
	}
	if st, err := os.Stat(s.path()); err == nil {
		s.mtime = st.ModTime()
	}
	return nil
}

// freeSlug never overwrites: "api" taken becomes "api-2".
func freeSlug(dir, base string) string {
	slug := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, slug+".json")); errors.Is(err, os.ErrNotExist) {
			return slug
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
}

func (s *Suite) remove() error {
	os.RemoveAll(filepath.Join(home(), "last", s.slug))
	return os.Remove(s.path())
}

// findSuite finds a suite by name or file name, without minding accents or capitals.
func findSuite(suites []*Suite, ref string) *Suite {
	f := fold(strings.TrimSpace(ref))
	for _, s := range suites {
		if fold(s.Name) == f || s.slug == f {
			return s
		}
	}
	return nil
}

// find finds a request by id, by name, or by its position (1 is the first).
func (s *Suite) find(ref string) (int, *Request) {
	ref = strings.TrimSpace(ref)
	for i, r := range s.Requests {
		if r.ID == ref {
			return i, r
		}
	}
	f := fold(ref)
	for i, r := range s.Requests {
		if fold(r.Name) == f {
			return i, r
		}
	}
	var n int
	if _, err := fmt.Sscanf(ref, "%d", &n); err == nil && fmt.Sprint(n) == ref && n >= 1 && n <= len(s.Requests) {
		return n - 1, s.Requests[n-1]
	}
	return -1, nil
}

// ---- environments ----

func loadEnvs() ([]*Env, error) {
	entries, err := os.ReadDir(envsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Env
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(envsDir(), e.Name()))
		if err != nil {
			continue
		}
		var env Env
		if json.Unmarshal(b, &env) != nil {
			continue
		}
		env.slug = strings.TrimSuffix(e.Name(), ".json")
		if env.Name == "" {
			env.Name = env.slug
		}
		if env.Vars == nil {
			env.Vars = map[string]string{}
		}
		out = append(out, &env)
	}
	sort.Slice(out, func(i, j int) bool { return fold(out[i].Name) < fold(out[j].Name) })
	return out, nil
}

func findEnv(envs []*Env, ref string) *Env {
	f := fold(strings.TrimSpace(ref))
	if f == "" {
		return nil
	}
	for _, e := range envs {
		if fold(e.Name) == f || e.slug == f {
			return e
		}
	}
	return nil
}

func (e *Env) save() error {
	if e.slug == "" {
		e.slug = freeSlug(envsDir(), slugify(e.Name))
	}
	if e.Vars == nil {
		e.Vars = map[string]string{}
	}
	return writeJSON(filepath.Join(envsDir(), e.slug+".json"), e)
}

// ---- state ----

func statePath() string { return filepath.Join(home(), "state.json") }

func loadState() State {
	var st State
	if b, err := os.ReadFile(statePath()); err == nil {
		json.Unmarshal(b, &st)
	}
	if st.Collapsed == nil {
		st.Collapsed = map[string]bool{}
	}
	return st
}

func saveState(st State) error { return writeJSON(statePath(), st) }

// activeEnvName is the environment chosen in the TUI, which the MCP server also uses when it isn't told one.
func activeEnvName() string { return loadState().Env }

// ---- last responses ----

func lastPath(suiteSlug, reqID string) string {
	return filepath.Join(home(), "last", suiteSlug, reqID+".json")
}

func saveLast(suiteSlug, reqID string, r *Result) {
	if suiteSlug == "" || reqID == "" || r == nil {
		return
	}
	cp := *r
	if len(cp.Body) > maxStoredBody {
		cp.Body = cp.Body[:maxStoredBody]
		cp.Truncated = true
	}
	if err := writeJSON(lastPath(suiteSlug, reqID), cp); err != nil {
		logError("guardar respuesta", err)
	}
}

func loadLast(suiteSlug, reqID string) *Result {
	b, err := os.ReadFile(lastPath(suiteSlug, reqID))
	if err != nil {
		return nil
	}
	var r Result
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

const maxStoredBody = 1 << 20

// ---- errors log ----

// logError writes one line per error to errors.log with when and where it came from; past 1 MB it starts over,
// keeping the previous one as errors.log.1.
func logError(where string, err error) {
	if err == nil {
		return
	}
	path := filepath.Join(home(), "errors.log")
	os.MkdirAll(home(), 0o700)
	if st, e := os.Stat(path); e == nil && st.Size() > 1<<20 {
		os.Rename(path, path+".1")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if e != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s: %s\n", time.Now().Format("2006-01-02 15:04:05"), where, strings.ReplaceAll(err.Error(), "\n", " "))
}
