package main

// The look is the one gowa and rymus share: a ribbon bar on top, rounded panes with the title in the border
// (accent when focused, gray otherwise), the selected row marked with ▌, and a bottom line of the keys that work
// right now. Every frame is exactly the window's height × width.

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type ac = lipgloss.AdaptiveColor

var (
	cAccent   = ac{Dark: "#a6d189", Light: "#5e764d"}
	cOnAccent = ac{Dark: "#000000", Light: "#ffffff"}
	cGray     = ac{Dark: "#5a5a5a", Light: "#b2b2b2"}
	cBar      = ac{Dark: "#1c1c1c", Light: "#e8e8ea"}
	cRib      = ac{Dark: "#303034", Light: "#d8d8de"}
	cText     = ac{Dark: "#d0d0d0", Light: "#2d2d30"}
	cStrong   = ac{Dark: "#ffffff", Light: "#000000"}
	cDim      = ac{Dark: "#828282", Light: "#8a8a8a"}
	cError    = ac{Dark: "#e82424", Light: "#c01c1c"}
	cWarn     = ac{Dark: "#e5c890", Light: "#b07d12"}

	// Methods in the colors Postman gives them, so they read the same.
	cMethod = map[string]ac{
		"GET":     {Dark: "#a6d189", Light: "#40a02b"},
		"POST":    {Dark: "#e5c890", Light: "#b07d12"},
		"PUT":     {Dark: "#8caaee", Light: "#1e66f5"},
		"PATCH":   {Dark: "#ca9ee6", Light: "#8839ef"},
		"DELETE":  {Dark: "#e78284", Light: "#d20f39"},
		"HEAD":    {Dark: "#81c8be", Light: "#179299"},
		"OPTIONS": {Dark: "#f4b8e4", Light: "#ea76cb"},
	}

	// JSON in the response.
	cKey = ac{Dark: "#8caaee", Light: "#1e66f5"}
	cStr = ac{Dark: "#a6d189", Light: "#40a02b"}
	cNum = ac{Dark: "#ef9f76", Light: "#fe640b"}
	cLit = ac{Dark: "#ca9ee6", Light: "#8839ef"}

	dimSt      = lipgloss.NewStyle().Foreground(cDim)
	textSt     = lipgloss.NewStyle().Foreground(cText)
	strongSt   = lipgloss.NewStyle().Foreground(cStrong).Bold(true)
	accentSt   = lipgloss.NewStyle().Foreground(cAccent)
	errSt      = lipgloss.NewStyle().Foreground(cError)
	warnSt     = lipgloss.NewStyle().Foreground(cWarn)
	selSt      = lipgloss.NewStyle().Background(cRib)
	matchSt    = lipgloss.NewStyle().Background(cWarn).Foreground(cOnAccent)
	curMatchSt = lipgloss.NewStyle().Background(cAccent).Foreground(cOnAccent).Bold(true)
)

// The interface draws no emojis. Decoration uses Nerd Font glyphs and POSTUI_PLAIN=1 swaps them for plain symbols;
// every icon takes two cells so columns never shift.
var plainGlyphs = os.Getenv("POSTUI_PLAIN") != ""

type glyphSet struct{ brand, open, closed, env, ok, fail, clock, lock, search string }

var glyph = map[bool]glyphSet{
	true:  {brand: "", open: "▾ ", closed: "▸ ", env: "◆ ", ok: "✓ ", fail: "✗ ", clock: "… ", lock: "• ", search: "/ "},
	false: {brand: "\uf1d8 ", open: " ", closed: " ", env: " ", ok: "✓ ", fail: "✗ ", clock: " ", lock: " ", search: " "},
}[plainGlyphs]

// flat keeps s on one row: line breaks and tabs become spaces, other control characters go. Escape sequences stay.
func flat(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\x1b':
			return r
		case r == '\n' || r == '\r' || r == '\t' || r == '\v' || r == '\f':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, s)
}

// clean drops every control character, escape included: text from a server or a file can't drive the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, s)
}

// fit truncates s to w columns and pads it to exactly w.
func fit(s string, w int) string {
	s = ansi.Truncate(flat(s), max(0, w), "…")
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

// settle makes a screen exactly h rows of exactly w columns.
func settle(screen string, w, h int) string {
	rows := strings.Split(screen, "\n")
	if h > 0 {
		rows = append(rows, make([]string, max(0, h-len(rows)))...)[:h]
	}
	for i, r := range rows {
		rows[i] = fit(r, w)
	}
	return strings.Join(rows, "\n")
}

// frame draws a rounded pane w×h with the title in its top border.
func frame(title string, inner []string, w, h int, focused bool) []string {
	color, tcol := cGray, cText
	if focused {
		color, tcol = cAccent, cAccent
	}
	return frameIn(title, inner, w, h, color, tcol)
}

func frameIn(title string, inner []string, w, h int, color, tcol ac) []string {
	if w < 4 || h < 2 {
		return make([]string, max(0, h))
	}
	b := lipgloss.NewStyle().Foreground(color)
	t := ansi.Truncate(title, max(0, w-5), "…")
	out := []string{b.Render("╭─ ") + lipgloss.NewStyle().Foreground(tcol).Bold(true).Render(t) +
		b.Render(" "+strings.Repeat("─", max(0, w-5-lipgloss.Width(t)))+"╮")}
	side := b.Render("│")
	for i := 0; i < h-2; i++ {
		s := ""
		if i < len(inner) {
			s = inner[i]
		}
		out = append(out, side+fit(s, w-2)+side)
	}
	return append(out, b.Render("╰"+strings.Repeat("─", max(0, w-2))+"╯"))
}

// hints is the bottom line: key + label pairs, as many as fit; the rest are cut, never squeezed.
func hints(pairs [][2]string, w int) string {
	s, n := " ", 1
	for _, p := range pairs {
		cost := lipgloss.Width(p[0]) + lipgloss.Width(p[1]) + 4
		if n+cost > w {
			break
		}
		s += accentSt.Bold(true).Render(p[0]) + " " + dimSt.Render(p[1]) + "   "
		n += cost
	}
	return s
}

// overlay draws box over screen with its top-left corner at x, y.
func overlay(screen []string, box []string, x, y int) {
	for i, row := range box {
		if y+i < 0 || y+i >= len(screen) {
			continue
		}
		s := screen[y+i]
		w := lipgloss.Width(row)
		left := ansi.Truncate(s, x, "")
		left += strings.Repeat(" ", max(0, x-lipgloss.Width(left)))
		screen[y+i] = left + "\x1b[0m" + row + "\x1b[0m" + ansi.TruncateLeft(s, x+w, "")
	}
}

// fade grays out what is under a floating window or a modal.
func fade(screen []string) {
	st := lipgloss.NewStyle().Foreground(cGray)
	for i, row := range screen {
		screen[i] = st.Render(ansi.Strip(row))
	}
}

func methodBadge(m string) string {
	c, ok := cMethod[m]
	if !ok {
		c = cDim
	}
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render(m)
}

// methodShort keeps the list's method column narrow: DELETE → DEL, OPTIONS → OPT.
func methodShort(m string) string {
	switch m {
	case "DELETE":
		return "DEL"
	case "OPTIONS":
		return "OPT"
	case "PATCH":
		return "PTCH"
	}
	return m
}

func statusStyle(code int) lipgloss.Style {
	switch {
	case code >= 200 && code < 300:
		return lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	case code >= 300 && code < 400:
		return lipgloss.NewStyle().Foreground(cWarn).Bold(true)
	}
	return lipgloss.NewStyle().Foreground(cError).Bold(true)
}

// colorVars shows {{variables}} in the accent, and the ones without a value in red.
func colorVars(s string, v Vars) string {
	s = clean(s)
	idx := varRe.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return textSt.Render(s)
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		b.WriteString(textSt.Render(s[last:m[0]]))
		name := s[m[2]:m[3]]
		st := accentSt
		if _, ok := v.lookup(name); !ok {
			st = errSt
		}
		b.WriteString(st.Render(s[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(textSt.Render(s[last:]))
	return b.String()
}

// colorJSON paints one line of indented JSON: keys, strings, numbers and true/false/null.
func colorJSON(line string) string {
	var b strings.Builder
	i := 0
	n := len(line)
	for i < n {
		c := line[i]
		switch {
		case c == '"':
			j := i + 1
			for j < n && line[j] != '"' {
				if line[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j+1, n)
			tok := line[i:j]
			rest := strings.TrimLeft(line[j:], " ")
			if strings.HasPrefix(rest, ":") {
				b.WriteString(lipgloss.NewStyle().Foreground(cKey).Render(tok))
			} else {
				b.WriteString(lipgloss.NewStyle().Foreground(cStr).Render(tok))
			}
			i = j
		case c == '-' || (c >= '0' && c <= '9'):
			j := i + 1
			for j < n && strings.IndexByte("0123456789.eE+-", line[j]) >= 0 {
				j++
			}
			b.WriteString(lipgloss.NewStyle().Foreground(cNum).Render(line[i:j]))
			i = j
		case strings.HasPrefix(line[i:], "true") || strings.HasPrefix(line[i:], "null"):
			b.WriteString(lipgloss.NewStyle().Foreground(cLit).Render(line[i : i+4]))
			i += 4
		case strings.HasPrefix(line[i:], "false"):
			b.WriteString(lipgloss.NewStyle().Foreground(cLit).Render(line[i : i+5]))
			i += 5
		default:
			j := i
			for j < n && line[j] != '"' && line[j] != '-' && !(line[j] >= '0' && line[j] <= '9') &&
				!strings.HasPrefix(line[j:], "true") && !strings.HasPrefix(line[j:], "false") && !strings.HasPrefix(line[j:], "null") {
				j++
			}
			if j == i {
				j = i + 1
			}
			b.WriteString(dimSt.Render(line[i:j]))
			i = j
		}
	}
	return b.String()
}

// highlight marks every occurrence of q in a plain line (without minding capitals); cur marks the current one.
func highlight(line, q string, cur bool) string {
	if q == "" {
		return textSt.Render(line)
	}
	lo, lq := strings.ToLower(line), strings.ToLower(q)
	var b strings.Builder
	last := 0
	for {
		k := strings.Index(lo[last:], lq)
		if k < 0 {
			break
		}
		k += last
		b.WriteString(textSt.Render(line[last:k]))
		st := matchSt
		if cur {
			st = curMatchSt
		}
		b.WriteString(st.Render(line[k : k+len(q)]))
		last = k + len(q)
	}
	b.WriteString(textSt.Render(line[last:]))
	return b.String()
}

// wrapLines breaks text into rows of at most w columns, keeping each row's original line number.
func wrapLines(text string, w int) (rows []string, src []int) {
	for i, ln := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		ln = clean(ln)
		if ln == "" {
			rows = append(rows, "")
			src = append(src, i)
			continue
		}
		for _, part := range strings.Split(ansi.Hardwrap(ln, max(1, w), true), "\n") {
			rows = append(rows, part)
			src = append(src, i)
		}
	}
	return rows, src
}
