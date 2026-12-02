package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const version = "0.1.0"

const usage = `postui ` + version + ` · suites de peticiones HTTP en la terminal, como Postman

Uso:
  postui                       abre la TUI
  postui mcp                   servidor MCP por stdio, para Claude
  postui run <suite> [-e ent]  ejecuta una suite y sale con 1 si algo falla (para CI)
  postui import <archivo.json> [nombre]
                               importa una colección de Postman como suite
  postui help                  esta ayuda

Para que Claude Code lo use:
  claude mcp add --scope user postui -- postui mcp

Datos en ~/.postui (o $POSTUI_HOME). POSTUI_PLAIN=1 dibuja sin íconos de Nerd Font.
`

func main() {
	args := os.Args[1:]
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "":
		runTUI()
	case "mcp":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := runMCP(ctx); err != nil && ctx.Err() == nil {
			logError("mcp", err)
			fmt.Fprintln(os.Stderr, "postui mcp:", err)
			os.Exit(1)
		}
	case "run":
		os.Exit(runCLI(args[1:]))
	case "import":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Falta el archivo: postui import <colección.json> [nombre]")
			os.Exit(2)
		}
		name := strings.Join(args[2:], " ")
		s, notes, err := importPostman(expandHome(args[1]), name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("Importada como %q: %d peticiones, en %s\n", s.Name, len(s.Requests), s.path())
		for _, n := range notes {
			fmt.Println("  -", n)
		}
	case "help", "-h", "--help", "man":
		fmt.Print(usage)
	case "version", "--version", "-v":
		fmt.Println("postui", version)
	default:
		fmt.Fprintf(os.Stderr, "No conozco %q.\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

func runCLI(args []string) int {
	var envName string
	var rest []string
	for i := 0; i < len(args); i++ {
		if (args[i] == "-e" || args[i] == "--env") && i+1 < len(args) {
			envName = args[i+1]
			i++
			continue
		}
		rest = append(rest, args[i])
	}
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "Falta la suite: postui run <suite> [-e entorno]")
		return 2
	}
	su, err := needSuite(strings.Join(rest, " "))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	env, err := pickEnv(envName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	results := runSuite(ctx, su, env, func(i int, r *Result) { saveLast(su.slug, su.Requests[i].ID, r) })
	fmt.Print(suiteReport(su, results))
	for _, r := range results {
		if r == nil || !r.passed() {
			return 1
		}
	}
	return 0
}

func runTUI() {
	m := newModel()
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus())
	final, err := p.Run()
	if err != nil {
		logError("tui", err)
		fmt.Fprintln(os.Stderr, "postui:", err)
		os.Exit(1)
	}
	if fm, ok := final.(*model); ok && fm.restart {
		restartInPlace()
	}
}
