package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type focus int

const (
	fList focus = iota
	fReq
	fResp
)

// Sections of the request pane: the URL row and the three tabs under it.
const (
	secURL = iota
	secHeaders
	secBody
	secChecks
)

var secNames = []string{"URL", "Headers", "Body", "Checks"}

const (
	rBody = iota
	rHeaders
	rChecks
)

// What a text field is open for.
type editKind int

const (
	editNone editKind = iota
	editURL
	editArea // the request pane's open tab
	editRename
	editNewSuite
	editImport
	editEnvVars
	editSuiteVars
	editNewEnv
	editFind
	editFilter
)

type row struct {
	suite *Suite
	req   *Request // nil: the suite's header row
	add   bool     // the "+ Nueva suite" row
}

type confirm struct {
	title, text, yes string
	danger           bool
	sel              int // 0 Cancelar, 1 yes
	run              func(m *model) tea.Cmd
}

type command struct {
	name, key string
	run       func(m *model) tea.Cmd
}

type palette struct {
	input textinput.Model
	sel   int
}

type envPicker struct{ sel int }

// suiteRun is a suite being run, or the report of the last run.
type suiteRun struct {
	suite   *Suite
	results []*Result
	next    int
	done    bool
	vars    Vars
	env     *Env
	sel     int
	ctx     context.Context
	cancel  context.CancelFunc
	scroll  int
}

type undoItem struct {
	suiteSlug string
	index     int
	req       Request
}

type model struct {
	w, h   int
	suites []*Suite
	envs   []*Env
	st     State
	sig    string // what the data files looked like when last read

	cursor  int // in visible rows
	listTop int
	filter  string

	openSuite *Suite
	openReq   *Request
	focus     focus
	sec       int // section of the request pane
	tab       int // the tab shown under the URL (secHeaders…secChecks)
	reqScroll int

	resp       *Result
	rtab       int
	respScroll int
	find       string
	findAt     int

	sending   bool
	sendSeq   int
	sendStart time.Time
	cancel    context.CancelFunc
	run       *suiteRun

	edit   editKind
	input  textinput.Model
	area   textarea.Model
	editTo *Request // the request a field was opened for

	modal  *confirm
	pal    *palette
	picker *envPicker
	help   bool

	note      string
	noteErr   bool
	noteUntil time.Time

	undo      []undoItem
	restart   bool
	focused   bool // the terminal window has focus
	lastClick struct {
		at   time.Time
		x, y int
	}
	zones     []zone
	bodyCache struct {
		res   *Result
		w, tb int
		rows  []string
		src   []int
	}
}

// zone is a place on screen a click does something on.
type zone struct {
	x0, x1, y int
	run       func(m *model, double bool) tea.Cmd
}

type tickMsg time.Time
type sentMsg struct {
	seq       int
	suiteSlug string
	reqID     string
	res       *Result
}
type stepMsg struct {
	run *suiteRun
	i   int
	res *Result
}
type editorDoneMsg struct {
	path string
	err  error
	sec  int
	req  *Request
	kind editKind
}

func newModel() *model {
	m := &model{st: loadState(), focused: true, tab: secBody}
	if m.st.SideW == 0 {
		m.st.SideW = 34
	}
	if m.st.Tab >= secHeaders && m.st.Tab <= secChecks {
		m.tab = m.st.Tab
	}
	m.reload()
	if s := findSuite(m.suites, m.st.Suite); s != nil {
		if _, r := s.find(m.st.Request); r != nil {
			m.openRequest(s, r)
			m.cursorTo(s, r)
		} else {
			m.cursorTo(s, nil)
		}
	}
	if m.st.Focus >= 0 && m.st.Focus <= int(fResp) && m.openReq != nil {
		m.focus = focus(m.st.Focus)
	}
	if len(m.suites) == 0 {
		m.say("Sin suites todavía: A crea una, i importa una colección de Postman", false)
	}
	return m
}

func (m *model) Init() tea.Cmd { return tick(time.Second) }

func tick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// ---- data ----

// dataSig is a cheap fingerprint of the data files: names, sizes and times.
func dataSig() string {
	var b strings.Builder
	for _, dir := range []string{suitesDir(), envsDir()} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if info, err := e.Info(); err == nil {
				fmt.Fprintf(&b, "%s/%s:%d:%d;", filepath.Base(dir), e.Name(), info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	if st, err := os.Stat(statePath()); err == nil {
		fmt.Fprintf(&b, "state:%d", st.ModTime().UnixNano())
	}
	return b.String()
}

// reload reads suites and environments again, keeping what was open and where the cursor was.
func (m *model) reload() {
	var curSuite, curReq string
	if r := m.curRow(); r != nil && r.suite != nil {
		curSuite = r.suite.slug
		if r.req != nil {
			curReq = r.req.ID
		}
	}
	m.sig = dataSig()
	suites, err := loadSuites()
	if err != nil {
		logError("leer suites", err)
		m.say(err.Error(), true)
	}
	m.suites = suites
	m.envs, _ = loadEnvs()
	if env := loadState().Env; env != m.st.Env { // the MCP server may have changed the active environment
		m.st.Env = env
	}
	if m.openSuite != nil {
		s := m.suiteBySlug(m.openSuite.slug)
		var r *Request
		if s != nil && m.openReq != nil {
			_, r = s.find(m.openReq.ID)
		}
		m.openSuite, m.openReq = s, r
		if r == nil {
			m.resp = nil
		}
	}
	if curSuite != "" {
		if s := m.suiteBySlug(curSuite); s != nil {
			var r *Request
			if curReq != "" {
				_, r = s.find(curReq)
			}
			m.cursorTo(s, r)
		}
	}
	m.clampCursor()
}

func (m *model) suiteBySlug(slug string) *Suite {
	for _, s := range m.suites {
		if s.slug == slug {
			return s
		}
	}
	return nil
}

func (m *model) env() *Env { return findEnv(m.envs, m.st.Env) }

func (m *model) vars() Vars {
	return varsFor(m.openSuite, m.env())
}

// mutate changes a suite the safe way: it reads the file again first (Claude may have changed it), applies the
// change to the request with that id (or to the suite when id is ""), and saves. What was open stays open.
func (m *model) mutate(slug, id string, fn func(s *Suite, r *Request) error) error {
	s := m.suiteBySlug(slug)
	if s == nil {
		return fmt.Errorf("la suite ya no existe")
	}
	if fresh, err := readSuite(s.path()); err == nil {
		s = fresh
	}
	var r *Request
	if id != "" {
		if _, r = s.find(id); r == nil {
			return fmt.Errorf("la petición ya no existe (¿la borró alguien?)")
		}
	}
	if err := fn(s, r); err != nil {
		return err
	}
	if err := s.save(); err != nil {
		logError("guardar suite", err)
		return fmt.Errorf("no se pudo guardar %s: %v", s.path(), err)
	}
	m.reload()
	return nil
}

func (m *model) saveState() {
	if m.openSuite != nil {
		m.st.Suite = m.openSuite.Name
	}
	if m.openReq != nil {
		m.st.Request = m.openReq.ID
	}
	m.st.Tab = m.tab
	m.st.Focus = int(m.focus)
	logError("guardar estado", saveState(m.st))
}

// ---- list ----

func (m *model) rows() []row {
	var out []row
	words := strings.Fields(fold(m.filter))
	match := func(s string) bool {
		f := fold(s)
		for _, w := range words {
			if !strings.Contains(f, w) {
				return false
			}
		}
		return true
	}
	for _, s := range m.suites {
		if len(words) == 0 {
			out = append(out, row{suite: s})
			if !m.st.Collapsed[s.slug] {
				for _, r := range s.Requests {
					out = append(out, row{suite: s, req: r})
				}
			}
			continue
		}
		var reqs []row
		suiteHit := match(s.Name)
		for _, r := range s.Requests {
			if suiteHit || match(r.Name+" "+r.Method+" "+r.URL+" "+s.Name) {
				reqs = append(reqs, row{suite: s, req: r})
			}
		}
		if suiteHit || len(reqs) > 0 {
			out = append(out, row{suite: s})
			out = append(out, reqs...)
		}
	}
	if len(words) == 0 {
		out = append(out, row{add: true})
	}
	return out
}

func (m *model) curRow() *row {
	rs := m.rows()
	if m.cursor < 0 || m.cursor >= len(rs) {
		return nil
	}
	return &rs[m.cursor]
}

func (m *model) clampCursor() {
	n := len(m.rows())
	m.cursor = max(0, min(m.cursor, n-1))
}

func (m *model) cursorTo(s *Suite, r *Request) {
	if r != nil && m.st.Collapsed[s.slug] {
		delete(m.st.Collapsed, s.slug)
	}
	for i, rw := range m.rows() {
		if rw.suite == s && rw.req == r {
			m.cursor = i
			return
		}
	}
}

// curSuite is the suite the person is working in: the one under the cursor, or the open one.
func (m *model) curSuite() *Suite {
	if m.focus == fList {
		if r := m.curRow(); r != nil && r.suite != nil {
			return r.suite
		}
	}
	if m.openSuite != nil {
		return m.openSuite
	}
	if r := m.curRow(); r != nil && r.suite != nil {
		return r.suite
	}
	return nil
}

func (m *model) openRequest(s *Suite, r *Request) {
	if m.openReq != r {
		m.respScroll, m.reqScroll, m.find = 0, 0, ""
	}
	m.openSuite, m.openReq = s, r
	m.resp = loadLast(s.slug, r.ID)
	m.st.Suite, m.st.Request = s.Name, r.ID
}

// ---- notes ----

func (m *model) say(s string, isErr bool) {
	m.note, m.noteErr = s, isErr
	d := 4 * time.Second
	if isErr || len(s) > 50 {
		d = 8 * time.Second
	}
	m.noteUntil = time.Now().Add(d)
}

func (m *model) fail(where string, err error) {
	logError(where, err)
	m.say(err.Error(), true)
}

// ---- update ----

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.sizeArea()
		return m, nil
	case tea.FocusMsg:
		m.focused = true
		if m.edit == editNone && dataSig() != m.sig {
			m.reload()
		}
		return m, nil
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case tickMsg:
		if m.note != "" && time.Now().After(m.noteUntil) {
			m.note = ""
		}
		if m.edit == editNone && m.modal == nil && dataSig() != m.sig {
			m.reload()
		}
		if m.sending || (m.run != nil && !m.run.done) {
			return m, tick(100 * time.Millisecond)
		}
		return m, tick(time.Second)
	case sentMsg:
		return m, m.gotResponse(msg)
	case stepMsg:
		return m, m.gotStep(msg)
	case editorDoneMsg:
		return m, m.editorDone(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	if m.edit != editNone {
		return m, m.updateField(msg)
	}
	return m, nil
}

func (m *model) key(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	// Mouse sequences that arrive split as text never reach a field.
	if k.Type == tea.KeyRunes && strings.HasPrefix(string(k.Runes), "[<") {
		return nil
	}
	if s == "ctrl+c" {
		return m.quit()
	}
	switch {
	case m.modal != nil:
		return m.modalKey(s)
	case m.help:
		if s == "esc" || s == "?" || s == "q" || s == "enter" {
			m.help = false
		}
		return nil
	case m.pal != nil:
		return m.paletteKey(k)
	case m.picker != nil:
		return m.pickerKey(s)
	case m.edit != editNone:
		return m.fieldKey(k)
	}

	// Capitals without a meaning of their own act as their lowercase.
	if k.Type == tea.KeyRunes && len(k.Runes) == 1 && strings.Contains("BCDFHILOPQRTUWXYZ", s) {
		s = strings.ToLower(s)
	}

	switch s {
	case "q":
		return m.quit()
	case "?":
		m.help = true
		return nil
	case ":", "ctrl+k":
		m.openPalette()
		return nil
	case "/":
		m.focus = fList
		m.openField(editFilter, m.filter, "buscar")
		return nil
	case "ctrl+r":
		m.saveState()
		m.restart = true
		m.cancelAll()
		return tea.Quit
	case "esc":
		return m.back()
	case "s":
		return m.sendOpen()
	case "S":
		return m.runSuite(m.curSuite())
	case "a":
		return m.addRequest()
	case "A":
		m.openField(editNewSuite, "", "nombre de la suite")
		return nil
	case "i":
		dl := "~/Downloads/"
		if _, err := os.Stat(expandHome(dl)); err != nil {
			dl = "~/"
		}
		m.openField(editImport, dl, "colección de Postman (.json)")
		return nil
	case "v":
		m.picker = &envPicker{}
		for i, e := range m.envs {
			if fold(e.Name) == fold(m.st.Env) {
				m.picker.sel = i + 1
			}
		}
		return nil
	case "V":
		return m.editVars()
	case "o":
		m.st.ShowSecrets = !m.st.ShowSecrets
		if m.st.ShowSecrets {
			m.say("Secretos visibles: o para ocultarlos", false)
		} else {
			m.say("Secretos ocultos", false)
		}
		m.saveState()
		return nil
	case "c":
		return m.copyCurl()
	case "u":
		return m.undoDelete()
	case "[":
		m.st.SideW = max(20, m.st.SideW-2)
		m.saveState()
		return nil
	case "]":
		m.st.SideW = min(m.w/2, m.st.SideW+2)
		m.saveState()
		return nil
	case "left", "h":
		if m.focus > fList {
			m.focus--
		}
		return nil
	case "right", "l":
		if m.focus == fList {
			if r := m.curRow(); r != nil && r.req != nil {
				m.openRequest(r.suite, r.req)
			}
			if m.openReq != nil {
				m.focus = fReq
			}
		} else if m.focus == fReq && m.openReq != nil {
			m.focus = fResp
		}
		return nil
	}

	switch m.focus {
	case fList:
		return m.listKey(s)
	case fReq:
		return m.reqKey(s)
	case fResp:
		return m.respKey(s)
	}
	return nil
}

func (m *model) quit() tea.Cmd {
	m.cancelAll()
	m.saveState()
	return tea.Quit
}

func (m *model) cancelAll() {
	if m.cancel != nil {
		m.cancel()
	}
	if m.run != nil && m.run.cancel != nil {
		m.run.cancel()
	}
}

// back is Esc: one level back each time, never out of the app.
func (m *model) back() tea.Cmd {
	switch {
	case m.sending:
		m.cancel()
		return nil
	case m.run != nil && !m.run.done:
		m.run.cancel()
		return nil
	case m.find != "" && m.focus == fResp:
		m.find = ""
	case m.run != nil && m.focus == fResp:
		m.run = nil
	case m.filter != "" && m.focus == fList:
		m.filter = ""
		m.clampCursor()
	case m.focus != fList:
		m.focus = fList
		if m.openReq != nil {
			m.cursorTo(m.openSuite, m.openReq) // land on where you came from
		}
	}
	return nil
}

func (m *model) listKey(s string) tea.Cmd {
	rs := m.rows()
	switch s {
	case "down", "j":
		m.cursor = min(m.cursor+1, len(rs)-1)
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "pgdown", "ctrl+d":
		m.cursor = min(m.cursor+m.bodyH()/2, len(rs)-1)
	case "pgup", "ctrl+u":
		m.cursor = max(m.cursor-m.bodyH()/2, 0)
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(rs) - 1
	case "enter", " ":
		return m.activateRow(false)
	case "J", "shift+down":
		return m.moveRequest(1)
	case "K", "shift+up":
		return m.moveRequest(-1)
	case "d", "delete", "backspace":
		return m.deleteRow()
	case "r":
		return m.renameRow()
	case "m", "M":
		if r := m.curRow(); r != nil && r.req != nil {
			return m.cycleMethod(r.suite, r.req, s == "M")
		}
	}
	return nil
}

// activateRow opens the request under the cursor, folds or unfolds a suite, or starts a new one.
func (m *model) activateRow(focusIt bool) tea.Cmd {
	r := m.curRow()
	if r == nil {
		return nil
	}
	switch {
	case r.add:
		m.openField(editNewSuite, "", "nombre de la suite")
	case r.req == nil:
		if m.st.Collapsed[r.suite.slug] {
			delete(m.st.Collapsed, r.suite.slug)
		} else {
			m.st.Collapsed[r.suite.slug] = true
		}
		m.saveState()
	default:
		m.openRequest(r.suite, r.req)
		if focusIt {
			m.focus = fReq
		}
		m.saveState()
	}
	return nil
}

func (m *model) reqKey(s string) tea.Cmd {
	if m.openReq == nil {
		return nil
	}
	switch s {
	case "tab", "down", "j":
		if s == "tab" || m.sec == secURL {
			m.sec = (m.sec + 1) % 4
		} else {
			m.reqScroll++
		}
	case "shift+tab", "up", "k":
		if s == "shift+tab" || m.sec != secURL && m.reqScroll == 0 {
			m.sec = (m.sec + 3) % 4
		} else {
			m.reqScroll = max(0, m.reqScroll-1)
		}
	case "1", "2", "3", "4":
		m.sec = int(s[0] - '1')
	case "e", "enter":
		return m.editSection(m.sec)
	case "E":
		return m.externalEdit(m.sec)
	case "m", "M":
		return m.cycleMethod(m.openSuite, m.openReq, s == "M")
	case "r":
		m.editTo = m.openReq
		m.openField(editRename, m.openReq.Name, "nombre de la petición")
	case "d":
		m.cursorTo(m.openSuite, m.openReq)
		return m.deleteRow()
	}
	if m.sec != secURL {
		if m.tab != m.sec {
			m.reqScroll = 0
		}
		m.tab = m.sec
	}
	return nil
}

func (m *model) respKey(s string) tea.Cmd {
	if m.run != nil {
		return m.runKey(s)
	}
	h := m.respBodyH()
	switch s {
	case "tab":
		m.rtab = (m.rtab + 1) % 3
		m.respScroll = 0
	case "shift+tab":
		m.rtab = (m.rtab + 2) % 3
		m.respScroll = 0
	case "1", "2", "3":
		m.rtab = int(s[0] - '1')
		m.respScroll = 0
	case "down", "j":
		m.respScroll++
	case "up", "k":
		m.respScroll = max(0, m.respScroll-1)
	case "pgdown", "ctrl+d", " ":
		m.respScroll += max(1, h-2)
	case "pgup", "ctrl+u":
		m.respScroll = max(0, m.respScroll-max(1, h-2))
	case "g", "home":
		m.respScroll = 0
	case "G", "end":
		m.respScroll = 1 << 30
	case "ctrl+f":
		m.rtab = rBody
		m.openField(editFind, m.find, "buscar en la respuesta")
	case "n", "N":
		if m.find != "" {
			m.jumpMatch(s == "n")
		}
	case "y":
		return m.copyBody()
	}
	return nil
}

func (m *model) runKey(s string) tea.Cmd {
	n := len(m.run.suite.Requests)
	switch s {
	case "down", "j":
		m.run.sel = min(m.run.sel+1, n-1)
	case "up", "k":
		m.run.sel = max(m.run.sel-1, 0)
	case "g", "home":
		m.run.sel = 0
	case "G", "end":
		m.run.sel = n - 1
	case "enter":
		if m.run.sel < n {
			s, r := m.run.suite, m.run.suite.Requests[m.run.sel]
			if live := m.suiteBySlug(s.slug); live != nil {
				if _, lr := live.find(r.ID); lr != nil {
					m.openRequest(live, lr)
					if res := m.run.results[m.run.sel]; res != nil {
						m.resp = res
					}
					m.cursorTo(live, lr)
					m.run = nil
					m.focus = fReq
				}
			}
		}
	}
	return nil
}

// ---- actions ----

func (m *model) sendOpen() tea.Cmd {
	if m.openReq == nil {
		if r := m.curRow(); r != nil && r.req != nil {
			m.openRequest(r.suite, r.req)
		} else {
			m.say("Elige una petición para enviarla", false)
			return nil
		}
	}
	if m.sending {
		m.cancel()
	}
	m.run = nil
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.sending = true
	m.sendSeq++
	m.sendStart = time.Now()
	seq, req, vars, slug := m.sendSeq, *m.openReq, m.vars(), m.openSuite.slug
	return tea.Batch(tick(100*time.Millisecond), func() tea.Msg {
		return sentMsg{seq: seq, suiteSlug: slug, reqID: req.ID, res: send(ctx, &req, vars)}
	})
}

func (m *model) gotResponse(msg sentMsg) tea.Cmd {
	saveLast(msg.suiteSlug, msg.reqID, msg.res)
	if msg.seq != m.sendSeq {
		return nil
	}
	m.sending = false
	if s := m.suiteBySlug(msg.suiteSlug); s != nil {
		m.keepVars(s, msg.res.Set)
	}
	if m.openReq != nil && m.openReq.ID == msg.reqID {
		m.resp = msg.res
		m.respScroll = 0
		if m.rtab == rChecks && len(msg.res.Checks) == 0 {
			m.rtab = rBody
		}
	}
	r := msg.res
	switch {
	case r.Error != "":
		m.say(r.Error, true)
	default:
		note := fmt.Sprintf("%d %s · %s", r.Status, r.StatusText, humanTime(r.Millis))
		if n := len(r.Checks); n > 0 {
			ok := 0
			for _, c := range r.Checks {
				if c.OK {
					ok++
				}
			}
			note += fmt.Sprintf(" · checks %d/%d", ok, n)
		}
		if len(r.Set) > 0 {
			note += " · guardó " + strings.Join(sortedKeys(r.Set), ", ")
		}
		m.say(note, !r.passed())
	}
	return nil
}

// keepVars writes variables a response set ("set token = …") to the active environment, or to the suite.
func (m *model) keepVars(s *Suite, set map[string]string) {
	if len(set) == 0 {
		return
	}
	if env := m.env(); env != nil {
		for k, v := range set {
			env.Vars[k] = v
		}
		if err := env.save(); err != nil {
			m.fail("guardar entorno", err)
		}
		m.reload()
		return
	}
	if err := m.mutate(s.slug, "", func(s *Suite, _ *Request) error {
		if s.Vars == nil {
			s.Vars = map[string]string{}
		}
		for k, v := range set {
			s.Vars[k] = v
		}
		return nil
	}); err != nil {
		m.fail("guardar variables", err)
	}
}

func (m *model) runSuite(s *Suite) tea.Cmd {
	if s == nil {
		m.say("Elige una suite para ejecutarla", false)
		return nil
	}
	if len(s.Requests) == 0 {
		m.say("La suite "+s.Name+" no tiene peticiones todavía: a añade una", false)
		return nil
	}
	if m.run != nil && m.run.cancel != nil {
		m.run.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	env := m.env()
	run := &suiteRun{suite: s, results: make([]*Result, len(s.Requests)), env: env, ctx: ctx, cancel: cancel,
		vars: Vars{Suite: copyMap(s.Vars)}}
	if env != nil {
		run.vars.Env = copyMap(env.Vars)
	}
	m.run = run
	m.focus = fResp
	return tea.Batch(tick(100*time.Millisecond), run.step(0))
}

func (r *suiteRun) step(i int) tea.Cmd {
	req := *r.suite.Requests[i]
	vars := Vars{Suite: copyMap(r.vars.Suite), Env: copyMap(r.vars.Env)}
	return func() tea.Msg { return stepMsg{run: r, i: i, res: send(r.ctx, &req, vars)} }
}

func (m *model) gotStep(msg stepMsg) tea.Cmd {
	run := msg.run
	run.results[msg.i] = msg.res
	run.next = msg.i + 1
	saveLast(run.suite.slug, run.suite.Requests[msg.i].ID, msg.res)
	for k, v := range msg.res.Set {
		if run.env != nil {
			run.vars.Env[k] = v
		} else {
			run.vars.Suite[k] = v
		}
	}
	if m.run == run && m.run.sel == msg.i {
		run.sel = min(msg.i+1, len(run.results)-1)
	}
	if run.next < len(run.suite.Requests) && run.ctx.Err() == nil {
		return run.step(run.next)
	}
	run.done = true
	set := map[string]string{}
	pass, fail := 0, 0
	for _, r := range run.results {
		if r == nil {
			continue
		}
		for k, v := range r.Set {
			set[k] = v
		}
		if r.passed() {
			pass++
		} else {
			fail++
		}
	}
	m.keepVars(run.suite, set)
	if m.run == run {
		run.sel = 0
		for i, r := range run.results {
			if r != nil && !r.passed() {
				run.sel = i // land on the first one that failed
				break
			}
		}
	}
	note := fmt.Sprintf("%s: %d pasaron, %d fallaron", run.suite.Name, pass, fail)
	if run.ctx.Err() != nil {
		note += ", cancelada"
	}
	m.say(note, fail > 0)
	return nil
}

func (m *model) addRequest() tea.Cmd {
	s := m.curSuite()
	if s == nil {
		m.openField(editNewSuite, "", "primero, el nombre de la suite")
		return nil
	}
	url := ""
	if _, ok := s.Vars["base_url"]; ok {
		url = "{{base_url}}/"
	}
	r := &Request{ID: newID(), Name: "Nueva petición", Method: "GET", URL: url}
	if err := m.mutate(s.slug, "", func(s *Suite, _ *Request) error {
		s.Requests = append(s.Requests, r)
		return nil
	}); err != nil {
		m.fail("añadir petición", err)
		return nil
	}
	s = m.suiteBySlug(s.slug)
	_, live := s.find(r.ID)
	m.openRequest(s, live)
	m.cursorTo(s, live)
	m.focus = fReq
	m.sec = secURL
	return m.editSection(secURL)
}

func (m *model) deleteRow() tea.Cmd {
	r := m.curRow()
	if r == nil || r.add {
		return nil
	}
	if r.req == nil { // a whole suite: can't be undone, so a red question with Cancelar chosen
		s := r.suite
		m.modal = &confirm{
			title: "Borrar la suite", danger: true, yes: "Borrar",
			text: fmt.Sprintf("Se borrará %q con sus %d peticiones y sus últimas respuestas. No se puede deshacer.", s.Name, len(s.Requests)),
			run: func(m *model) tea.Cmd {
				if err := s.remove(); err != nil {
					m.fail("borrar suite", err)
					return nil
				}
				if m.openSuite != nil && m.openSuite.slug == s.slug {
					m.openSuite, m.openReq, m.resp = nil, nil, nil
				}
				m.reload()
				m.focus = fList
				m.say("Borrada la suite "+s.Name, false)
				return nil
			},
		}
		return nil
	}
	// A request: gone at once, and u brings it back.
	s, req := r.suite, r.req
	idx, _ := s.find(req.ID)
	if err := m.mutate(s.slug, req.ID, func(s *Suite, rq *Request) error {
		i, _ := s.find(rq.ID)
		s.Requests = append(s.Requests[:i], s.Requests[i+1:]...)
		return nil
	}); err != nil {
		m.fail("borrar petición", err)
		return nil
	}
	m.undo = append(m.undo, undoItem{suiteSlug: s.slug, index: idx, req: *req})
	if m.openReq != nil && m.openReq.ID == req.ID {
		m.openReq, m.resp = nil, nil
		m.focus = fList
	}
	m.clampCursor()
	m.say(fmt.Sprintf("Borrada %q · u para deshacer", req.Name), false)
	return nil
}

func (m *model) undoDelete() tea.Cmd {
	if len(m.undo) == 0 {
		m.say("No hay nada que deshacer", false)
		return nil
	}
	u := m.undo[len(m.undo)-1]
	m.undo = m.undo[:len(m.undo)-1]
	req := u.req
	if err := m.mutate(u.suiteSlug, "", func(s *Suite, _ *Request) error {
		i := min(u.index, len(s.Requests))
		s.Requests = append(s.Requests[:i], append([]*Request{&req}, s.Requests[i:]...)...)
		return nil
	}); err != nil {
		m.fail("deshacer", err)
		return nil
	}
	if s := m.suiteBySlug(u.suiteSlug); s != nil {
		if _, r := s.find(req.ID); r != nil {
			m.cursorTo(s, r)
		}
	}
	m.say(fmt.Sprintf("Recuperada %q", req.Name), false)
	return nil
}

func (m *model) moveRequest(d int) tea.Cmd {
	r := m.curRow()
	if r == nil || r.req == nil {
		return nil
	}
	id := r.req.ID
	if err := m.mutate(r.suite.slug, id, func(s *Suite, rq *Request) error {
		i, _ := s.find(id)
		j := i + d
		if j < 0 || j >= len(s.Requests) {
			return nil
		}
		s.Requests[i], s.Requests[j] = s.Requests[j], s.Requests[i]
		return nil
	}); err != nil {
		m.fail("mover petición", err)
		return nil
	}
	if s := m.suiteBySlug(r.suite.slug); s != nil {
		_, rq := s.find(id)
		m.cursorTo(s, rq)
	}
	return nil
}

func (m *model) renameRow() tea.Cmd {
	r := m.curRow()
	if r == nil || r.add {
		return nil
	}
	if r.req != nil {
		m.editTo = r.req
		m.openSuite = r.suite
		if m.openReq == nil || m.openReq.ID != r.req.ID {
			m.openRequest(r.suite, r.req)
		}
		m.openField(editRename, r.req.Name, "nombre de la petición")
		return nil
	}
	m.editTo = nil
	m.openSuite = r.suite
	m.openField(editRename, r.suite.Name, "nombre de la suite")
	return nil
}

func (m *model) cycleMethod(s *Suite, r *Request, back bool) tea.Cmd {
	i := 0
	for k, x := range Methods {
		if x == r.Method {
			i = k
		}
	}
	if back {
		i = (i + len(Methods) - 1) % len(Methods)
	} else {
		i = (i + 1) % len(Methods)
	}
	method := Methods[i]
	if err := m.mutate(s.slug, r.ID, func(_ *Suite, rq *Request) error {
		rq.Method = method
		return nil
	}); err != nil {
		m.fail("cambiar método", err)
	}
	return nil
}

func (m *model) copyCurl() tea.Cmd {
	r := m.openReq
	if m.focus == fList {
		if row := m.curRow(); row != nil && row.req != nil {
			r = row.req
		}
	}
	if r == nil {
		m.say("Elige una petición para copiarla como curl", false)
		return nil
	}
	if err := copyText(curl(r, m.vars())); err != nil {
		m.fail("copiar", err)
		return nil
	}
	m.say("Copiada como curl, con las variables puestas", false)
	return nil
}

func (m *model) copyBody() tea.Cmd {
	if m.resp == nil || m.resp.Error != "" {
		m.say("No hay respuesta que copiar", false)
		return nil
	}
	if err := copyText(prettyBody(m.resp.Body)); err != nil {
		m.fail("copiar", err)
		return nil
	}
	m.say("Body copiado ("+humanSize(m.resp.Size)+")", false)
	return nil
}

// copyText uses the system clipboard: pbcopy, wl-copy, xclip or xsel, whichever there is.
func copyText(s string) error {
	for _, c := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-ib"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(s)
		return cmd.Run()
	}
	return fmt.Errorf("no hay portapapeles: instala pbcopy, wl-copy, xclip o xsel")
}

// ---- editing ----

func (m *model) newInput(value, placeholder string) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.SetValue(value)
	in.CursorEnd()
	in.TextStyle = textSt
	in.PlaceholderStyle = dimSt
	in.Focus()
	return in
}

func (m *model) openField(kind editKind, value, placeholder string) {
	m.edit = kind
	m.input = m.newInput(value, placeholder)
	if kind == editImport {
		m.input.ShowSuggestions = true
		m.input.CompletionStyle = dimSt
		m.input.SetSuggestions(pathSuggestions(value))
	}
}

func (m *model) newArea(value string, lineNumbers bool) {
	a := textarea.New()
	a.Prompt = ""
	a.ShowLineNumbers = lineNumbers
	a.CharLimit = 0
	a.MaxHeight = 0
	a.MaxWidth = 0
	a.FocusedStyle.CursorLine = lipgloss.NewStyle()
	a.FocusedStyle.Base = lipgloss.NewStyle()
	a.FocusedStyle.Text = textSt
	a.FocusedStyle.LineNumber = dimSt
	a.FocusedStyle.CursorLineNumber = accentSt
	a.BlurredStyle = a.FocusedStyle
	a.SetValue(value)
	a.Focus()
	m.area = a
	m.sizeArea()
}

// editSection opens the field for a section of the open request.
func (m *model) editSection(sec int) tea.Cmd {
	r := m.openReq
	if r == nil {
		return nil
	}
	m.editTo = r
	m.sec = sec
	if sec == secURL {
		m.openField(editURL, r.URL, "https://… o {{base_url}}/ruta")
		return nil
	}
	m.tab = sec
	m.edit = editArea
	m.newArea(sectionText(r, sec), sec == secBody)
	return nil
}

func sectionText(r *Request, sec int) string {
	switch sec {
	case secHeaders:
		var lines []string
		for _, h := range r.Headers {
			l := h.Key + ": " + h.Value
			if h.Off {
				l = "# " + l
			}
			lines = append(lines, l)
		}
		return strings.Join(lines, "\n")
	case secBody:
		return r.Body
	case secChecks:
		return strings.Join(r.Checks, "\n")
	}
	return r.URL
}

// applySection puts edited text back: headers are "Key: Value" lines (# leaves one off), checks one per line.
func applySection(r *Request, sec int, text string) {
	switch sec {
	case secURL:
		r.URL = strings.TrimSpace(strings.ReplaceAll(text, "\n", ""))
	case secHeaders:
		r.Headers = parseHeaders(text)
	case secBody:
		r.Body = text
	case secChecks:
		r.Checks = nil
		for _, l := range strings.Split(text, "\n") {
			if strings.TrimSpace(l) != "" {
				r.Checks = append(r.Checks, strings.TrimSpace(l))
			}
		}
	}
}

func parseHeaders(text string) []Header {
	var out []Header
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		off := false
		if strings.HasPrefix(l, "#") {
			off = true
			l = strings.TrimSpace(strings.TrimPrefix(l, "#"))
		}
		k, v, _ := strings.Cut(l, ":")
		out = append(out, Header{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v), Off: off})
	}
	return out
}

func parseVars(text string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			k, v, _ = strings.Cut(l, ":")
		}
		if k = strings.TrimSpace(k); k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func varsText(vars map[string]string) string {
	var lines []string
	for _, k := range sortedKeys(vars) {
		lines = append(lines, k+" = "+vars[k])
	}
	return strings.Join(lines, "\n")
}

// editVars opens the variables of the active environment, or of the suite without one.
func (m *model) editVars() tea.Cmd {
	if env := m.env(); env != nil {
		m.edit = editEnvVars
		m.newArea(varsText(env.Vars), false)
		return nil
	}
	s := m.curSuite()
	if s == nil {
		m.say("Sin entorno ni suite: v elige un entorno, A crea una suite", false)
		return nil
	}
	m.openSuite = s
	m.edit = editSuiteVars
	m.newArea(varsText(s.Vars), false)
	return nil
}

func (m *model) fieldKey(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	area := m.edit == editArea || m.edit == editEnvVars || m.edit == editSuiteVars
	switch {
	case s == "esc" && !area: // a one-line field: Esc cancels, nothing changes
		if m.edit == editFilter {
			m.filter = ""
			m.clampCursor()
		}
		if m.edit == editFind {
			m.find = ""
		}
		m.edit = editNone
		return nil
	case s == "esc" || s == "ctrl+s": // a text box keeps what was written
		return m.commitField()
	case s == "enter" && !area:
		return m.commitField()
	case s == "ctrl+e" && area && m.edit == editArea: // carry on in $EDITOR with what's written
		sec := m.sec
		applyLater := m.area.Value()
		m.edit = editNone
		return m.externalEditText(sec, applyLater)
	}
	cmd := m.updateField(k)
	switch m.edit {
	case editFilter:
		m.filter = m.input.Value()
		m.cursor = 0
		for i, r := range m.rows() { // the first request that matches
			if r.req != nil {
				m.cursor = i
				break
			}
		}
	case editFind:
		m.find = m.input.Value()
		m.findAt = 0
		m.jumpMatch(true)
	case editImport:
		m.input.SetSuggestions(pathSuggestions(m.input.Value()))
	}
	return cmd
}

func (m *model) updateField(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.edit {
	case editArea, editEnvVars, editSuiteVars:
		m.area, cmd = m.area.Update(msg)
	case editNone:
	default:
		m.input, cmd = m.input.Update(msg)
	}
	return cmd
}

// commitField saves what a field was opened for.
func (m *model) commitField() tea.Cmd {
	kind := m.edit
	m.edit = editNone
	val := m.input.Value()
	switch kind {
	case editURL, editArea:
		r := m.editTo
		if r == nil || m.openSuite == nil {
			return nil
		}
		sec := m.sec
		text := val
		if kind == editArea {
			text = m.area.Value()
		}
		if err := m.mutate(m.openSuite.slug, r.ID, func(_ *Suite, rq *Request) error {
			applySection(rq, sec, text)
			return nil
		}); err != nil {
			m.fail("guardar", err)
		}
	case editRename:
		name := strings.TrimSpace(val)
		if name == "" || m.openSuite == nil {
			return nil
		}
		if m.editTo != nil {
			id := m.editTo.ID
			if err := m.mutate(m.openSuite.slug, id, func(_ *Suite, rq *Request) error {
				rq.Name = name
				return nil
			}); err != nil {
				m.fail("renombrar", err)
			}
			return nil
		}
		if err := m.mutate(m.openSuite.slug, "", func(s *Suite, _ *Request) error {
			s.Name = name // the file keeps its name: renaming never moves or overwrites files
			return nil
		}); err != nil {
			m.fail("renombrar", err)
		}
	case editNewSuite:
		name := strings.TrimSpace(val)
		if name == "" {
			return nil
		}
		if findSuite(m.suites, name) != nil {
			m.say("Ya hay una suite "+name+": elige otro nombre", true)
			m.openField(editNewSuite, name, "nombre de la suite")
			return nil
		}
		s := &Suite{Name: name, Vars: map[string]string{"base_url": "http://localhost:3000"}}
		if err := s.save(); err != nil {
			m.fail("crear suite", err)
			return nil
		}
		m.reload()
		if live := m.suiteBySlug(s.slug); live != nil {
			m.cursorTo(live, nil)
			m.openSuite = live
		}
		m.focus = fList
		m.say("Creada "+name+" con base_url = http://localhost:3000 · a añade una petición, V cambia las variables", false)
	case editImport:
		path := expandHome(strings.TrimSpace(val))
		s, notes, err := importPostman(path, "")
		if err != nil {
			m.fail("importar", err)
			m.openField(editImport, val, "colección de Postman (.json)") // back where it was, with what was written
			return nil
		}
		m.reload()
		if live := m.suiteBySlug(s.slug); live != nil {
			m.cursorTo(live, nil)
		}
		note := fmt.Sprintf("Importada %q: %d peticiones, %d variables", s.Name, len(s.Requests), len(s.Vars))
		if len(notes) > 0 {
			note += " · " + strings.Join(notes, " · ")
		}
		m.say(note, false)
	case editEnvVars:
		env := m.env()
		if env == nil {
			return nil
		}
		env.Vars = parseVars(m.area.Value())
		if err := env.save(); err != nil {
			m.fail("guardar entorno", err)
			return nil
		}
		m.reload()
		m.say(fmt.Sprintf("Guardado el entorno %s: %d variables", env.Name, len(env.Vars)), false)
	case editSuiteVars:
		if m.openSuite == nil {
			return nil
		}
		vars := parseVars(m.area.Value())
		if err := m.mutate(m.openSuite.slug, "", func(s *Suite, _ *Request) error {
			s.Vars = vars
			return nil
		}); err != nil {
			m.fail("guardar variables", err)
			return nil
		}
		m.say(fmt.Sprintf("Guardadas %d variables de %s", len(vars), m.openSuite.Name), false)
	case editNewEnv:
		name := strings.TrimSpace(val)
		if name == "" {
			return nil
		}
		env := findEnv(m.envs, name)
		if env == nil {
			env = &Env{Name: name, Vars: map[string]string{}}
			if s := m.curSuite(); s != nil {
				if u, ok := s.Vars["base_url"]; ok {
					env.Vars["base_url"] = u
				}
			}
			if err := env.save(); err != nil {
				m.fail("crear entorno", err)
				return nil
			}
		}
		m.st.Env = env.Name
		m.saveState()
		m.reload()
		m.edit = editEnvVars
		m.newArea(varsText(env.Vars), false)
	case editFilter:
		m.filter = strings.TrimSpace(val)
	case editFind:
		m.find = val
	}
	return nil
}

// externalEdit opens a section of the request in $VISUAL/$EDITOR; the TUI waits and takes the text back.
func (m *model) externalEdit(sec int) tea.Cmd {
	if m.openReq == nil {
		return nil
	}
	return m.externalEditText(sec, sectionText(m.openReq, sec))
}

func (m *model) externalEditText(sec int, text string) tea.Cmd {
	ext := ".txt"
	if sec == secBody && strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[") {
		ext = ".json"
	}
	f, err := os.CreateTemp("", "postui-*"+ext)
	if err != nil {
		m.fail("editor", err)
		return nil
	}
	f.WriteString(text)
	f.Close()
	editor := firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], f.Name())...)
	req := m.openReq
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorDoneMsg{path: f.Name(), err: err, sec: sec, req: req}
	})
}

func (m *model) editorDone(msg editorDoneMsg) tea.Cmd {
	defer os.Remove(msg.path) // temporary files are private and go away
	if msg.err != nil {
		m.fail("editor", fmt.Errorf("el editor terminó con error: %v (se usa $VISUAL o $EDITOR)", msg.err))
		return nil
	}
	b, err := os.ReadFile(msg.path)
	if err != nil || m.openSuite == nil || msg.req == nil {
		return nil
	}
	text := strings.TrimRight(string(b), "\n")
	if msg.sec == secBody {
		text = string(b)
		text = strings.TrimSuffix(text, "\n")
	}
	if err := m.mutate(m.openSuite.slug, msg.req.ID, func(_ *Suite, rq *Request) error {
		applySection(rq, msg.sec, text)
		return nil
	}); err != nil {
		m.fail("guardar", err)
		return nil
	}
	m.say("Guardado "+secNames[msg.sec], false)
	return nil
}

// pathSuggestions completes a path like fish: entries of the folder that start with what's written (without
// minding capitals), hidden ones only when what's written starts with a dot.
func pathSuggestions(typed string) []string {
	full := expandHome(typed)
	dir, base := filepath.Split(full)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(n), strings.ToLower(base)) {
			continue
		}
		if !e.IsDir() && !strings.HasSuffix(strings.ToLower(n), ".json") {
			continue
		}
		s := typed[:len(typed)-len(base)] + n
		if e.IsDir() {
			s += "/"
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// ---- find in the response ----

func (m *model) jumpMatch(forward bool) {
	if m.find == "" || m.resp == nil {
		return
	}
	rows, _ := m.respRows(m.respInnerW())
	q := strings.ToLower(m.find)
	var hits []int
	for i, r := range rows {
		if strings.Contains(strings.ToLower(r), q) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return
	}
	if m.edit == editFind { // while typing: the first match from the top
		m.findAt = hits[0]
	} else if forward {
		m.findAt = hits[0]
		for _, h := range hits {
			if h > m.findAt0() {
				m.findAt = h
				break
			}
		}
	} else {
		m.findAt = hits[len(hits)-1]
		for i := len(hits) - 1; i >= 0; i-- {
			if hits[i] < m.findAt0() {
				m.findAt = hits[i]
				break
			}
		}
	}
	m.respScroll = max(0, m.findAt-m.respBodyH()/3) // in the top third, not at the edge
}

func (m *model) findAt0() int { return m.findAt }

// ---- modal, palette, environment picker ----

func (m *model) modalKey(s string) tea.Cmd {
	q := m.modal
	switch s {
	case "left", "right", "tab", "shift+tab", "h", "l":
		q.sel = 1 - q.sel
	case "enter", " ":
		return m.answer(q.sel == 1)
	case "s", "y":
		return m.answer(true)
	case "esc", "n", "q":
		return m.answer(false)
	}
	return nil
}

func (m *model) answer(yes bool) tea.Cmd {
	q := m.modal
	m.modal = nil
	if yes && q.run != nil {
		return q.run(m)
	}
	return nil
}

func (m *model) commands() []command {
	c := func(name, key string, run func(m *model) tea.Cmd) command { return command{name, key, run} }
	k := func(s string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd { return m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	}
	return []command{
		c("Enviar la petición", "s", k("s")),
		c("Ejecutar la suite entera", "S", k("S")),
		c("Añadir petición", "a", k("a")),
		c("Nueva suite", "A", k("A")),
		c("Importar colección de Postman", "i", k("i")),
		c("Elegir entorno", "v", k("v")),
		c("Variables del entorno o la suite", "V", k("V")),
		c("Nuevo entorno", "", func(m *model) tea.Cmd { m.openField(editNewEnv, "", "nombre del entorno"); return nil }),
		c("Variables de la suite", "", func(m *model) tea.Cmd {
			s := m.curSuite()
			if s == nil {
				return nil
			}
			m.openSuite = s
			m.edit = editSuiteVars
			m.newArea(varsText(s.Vars), false)
			return nil
		}),
		c("Copiar como curl", "c", k("c")),
		c("Copiar el body de la respuesta", "y", func(m *model) tea.Cmd { return m.copyBody() }),
		c("Buscar en la respuesta", "ctrl+f", func(m *model) tea.Cmd {
			m.focus = fResp
			m.rtab = rBody
			m.openField(editFind, m.find, "buscar en la respuesta")
			return nil
		}),
		c("Cambiar método", "m", func(m *model) tea.Cmd {
			if m.openReq != nil {
				return m.cycleMethod(m.openSuite, m.openReq, false)
			}
			return nil
		}),
		c("Renombrar", "r", k("r")),
		c("Borrar", "d", func(m *model) tea.Cmd { return m.deleteRow() }),
		c("Deshacer borrado", "u", k("u")),
		c("Editar en $EDITOR", "E", func(m *model) tea.Cmd { return m.externalEdit(m.sec) }),
		c("Mostrar u ocultar secretos", "o", k("o")),
		c("Buscar en las suites", "/", k("/")),
		c("Ensanchar la lista", "]", k("]")),
		c("Estrechar la lista", "[", k("[")),
		c("Reiniciar en el sitio", "ctrl+r", func(m *model) tea.Cmd { return m.key(tea.KeyMsg{Type: tea.KeyCtrlR}) }),
		c("Todas las teclas", "?", k("?")),
		c("Salir", "q", k("q")),
	}
}

func (m *model) openPalette() {
	in := m.newInput("", "acción…")
	m.pal = &palette{input: in}
}

// paletteMatches ranks commands by how they look like what's typed: name starts with it, then a word does, then
// it's inside.
func (m *model) paletteMatches() []command {
	q := fold(strings.TrimSpace(m.pal.input.Value()))
	all := m.commands()
	if q == "" {
		return all
	}
	var a, b, c []command
	for _, cmd := range all {
		n := fold(cmd.name)
		switch {
		case strings.HasPrefix(n, q):
			a = append(a, cmd)
		case strings.Contains(" "+n, " "+q):
			b = append(b, cmd)
		case strings.Contains(n, q) || cmd.key == q:
			c = append(c, cmd)
		}
	}
	return append(append(a, b...), c...)
}

func (m *model) paletteKey(k tea.KeyMsg) tea.Cmd {
	matches := m.paletteMatches()
	switch k.String() {
	case "esc":
		m.pal = nil
		return nil
	case "down", "ctrl+n", "tab":
		m.pal.sel = min(m.pal.sel+1, len(matches)-1)
		return nil
	case "up", "ctrl+p", "shift+tab":
		m.pal.sel = max(m.pal.sel-1, 0)
		return nil
	case "enter":
		if m.pal.sel < len(matches) {
			run := matches[m.pal.sel].run
			m.pal = nil
			return run(m)
		}
		return nil
	}
	var cmd tea.Cmd
	m.pal.input, cmd = m.pal.input.Update(k)
	m.pal.sel = 0
	return cmd
}

// pickerKey: the environment list is "Sin entorno", then each environment, then "+ Nuevo entorno".
func (m *model) pickerKey(s string) tea.Cmd {
	n := len(m.envs) + 2
	switch s {
	case "esc", "q", "v":
		m.picker = nil
	case "down", "j", "tab":
		m.picker.sel = (m.picker.sel + 1) % n
	case "up", "k", "shift+tab":
		m.picker.sel = (m.picker.sel + n - 1) % n
	case "enter", " ":
		return m.pick(m.picker.sel)
	case "V", "e":
		if m.picker.sel >= 1 && m.picker.sel <= len(m.envs) {
			m.pick(m.picker.sel)
			return m.editVars()
		}
	}
	return nil
}

func (m *model) pick(i int) tea.Cmd {
	m.picker = nil
	switch {
	case i == 0:
		m.st.Env = ""
		m.say("Sin entorno: se usan las variables de la suite", false)
	case i <= len(m.envs):
		m.st.Env = m.envs[i-1].Name
		m.say("Entorno: "+m.st.Env+" · V cambia sus variables", false)
	default:
		m.openField(editNewEnv, "", "nombre del entorno (local, staging…)")
		return nil
	}
	m.saveState()
	m.sig = dataSig()
	return nil
}

// ---- mouse ----

func (m *model) mouse(msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	x, y := msg.X, msg.Y
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		d := 3
		if msg.Button == tea.MouseButtonWheelUp {
			d = -3
		}
		return m.wheel(x, y, d) // scrolls what's under the pointer, not what has the focus
	case tea.MouseButtonLeft:
	default:
		return nil
	}
	if m.modal != nil || m.pal != nil || m.picker != nil || m.help {
		// a click outside a menu or a question closes it without doing anything
		m.modal, m.pal, m.picker, m.help = nil, nil, nil, false
		return nil
	}
	double := time.Since(m.lastClick.at) < 400*time.Millisecond && m.lastClick.x == x && m.lastClick.y == y
	m.lastClick.at, m.lastClick.x, m.lastClick.y = time.Now(), x, y
	if m.edit != editNone {
		return nil
	}
	for i := len(m.zones) - 1; i >= 0; i-- {
		z := m.zones[i]
		if y == z.y && x >= z.x0 && x < z.x1 {
			return z.run(m, double)
		}
	}
	return nil
}

func (m *model) wheel(x, y, d int) tea.Cmd {
	L := m.layout()
	switch {
	case L.list.contains(x, y):
		m.cursor = max(0, min(m.cursor+d, len(m.rows())-1))
	case L.resp.contains(x, y):
		if m.run != nil {
			m.run.scroll = max(0, m.run.scroll+d)
		} else {
			m.respScroll = max(0, m.respScroll+d)
		}
	case L.req.contains(x, y):
		m.reqScroll = max(0, m.reqScroll+d)
	}
	return nil
}
