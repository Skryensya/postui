package main

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool {
	return r.w > 0 && x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

type layout struct{ list, req, resp rect }

const narrowW = 72 // below this, one pane at a time

func (m *model) bodyH() int { return max(1, m.h-2) }

// compactRight: too short for the request and the response one above the other, so only the focused one shows.
func (m *model) compactRight() bool { return m.bodyH() < 20 }

// layout places the panes: the list on the left, the request over the response on the right. Narrow or short,
// it degrades in order: one right pane at a time, then one pane at a time.
func (m *model) layout() layout {
	var L layout
	bh := m.bodyH()
	top := 1
	rightX, rightW := 0, m.w
	if m.w >= narrowW {
		sw := max(20, min(m.st.SideW, m.w/2))
		L.list = rect{0, top, sw, bh}
		rightX, rightW = sw, m.w-sw
	} else if m.focus == fList || m.openReq == nil {
		L.list = rect{0, top, m.w, bh}
		return L
	}
	if m.compactRight() {
		if m.focus == fResp || m.run != nil && m.focus != fReq {
			L.resp = rect{rightX, top, rightW, bh}
		} else {
			L.req = rect{rightX, top, rightW, bh}
		}
		return L
	}
	rq := max(9, min(bh*2/5, bh-9))
	if m.edit == editArea && m.focus == fReq { // a text box being written gets the room
		rq = max(rq, bh*3/5)
	}
	L.req = rect{rightX, top, rightW, rq}
	L.resp = rect{rightX, top + rq, rightW, bh - rq}
	return L
}

func (m *model) respInnerW() int {
	L := m.layout()
	if L.resp.w == 0 {
		return max(10, m.w-4)
	}
	return max(10, L.resp.w-4)
}

func (m *model) respBodyH() int {
	L := m.layout()
	return max(1, L.resp.h-5)
}

func (m *model) sizeArea() {
	if m.w == 0 {
		return
	}
	switch m.edit {
	case editArea:
		L := m.layout()
		m.area.SetWidth(max(10, L.req.w-4))
		m.area.SetHeight(max(2, L.req.h-6))
	case editEnvVars, editSuiteVars:
		w, h := m.floatSize()
		m.area.SetWidth(w - 6)
		m.area.SetHeight(h - 6)
	}
}

func (m *model) floatSize() (int, int) {
	return max(30, min(80, m.w-6)), max(8, min(24, m.h-4))
}

func (m *model) View() string {
	if m.w == 0 || m.h == 0 {
		return ""
	}
	m.zones = m.zones[:0]
	screen := make([]string, m.h)
	screen[0] = m.topBar()
	L := m.layout()
	m.place(screen, L.list, m.listPane(L.list))
	m.place(screen, L.req, m.reqPane(L.req))
	m.place(screen, L.resp, m.respPane(L.resp))
	screen[m.h-1] = m.bottomLine()

	switch {
	case m.modal != nil:
		fade(screen)
		box, x, y := m.modalBox()
		overlay(screen, box, x, y)
	case m.help:
		fade(screen)
		box := m.helpBox()
		overlay(screen, box, max(0, (m.w-lipgloss.Width(box[0]))/2), 1)
	case m.pal != nil:
		fade(screen)
		box := m.paletteBox()
		overlay(screen, box, max(0, (m.w-lipgloss.Width(box[0]))/2), 2)
	case m.picker != nil:
		fade(screen)
		box := m.pickerBox()
		overlay(screen, box, max(0, (m.w-lipgloss.Width(box[0]))/2), max(1, (m.h-len(box))/3))
	case m.edit == editEnvVars || m.edit == editSuiteVars:
		fade(screen)
		box := m.varsBox()
		overlay(screen, box, max(0, (m.w-lipgloss.Width(box[0]))/2), max(1, (m.h-len(box))/2))
	case m.edit == editNewSuite || m.edit == editImport || m.edit == editNewEnv || (m.edit == editRename && m.focus == fList):
		fade(screen)
		box := m.promptBox()
		overlay(screen, box, max(0, (m.w-lipgloss.Width(box[0]))/2), max(1, (m.h-len(box))/3))
	}
	return settle(strings.Join(screen, "\n"), m.w, m.h)
}

func (m *model) place(screen []string, r rect, rows []string) {
	if r.w == 0 {
		return
	}
	for i, row := range rows {
		y := r.y + i
		if y <= 0 || y >= m.h-1 || i >= r.h {
			continue
		}
		cur := screen[y]
		left := fit(ansi.Truncate(cur, r.x, ""), r.x)
		screen[y] = left + "\x1b[0m" + row + "\x1b[0m"
	}
}

func (m *model) topBar() string {
	bar := lipgloss.NewStyle().Background(cBar)
	brand := lipgloss.NewStyle().Background(cAccent).Foreground(cOnAccent).Bold(true).Render(" " + glyph.brand + "postui ")
	envName := "sin entorno"
	envCol := cDim
	if e := m.env(); e != nil {
		envName = e.Name
		envCol = cAccent
	}
	envPill := lipgloss.NewStyle().Background(cBar).Foreground(envCol).Render(glyph.env + envName + " ")
	right := envPill
	if m.st.ShowSecrets {
		right = lipgloss.NewStyle().Background(cBar).Foreground(cWarn).Render("secretos visibles  ") + right
	}
	crumbs := ""
	if m.openSuite != nil && m.openReq != nil {
		crumbs = lipgloss.NewStyle().Background(cBar).Foreground(cDim).Render("  " + clean(m.openSuite.Name) + " › " + clean(m.openReq.Name))
	}
	gap := m.w - lipgloss.Width(brand) - lipgloss.Width(right)
	crumbs = ansi.Truncate(crumbs, max(0, gap), "…")
	m.zones = append(m.zones, zone{m.w - lipgloss.Width(envPill), m.w, 0, func(m *model, _ bool) tea.Cmd {
		m.picker = &envPicker{}
		return nil
	}})
	return brand + crumbs + bar.Render(strings.Repeat(" ", max(0, gap-lipgloss.Width(crumbs)))) + right
}

// ---- the list ----

func (m *model) listPane(r rect) []string {
	if r.w == 0 {
		return nil
	}
	inner := r.h - 2
	iw := r.w - 2
	rs := m.rows()
	var lines []string
	title := "Suites"
	if m.edit == editFilter {
		lines = append(lines, accentSt.Render(glyph.search)+m.inputView(iw-3))
		inner--
	} else if m.filter != "" {
		title = "Suites · " + glyph.search + clean(m.filter)
	}
	if m.cursor < m.listTop {
		m.listTop = m.cursor
	}
	if m.cursor >= m.listTop+inner {
		m.listTop = m.cursor - inner + 1
	}
	m.listTop = max(0, min(m.listTop, max(0, len(rs)-inner)))
	focused := m.focus == fList && m.edit != editFilter || m.edit == editFilter
	if len(rs) == 0 {
		lines = append(lines, dimSt.Render(" Nada coincide con "+clean(m.filter)), dimSt.Render(" esc limpia la búsqueda"))
	}
	for i := m.listTop; i < len(rs) && i < m.listTop+inner; i++ {
		rw := rs[i]
		sel := i == m.cursor
		var s string
		switch {
		case rw.add:
			s = dimSt.Render("  + Nueva suite")
		case rw.req == nil:
			icon := glyph.open
			if m.st.Collapsed[rw.suite.slug] && m.filter == "" {
				icon = glyph.closed
			}
			count := fmt.Sprint(len(rw.suite.Requests))
			name := ansi.Truncate(clean(rw.suite.Name), max(1, iw-6-len(count)), "…")
			s = " " + accentSt.Render(icon) + strongSt.Render(name)
			s += strings.Repeat(" ", max(1, iw-1-lipgloss.Width(s)-len(count))) + dimSt.Render(count)
		default:
			mark := "  "
			if m.openReq != nil && rw.req.ID == m.openReq.ID {
				mark = accentSt.Render("• ")
			}
			meth := lipgloss.NewStyle().Width(5).Render(methodBadge(methodShort(rw.req.Method)))
			s = "  " + mark + meth + textSt.Render(clean(rw.req.Name))
		}
		y := r.y + 1 + len(lines)
		idx := i
		m.zones = append(m.zones, zone{r.x + 1, r.x + r.w - 1, y, func(m *model, double bool) tea.Cmd {
			m.focus = fList
			m.cursor = idx
			row := m.rows()[idx]
			if row.req != nil || double || row.add {
				return m.activateRow(double)
			}
			return nil
		}})
		if sel {
			bar := " "
			if m.focus == fList {
				bar = accentSt.Render("▌")
			}
			s = bar + selSt.Render(fit(strings.TrimPrefix(s, " "), iw-1))
		}
		lines = append(lines, s)
	}
	if len(m.suites) == 0 && m.filter == "" {
		lines = append(lines, "", dimSt.Render(" A  nueva suite"), dimSt.Render(" i  importar de Postman"))
	}
	return frame(title, lines, r.w, r.h, focused)
}

// ---- the request ----

func (m *model) reqPane(r rect) []string {
	if r.w == 0 {
		return nil
	}
	focused := m.focus == fReq
	iw := r.w - 2
	if m.openReq == nil {
		lines := []string{"", dimSt.Render(" Elige una petición de la lista y pulsa ⏎"), dimSt.Render(" o a para añadir una")}
		return frame("Petición", lines, r.w, r.h, focused)
	}
	req := m.openReq
	vars := m.vars()
	var lines []string

	// The URL row: method, then the URL with its variables colored.
	mark := " "
	if focused && m.sec == secURL {
		mark = accentSt.Render("▌")
	}
	meth := methodBadge(req.Method)
	if m.edit == editURL {
		lines = append(lines, mark+meth+" "+m.inputView(iw-lipgloss.Width(meth)-3))
	} else {
		u := req.URL
		if u == "" {
			u = dimSt.Render("sin URL · e para escribirla")
		} else {
			u = colorVars(u, vars)
		}
		lines = append(lines, mark+meth+" "+u)
	}
	y0 := r.y + 1
	m.zones = append(m.zones, zone{r.x + 1, r.x + 1 + lipgloss.Width(meth) + 1, y0, func(m *model, _ bool) tea.Cmd {
		m.focus = fReq
		return m.cycleMethod(m.openSuite, m.openReq, false)
	}}, zone{r.x + 2 + lipgloss.Width(meth), r.x + r.w - 1, y0, func(m *model, double bool) tea.Cmd {
		m.focus, m.sec = fReq, secURL
		if double {
			return m.editSection(secURL)
		}
		return nil
	}})
	// What it resolves to, or which variables have no value.
	resolved, missing := vars.expand(req.URL)
	switch {
	case len(missing) > 0:
		lines = append(lines, "  "+errSt.Render("sin valor: "+strings.Join(missing, ", "))+dimSt.Render("  · V para darles valor"))
	case resolved != req.URL:
		lines = append(lines, "  "+dimSt.Render("→ "+clean(resolved)))
	default:
		lines = append(lines, "")
	}

	// Tabs.
	counts := []string{"", fmt.Sprint(len(activeHeaders(req))), bodyLabel(req.Body), fmt.Sprint(len(req.Checks))}
	tabs := " "
	x := r.x + 2
	for sec := secHeaders; sec <= secChecks; sec++ {
		label := fmt.Sprintf("%d %s", sec, secNames[sec])
		if counts[sec] != "" && counts[sec] != "0" {
			label += " " + counts[sec]
		}
		var st lipgloss.Style
		switch {
		case sec == m.tab && focused && m.sec == sec:
			st = lipgloss.NewStyle().Foreground(cAccent).Bold(true).Underline(true)
		case sec == m.tab:
			st = lipgloss.NewStyle().Foreground(cStrong).Bold(true).Underline(true)
		default:
			st = dimSt
		}
		t := st.Render(label)
		s := sec
		m.zones = append(m.zones, zone{x, x + lipgloss.Width(t), r.y + 3, func(m *model, double bool) tea.Cmd {
			m.focus, m.sec, m.tab, m.reqScroll = fReq, s, s, 0
			if double {
				return m.editSection(s)
			}
			return nil
		}})
		tabs += t + "   "
		x += lipgloss.Width(t) + 3
	}
	lines = append(lines, tabs, dimSt.Render(" "+strings.Repeat("─", max(0, iw-2))))

	avail := r.h - 2 - len(lines)
	if m.edit == editArea {
		for _, l := range strings.Split(m.area.View(), "\n") {
			lines = append(lines, " "+l)
		}
		return frame(m.reqTitle(), lines, r.w, r.h, true)
	}
	content := m.sectionRows(req, m.tab, iw-2, vars)
	m.reqScroll = max(0, min(m.reqScroll, len(content)-avail))
	for i := m.reqScroll; i < len(content) && i < m.reqScroll+avail; i++ {
		lines = append(lines, " "+content[i])
	}
	return frame(m.reqTitle(), lines, r.w, r.h, focused)
}

func (m *model) reqTitle() string {
	t := clean(m.openReq.Name)
	if m.edit == editRename && m.focus != fList {
		return "Petición · " + m.input.Value()
	}
	return t
}

func activeHeaders(r *Request) []Header {
	var out []Header
	for _, h := range r.Headers {
		if !h.Off && h.Key != "" {
			out = append(out, h)
		}
	}
	return out
}

func bodyLabel(b string) string {
	if strings.TrimSpace(b) == "" {
		return ""
	}
	t := strings.TrimSpace(b)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return "JSON"
	}
	return humanSize(len(b))
}

// sectionRows is what a tab shows when it isn't being edited.
func (m *model) sectionRows(r *Request, sec, w int, vars Vars) []string {
	var out []string
	empty := func(what, example string) []string {
		return []string{dimSt.Render(what + " · e para escribir"), dimSt.Render(example)}
	}
	switch sec {
	case secHeaders:
		if len(r.Headers) == 0 {
			return empty("Sin headers", "Una línea por header: Authorization: Bearer {{token}}  (# delante lo desactiva)")
		}
		for _, h := range r.Headers {
			val := h.Value
			if secretName(h.Key) && !m.st.ShowSecrets {
				val = maskVars(val)
			}
			line := lipgloss.NewStyle().Foreground(cKey).Render(clean(h.Key)) + dimSt.Render(": ") + colorVars(val, vars)
			if h.Off {
				line = dimSt.Render("# " + clean(h.Key) + ": " + clean(val))
			}
			out = append(out, line)
		}
	case secBody:
		if strings.TrimSpace(r.Body) == "" {
			return empty("Sin body", "Un JSON se envía con Content-Type: application/json. E lo abre en tu $EDITOR.")
		}
		rows, _ := wrapLines(prettyBodyKeepVars(r.Body), w)
		for _, l := range rows {
			if strings.Contains(l, "{{") {
				out = append(out, colorVars(l, vars))
			} else {
				out = append(out, colorJSON(l))
			}
		}
	case secChecks:
		if len(r.Checks) == 0 {
			return []string{
				dimSt.Render("Sin checks · e para escribir, uno por línea:"),
				dimSt.Render("  status == 200          time < 500"),
				dimSt.Render("  json data.id exists    body contains ok"),
				dimSt.Render("  set token = data.token   (para las siguientes)"),
			}
		}
		var res map[string]CheckResult
		if m.resp != nil {
			res = map[string]CheckResult{}
			for _, c := range m.resp.Checks {
				res[c.Check] = c
			}
		}
		for _, c := range r.Checks {
			mark := dimSt.Render("· ")
			if cr, ok := res[strings.TrimSpace(c)]; ok {
				if cr.OK {
					mark = accentSt.Render(glyph.ok)
				} else {
					mark = errSt.Render(glyph.fail)
				}
			}
			out = append(out, mark+textSt.Render(clean(c)))
		}
	}
	return out
}

// prettyBodyKeepVars indents a JSON body for reading, if it parses as it is.
func prettyBodyKeepVars(b string) string { return prettyBody(b) }

// maskVars hides a secret value but keeps {{variables}} readable, since they say nothing by themselves.
func maskVars(s string) string {
	if varRe.MatchString(s) && strings.TrimSpace(varRe.ReplaceAllString(s, "")) == "" {
		return s
	}
	if strings.HasPrefix(s, "Bearer ") {
		rest := strings.TrimPrefix(s, "Bearer ")
		if varRe.MatchString(rest) && varRe.ReplaceAllString(rest, "") == "" {
			return s
		}
		return "Bearer " + mask(rest)
	}
	return mask(s)
}

// ---- the response ----

func (m *model) respPane(r rect) []string {
	if r.w == 0 {
		return nil
	}
	if m.run != nil {
		return m.runPane(r)
	}
	focused := m.focus == fResp
	iw := r.w - 2
	title := "Respuesta"
	if m.sending {
		title += fmt.Sprintf(" · enviando… %.1f s · esc cancela", time.Since(m.sendStart).Seconds())
	}
	if m.edit == editFind {
		title = "Respuesta · " + glyph.search + m.input.Value()
	} else if m.find != "" {
		title += " · " + glyph.search + clean(m.find) + " (n/N)"
	}
	res := m.resp
	if res == nil {
		lines := []string{""}
		if m.openReq != nil {
			lines = append(lines, dimSt.Render(" Todavía no se ha enviado · s para enviar"))
		}
		return frame(title, lines, r.w, r.h, focused)
	}
	var lines []string
	if res.Error != "" {
		lines = append(lines, " "+errSt.Bold(true).Render("No hubo respuesta"), "")
		for _, l := range strings.Split(ansi.Wrap(res.Error, iw-2, ""), "\n") {
			lines = append(lines, " "+textSt.Render(l))
		}
		lines = append(lines, "", dimSt.Render(" "+clean(res.Method+" "+res.URL)))
		return frame(title, lines, r.w, r.h, focused)
	}
	// Status line.
	ok, total := 0, len(res.Checks)
	for _, c := range res.Checks {
		if c.OK {
			ok++
		}
	}
	status := " " + statusStyle(res.Status).Render(fmt.Sprintf("%d %s", res.Status, res.StatusText)) +
		dimSt.Render(" · "+humanTime(res.Millis)+" · "+humanSize(res.Size))
	if total > 0 {
		st := accentSt
		if ok < total {
			st = errSt
		}
		status += dimSt.Render(" · ") + st.Render(fmt.Sprintf("checks %d/%d", ok, total))
	}
	if res.Truncated {
		status += warnSt.Render(" · cortada")
	}
	if ago := time.Since(res.At); ago > time.Minute && !res.At.IsZero() {
		status += dimSt.Render(" · " + agoText(ago))
	}
	lines = append(lines, status)

	// Tabs.
	labels := []string{"1 Body", fmt.Sprintf("2 Headers %d", len(res.Headers)), "3 Checks"}
	if total > 0 {
		labels[2] = fmt.Sprintf("3 Checks %d/%d", ok, total)
	}
	tabs := " "
	x := r.x + 2
	for i, l := range labels {
		st := dimSt
		if i == m.rtab {
			st = lipgloss.NewStyle().Foreground(cStrong).Bold(true).Underline(true)
			if focused {
				st = st.Foreground(cAccent)
			}
		}
		t := st.Render(l)
		tab := i
		m.zones = append(m.zones, zone{x, x + lipgloss.Width(t), r.y + 2, func(m *model, _ bool) tea.Cmd {
			m.focus, m.rtab, m.respScroll = fResp, tab, 0
			return nil
		}})
		tabs += t + "   "
		x += lipgloss.Width(t) + 3
	}
	lines = append(lines, tabs, dimSt.Render(" "+strings.Repeat("─", max(0, iw-2))))

	avail := r.h - 2 - len(lines)
	rows, colored := m.respRows(iw - 2)
	m.respScroll = max(0, min(m.respScroll, len(rows)-avail))
	for i := m.respScroll; i < len(rows) && i < m.respScroll+avail; i++ {
		s := colored(i)
		lines = append(lines, " "+s)
	}
	if len(rows) > avail && avail > 0 { // where you are, when it doesn't all fit
		pct := 100
		if len(rows)-avail > 0 {
			pct = m.respScroll * 100 / (len(rows) - avail)
		}
		title += fmt.Sprintf(" · %d%%", pct)
	}
	return frame(title, lines, r.w, r.h, focused)
}

// respRows is the open response tab as plain rows of width w, and how to paint each one.
func (m *model) respRows(w int) ([]string, func(i int) string) {
	res := m.resp
	if res == nil {
		return nil, nil
	}
	switch m.rtab {
	case rHeaders:
		var rows []string
		for _, h := range res.Headers {
			rows = append(rows, clean(h[0])+": "+clean(h[1]))
		}
		return rows, func(i int) string {
			k, v, _ := strings.Cut(rows[i], ": ")
			return lipgloss.NewStyle().Foreground(cKey).Render(k) + dimSt.Render(": ") + textSt.Render(v)
		}
	case rChecks:
		var rows []string
		var oks []bool
		if len(res.Checks) == 0 {
			rows = []string{"Esta petición no tiene checks. En la pestaña Checks de arriba se escriben, uno por línea."}
			oks = []bool{true}
		}
		for _, c := range res.Checks {
			rows = append(rows, checkLine(c))
			oks = append(oks, c.OK)
		}
		for k, v := range res.Set {
			rows = append(rows, "  → "+k+" = "+short(v))
			oks = append(oks, true)
		}
		return rows, func(i int) string {
			if !oks[i] {
				return errSt.Render(rows[i])
			}
			if strings.HasPrefix(rows[i], "  ✓") {
				return accentSt.Render(rows[i])
			}
			return textSt.Render(rows[i])
		}
	}
	c := &m.bodyCache
	if c.res != res || c.w != w || c.tb != m.rtab {
		body := prettyBody(res.Body)
		if body == "" {
			body = "(sin body)"
		}
		c.rows, c.src = wrapLines(body, w)
		c.res, c.w, c.tb = res, w, m.rtab
	}
	rows := c.rows
	isJSON := strings.HasPrefix(strings.TrimSpace(res.Body), "{") || strings.HasPrefix(strings.TrimSpace(res.Body), "[")
	return rows, func(i int) string {
		if m.find != "" && strings.Contains(strings.ToLower(rows[i]), strings.ToLower(m.find)) {
			return highlight(rows[i], m.find, i == m.findAt)
		}
		if isJSON {
			return colorJSON(rows[i])
		}
		return textSt.Render(rows[i])
	}
}

func (m *model) runPane(r rect) []string {
	run := m.run
	focused := m.focus == fResp
	done, pass, fail := 0, 0, 0
	for _, res := range run.results {
		if res == nil {
			continue
		}
		done++
		if res.passed() {
			pass++
		} else {
			fail++
		}
	}
	title := fmt.Sprintf("Suite %s · %d/%d", clean(run.suite.Name), done, len(run.results))
	if !run.done {
		title += " · ejecutando… esc cancela"
	} else {
		title += fmt.Sprintf(" · %d pasaron, %d fallaron", pass, fail)
	}
	iw := r.w - 2
	var lines []string
	type item struct {
		text string
		req  int
	}
	var items []item
	for i, req := range run.suite.Requests {
		res := run.results[i]
		var mark, tail string
		switch {
		case res == nil && !run.done && i == run.next:
			mark = warnSt.Render(glyph.clock)
		case res == nil:
			mark = dimSt.Render("· ")
		case res.passed():
			mark = accentSt.Render(glyph.ok)
		default:
			mark = errSt.Render(glyph.fail)
		}
		if res != nil {
			if res.Error != "" {
				tail = errSt.Render(short(res.Error))
			} else {
				tail = statusStyle(res.Status).Render(fmt.Sprint(res.Status)) + dimSt.Render(" · "+humanTime(res.Millis))
			}
		}
		meth := lipgloss.NewStyle().Width(5).Render(methodBadge(methodShort(req.Method)))
		left := mark + meth + textSt.Render(clean(req.Name))
		line := left + strings.Repeat(" ", max(1, iw-3-lipgloss.Width(left)-lipgloss.Width(tail))) + tail
		items = append(items, item{line, i})
		if res != nil {
			for _, c := range res.Checks {
				if !c.OK {
					items = append(items, item{"    " + errSt.Render(checkLine(c)), i})
				}
			}
		}
	}
	avail := r.h - 2
	// keep the selected request in sight
	selRow := 0
	for k, it := range items {
		if it.req == run.sel {
			selRow = k
			break
		}
	}
	if selRow < run.scroll {
		run.scroll = selRow
	}
	if selRow >= run.scroll+avail {
		run.scroll = selRow - avail + 1
	}
	run.scroll = max(0, min(run.scroll, len(items)-avail))
	for k := run.scroll; k < len(items) && k < run.scroll+avail; k++ {
		it := items[k]
		s := " " + it.text
		if it.req == run.sel && (k == 0 || items[k-1].req != it.req) {
			bar := " "
			if focused {
				bar = accentSt.Render("▌")
			}
			s = bar + selSt.Render(fit(it.text, iw-1))
		}
		y := r.y + 1 + len(lines)
		idx := it.req
		m.zones = append(m.zones, zone{r.x + 1, r.x + r.w - 1, y, func(m *model, double bool) tea.Cmd {
			m.focus = fResp
			m.run.sel = idx
			if double {
				return m.runKey("enter")
			}
			return nil
		}})
		lines = append(lines, s)
	}
	return frame(title, lines, r.w, r.h, focused)
}

func agoText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("hace %d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	}
	return fmt.Sprintf("hace %d días", int(d.Hours()/24))
}

// ---- the bottom line ----

func (m *model) bottomLine() string {
	if m.note != "" {
		st := textSt
		if m.noteErr {
			st = errSt
		}
		return " " + st.Render(clean(m.note))
	}
	return hints(m.keyHints(), m.w)
}

// keyHints are the keys that work right now.
func (m *model) keyHints() [][2]string {
	switch {
	case m.modal != nil:
		return [][2]string{{"←→", "elegir"}, {"⏎", "aceptar"}, {"esc", "cancelar"}}
	case m.help:
		return [][2]string{{"esc", "cerrar"}}
	case m.pal != nil:
		return [][2]string{{"↑↓", "elegir"}, {"⏎", "ejecutar"}, {"esc", "cerrar"}}
	case m.picker != nil:
		return [][2]string{{"↑↓", "elegir"}, {"⏎", "usar"}, {"V", "variables"}, {"esc", "cerrar"}}
	case m.edit == editArea:
		return [][2]string{{"esc", "listo"}, {"ctrl+e", "en $EDITOR"}, {"⏎", "nueva línea"}}
	case m.edit == editEnvVars || m.edit == editSuiteVars:
		return [][2]string{{"esc", "guardar"}, {"⏎", "nueva línea"}}
	case m.edit == editImport:
		return [][2]string{{"⏎", "importar"}, {"tab", "completar"}, {"↑↓", "otras"}, {"esc", "cancelar"}}
	case m.edit == editFilter:
		return [][2]string{{"⏎", "conservar"}, {"esc", "limpiar"}}
	case m.edit == editFind:
		return [][2]string{{"⏎", "listo"}, {"esc", "limpiar"}}
	case m.edit != editNone:
		return [][2]string{{"⏎", "guardar"}, {"esc", "cancelar"}, {"⌥←→", "palabra"}, {"ctrl+u", "borrar"}}
	}
	var h [][2]string
	switch m.focus {
	case fList:
		r := m.curRow()
		switch {
		case r != nil && r.req != nil:
			h = append(h, [2]string{"⏎", "abrir"}, [2]string{"s", "enviar"}, [2]string{"S", "suite"}, [2]string{"a", "añadir"},
				[2]string{"r", "renombrar"}, [2]string{"d", "borrar"}, [2]string{"J/K", "mover"})
		case r != nil && r.suite != nil:
			h = append(h, [2]string{"⏎", "plegar"}, [2]string{"S", "ejecutar"}, [2]string{"a", "añadir"}, [2]string{"r", "renombrar"}, [2]string{"d", "borrar"})
		default:
			h = append(h, [2]string{"A", "nueva suite"}, [2]string{"i", "importar"})
		}
	case fReq:
		h = append(h, [2]string{"s", "enviar"}, [2]string{"e", "editar " + strings.ToLower(secNames[m.sec])}, [2]string{"tab", "sección"},
			[2]string{"m", "método"}, [2]string{"E", "$EDITOR"}, [2]string{"c", "curl"})
	case fResp:
		if m.run != nil {
			h = append(h, [2]string{"⏎", "abrir"}, [2]string{"S", "otra vez"}, [2]string{"esc", "cerrar"})
		} else {
			h = append(h, [2]string{"s", "reenviar"}, [2]string{"tab", "pestaña"}, [2]string{"ctrl+f", "buscar"}, [2]string{"y", "copiar"})
			if m.find != "" {
				h = append(h, [2]string{"n/N", "coincidencia"})
			}
		}
	}
	if m.undo != nil && len(m.undo) > 0 {
		h = append(h, [2]string{"u", "deshacer"})
	}
	return append(h, [2]string{"v", "entorno"}, [2]string{"V", "variables"}, [2]string{"o", "secretos"},
		[2]string{"/", "buscar"}, [2]string{":", "acciones"}, [2]string{"?", "teclas"}, [2]string{"q", "salir"})
}

func (m *model) inputView(w int) string {
	m.input.Width = max(1, w)
	return m.input.View()
}

// ---- floating windows ----

func (m *model) modalBox() ([]string, int, int) {
	q := m.modal
	edge, fill := cAccent, cAccent
	if q.danger {
		edge, fill = cError, cError
	}
	w := max(26, min(58, m.w-6))
	inner := w - 6
	var body []string
	body = append(body, lipgloss.NewStyle().Foreground(edge).Bold(true).Render(ansi.Truncate(q.title, inner, "…")), "")
	for _, ln := range strings.Split(ansi.Wrap(q.text, inner, ""), "\n") {
		body = append(body, textSt.Render(ln))
	}
	body = append(body, "")
	button := func(label string, chosen, primary bool) string {
		st := lipgloss.NewStyle().Foreground(cText).Border(lipgloss.RoundedBorder()).BorderForeground(cGray).Padding(0, 1)
		if chosen {
			st = st.BorderForeground(cStrong).Foreground(cStrong).Bold(true)
			if primary {
				st = st.BorderForeground(fill).Foreground(fill)
			}
		}
		return st.Render(label)
	}
	btns := lipgloss.JoinHorizontal(lipgloss.Top, button("Cancelar", q.sel == 0, false), "  ", button(q.yes, q.sel == 1, true))
	lead := max(0, inner-lipgloss.Width(btns))
	for _, l := range strings.Split(btns, "\n") {
		body = append(body, strings.Repeat(" ", lead)+l)
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(edge).Padding(1, 2).Width(w - 2).
		Render(strings.Join(body, "\n"))
	rows := strings.Split(box, "\n")
	x, y := max(0, (m.w-w)/2), max(0, (m.h-len(rows))/2)
	// clicks on the buttons
	by := y + 1 + 1 + len(body) - 2
	bx := x + 3 + lead
	cw := lipgloss.Width(button("Cancelar", false, false))
	yw := lipgloss.Width(button(q.yes, false, true))
	m.zones = append(m.zones,
		zone{bx, bx + cw, by, func(m *model, _ bool) tea.Cmd { return m.answer(false) }},
		zone{bx + cw + 2, bx + cw + 2 + yw, by, func(m *model, _ bool) tea.Cmd { return m.answer(true) }})
	return rows, x, y
}

func (m *model) floatFrame(title string, body []string, w int, color ac) []string {
	return frameIn(title, body, w, len(body)+2, color, color)
}

func (m *model) promptBox() []string {
	w := max(30, min(70, m.w-6))
	title := map[editKind]string{editNewSuite: "Nueva suite", editImport: "Importar colección de Postman", editNewEnv: "Nuevo entorno", editRename: "Renombrar"}[m.edit]
	body := []string{"", " " + m.inputView(w-4), ""}
	if m.edit == editImport {
		body = append(body, dimSt.Render(" Postman: ··· en la colección › Export › v2.1"))
	}
	return m.floatFrame(title, body, w, cAccent)
}

func (m *model) varsBox() []string {
	w, h := m.floatSize()
	title := "Variables"
	switch m.edit {
	case editEnvVars:
		if e := m.env(); e != nil {
			title = "Variables · entorno " + clean(e.Name)
		}
	case editSuiteVars:
		if m.openSuite != nil {
			title = "Variables · suite " + clean(m.openSuite.Name)
		}
	}
	body := []string{dimSt.Render(" nombre = valor, una por línea · se usan como {{nombre}}"), ""}
	for _, l := range strings.Split(m.area.View(), "\n") {
		body = append(body, " "+l)
	}
	for len(body) < h-2 {
		body = append(body, "")
	}
	return m.floatFrame(title, body, w, cAccent)
}

func (m *model) pickerBox() []string {
	w := max(30, min(50, m.w-6))
	var body []string
	items := []string{"Sin entorno"}
	for _, e := range m.envs {
		items = append(items, clean(e.Name)+dimSt.Render(fmt.Sprintf("  %d variables", len(e.Vars))))
	}
	items = append(items, dimSt.Render("+ Nuevo entorno"))
	for i, it := range items {
		active := (i == 0 && m.env() == nil) || (i > 0 && i <= len(m.envs) && fold(m.envs[i-1].Name) == fold(m.st.Env))
		mark := "  "
		if active {
			mark = accentSt.Render("• ")
		}
		s := mark + it
		if i == m.picker.sel {
			s = accentSt.Render("▌") + selSt.Render(fit(s, w-3))
		} else {
			s = " " + s
		}
		body = append(body, s)
	}
	return m.floatFrame("Entorno", body, w, cAccent)
}

func (m *model) paletteBox() []string {
	w := max(30, min(64, m.w-6))
	body := []string{" " + accentSt.Render(": ") + m.pal.input.View(), ""}
	matches := m.paletteMatches()
	maxRows := max(3, min(14, m.h-8))
	start := max(0, m.pal.sel-maxRows+1)
	for i := start; i < len(matches) && i < start+maxRows; i++ {
		c := matches[i]
		key := dimSt.Render(c.key)
		name := textSt.Render(c.name)
		s := " " + name + strings.Repeat(" ", max(1, w-4-lipgloss.Width(name)-lipgloss.Width(key))) + key
		if i == m.pal.sel {
			s = accentSt.Render("▌") + selSt.Render(fit(strings.TrimPrefix(s, " "), w-3))
		}
		body = append(body, s)
	}
	if len(matches) == 0 {
		body = append(body, dimSt.Render(" Ninguna acción se llama así"))
	}
	return m.floatFrame("Acciones", body, w, cAccent)
}

// helpBox is a reference page, not a manual: short entries under few titles, in as many columns as fit.
func (m *model) helpBox() []string {
	groups := []struct {
		title string
		keys  [][2]string
	}{
		{"Peticiones", [][2]string{{"s", "enviar"}, {"S", "ejecutar la suite"}, {"a", "añadir petición"}, {"A", "nueva suite"},
			{"r", "renombrar"}, {"d", "borrar (u deshace)"}, {"J K", "mover en la suite"}, {"m M", "método"}, {"c", "copiar como curl"}}},
		{"Editar", [][2]string{{"tab", "URL · Headers · Body · Checks"}, {"1-4", "ir a una sección"}, {"e ⏎", "editar aquí"}, {"E", "en $EDITOR"},
			{"esc", "listo (texto) / cancelar (línea)"}, {"ctrl+e", "seguir en $EDITOR"}}},
		{"Respuesta", [][2]string{{"tab 1-3", "Body · Headers · Checks"}, {"j k g G", "desplazar"}, {"ctrl+f", "buscar"}, {"n N", "coincidencias"}, {"y", "copiar body"}}},
		{"Variables", [][2]string{{"v", "elegir entorno"}, {"V", "editar variables"}, {"o", "mostrar secretos"}, {"{{x}}", "usar una variable"}, {"{{$env.X}}", "del shell"}}},
		{"Moverse", [][2]string{{"← →", "lista · petición · respuesta"}, {"↑ ↓ j k", "moverse"}, {"/", "buscar en las suites"}, {":", "acciones"},
			{"[ ]", "ancho de la lista"}, {"esc", "atrás"}, {"i", "importar de Postman"}, {"ctrl+r", "reiniciar"}, {"q", "salir"}}},
	}
	colW := 38
	cols := max(1, min(len(groups), (m.w-4)/colW))
	var colRows [][]string
	for i := 0; i < cols; i++ {
		colRows = append(colRows, nil)
	}
	for i, g := range groups { // fill columns in order, each group whole
		c := i % cols
		if cols > 1 {
			c = shortest(colRows)
		}
		colRows[c] = append(colRows[c], accentSt.Bold(true).Render(g.title))
		for _, k := range g.keys {
			colRows[c] = append(colRows[c], fit(strongSt.Render(k[0]), 11)+dimSt.Render(k[1]))
		}
		colRows[c] = append(colRows[c], "")
	}
	height := 0
	for _, c := range colRows {
		height = max(height, len(c))
	}
	var body []string
	for i := 0; i < height; i++ {
		line := " "
		for _, c := range colRows {
			s := ""
			if i < len(c) {
				s = c[i]
			}
			line += fit(s, colW)
		}
		body = append(body, line)
	}
	body = append(body, dimSt.Render(" Checks: status == 200 · time < 500 · body contains x · header X exists · json a.b == 1 · set t = a.token"))
	w := min(m.w-2, cols*colW+4)
	maxH := m.h - 3
	if len(body) > maxH-2 {
		body = body[:maxH-2]
	}
	return m.floatFrame("Teclas", body, w, cAccent)
}

func shortest(cols [][]string) int {
	best := 0
	for i, c := range cols {
		if len(c) < len(cols[best]) {
			best = i
		}
	}
	return best
}
