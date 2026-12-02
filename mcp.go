package main

// `postui mcp` is an MCP server over stdio, so Claude can use the same suites as the TUI: list and read them,
// create and change requests, send them, run whole suites, manage environments and import Postman collections.
// It writes the same files the TUI reads, and the open TUI picks the changes up on its own.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpInstructions = `postui guarda suites de peticiones HTTP (como colecciones de Postman) en ~/.postui y las comparte con la TUI "postui".
- Variables: {{nombre}} en URL, headers y body. Se resuelven con el entorno activo, luego las variables de la suite. Integradas: {{$timestamp}}, {{$isoTimestamp}}, {{$uuid}}, {{$randomInt}}, {{$env.NOMBRE}} (variable del shell; úsala para secretos).
- Checks: reglas de una línea que se evalúan sobre la respuesta: "status == 200", "status < 400", "time < 500", "body contains texto", "header Content-Type contains json", "json data.id exists", "json data.items.0.name == \"Ana\"", "json items.length > 2", "set token = data.token" (guarda una variable para las peticiones siguientes; va al entorno activo o a la suite).
- Para encadenar (login y luego usar el token): en el login un check "set token = data.access_token" y en las siguientes el header "Authorization: Bearer {{token}}".
- Las suites y peticiones se pueden nombrar por nombre (sin importar tildes ni mayúsculas), por id, o las peticiones por posición (1 = la primera).`

type mcpHeader struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled,omitempty" jsonschema:"true para dejarlo guardado sin enviarlo"`
}

func runMCP(ctx context.Context) error { return newMCPServer().Run(ctx, &mcp.StdioTransport{}) }

func newMCPServer() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "postui", Version: version}, &mcp.ServerOptions{Instructions: mcpInstructions})

	type none struct{}

	mcp.AddTool(s, &mcp.Tool{Name: "list_suites", Description: "Lista las suites con sus peticiones (id, método, nombre, URL), sus variables y los entornos disponibles, con cuál está activo."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ none) (*mcp.CallToolResult, any, error) {
			suites, err := loadSuites()
			envs, _ := loadEnvs()
			var b strings.Builder
			if len(suites) == 0 {
				b.WriteString("No hay suites todavía. Crea una con create_suite o importa una colección de Postman con import_postman.\n")
			}
			for _, su := range suites {
				fmt.Fprintf(&b, "## %s  (%d peticiones)\n", su.Name, len(su.Requests))
				if su.Description != "" {
					fmt.Fprintf(&b, "%s\n", su.Description)
				}
				if len(su.Vars) > 0 {
					fmt.Fprintf(&b, "variables: %s\n", strings.Join(sortedKeys(su.Vars), ", "))
				}
				for i, r := range su.Requests {
					fmt.Fprintf(&b, "%d. [%s] %-7s %s  %s\n", i+1, r.ID, r.Method, r.Name, r.URL)
				}
				b.WriteString("\n")
			}
			active := activeEnvName()
			b.WriteString("Entornos: ")
			if len(envs) == 0 {
				b.WriteString("ninguno")
			}
			for i, e := range envs {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(e.Name)
				if fold(e.Name) == fold(active) {
					b.WriteString(" (activo)")
				}
			}
			b.WriteString("\n")
			return text(b.String()), nil, err
		})

	type suiteArg struct {
		Suite string `json:"suite" jsonschema:"nombre de la suite"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "get_suite", Description: "Devuelve una suite completa en JSON: variables y cada petición con headers, body y checks."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a suiteArg) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			b, _ := json.MarshalIndent(su, "", "  ")
			return text(string(b)), nil, nil
		})

	type createSuiteArgs struct {
		Name        string            `json:"name"`
		Description string            `json:"description,omitempty"`
		Variables   map[string]string `json:"variables,omitempty" jsonschema:"variables de la suite, por ejemplo base_url"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "create_suite", Description: "Crea una suite vacía (o cambia la descripción y añade/actualiza variables si ya existe una con ese nombre)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a createSuiteArgs) (*mcp.CallToolResult, any, error) {
			if strings.TrimSpace(a.Name) == "" {
				return nil, nil, fmt.Errorf("falta name")
			}
			suites, _ := loadSuites()
			su := findSuite(suites, a.Name)
			verb := "Actualizada"
			if su == nil {
				su = &Suite{Name: strings.TrimSpace(a.Name), Vars: map[string]string{}}
				verb = "Creada"
			}
			if a.Description != "" {
				su.Description = a.Description
			}
			if su.Vars == nil {
				su.Vars = map[string]string{}
			}
			for k, v := range a.Variables {
				su.Vars[k] = v
			}
			if err := su.save(); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("%s la suite %q en %s", verb, su.Name, su.path())), nil, nil
		})

	type delSuiteArgs struct {
		Suite   string `json:"suite"`
		Confirm string `json:"confirm" jsonschema:"escribe el nombre exacto de la suite para confirmar; borrar no se puede deshacer"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "delete_suite", Description: "Borra una suite y todas sus peticiones. No se puede deshacer: pide confirm con el nombre exacto de la suite. Pregunta a la persona antes de usarlo."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a delSuiteArgs) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			if a.Confirm != su.Name {
				return nil, nil, fmt.Errorf("para borrar, confirm debe ser exactamente %q", su.Name)
			}
			if err := su.remove(); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("Borrada la suite %q (%d peticiones).", su.Name, len(su.Requests))), nil, nil
		})

	type saveReqArgs struct {
		Suite    string      `json:"suite" jsonschema:"suite donde va; se crea si no existe"`
		Request  string      `json:"request,omitempty" jsonschema:"id, nombre o posición de la petición a cambiar; vacío crea una nueva"`
		Name     string      `json:"name,omitempty"`
		Method   string      `json:"method,omitempty" jsonschema:"GET, POST, PUT, PATCH, DELETE, HEAD u OPTIONS"`
		URL      string      `json:"url,omitempty" jsonschema:"puede usar {{variables}}, por ejemplo {{base_url}}/users"`
		Headers  []mcpHeader `json:"headers,omitempty" jsonschema:"reemplaza todos los headers si se da"`
		Body     *string     `json:"body,omitempty" jsonschema:"el body tal cual se envía; un JSON se envía con Content-Type application/json si no hay otro"`
		Checks   []string    `json:"checks,omitempty" jsonschema:"reemplaza los checks si se da; ver las instrucciones del servidor"`
		Position int         `json:"position,omitempty" jsonschema:"dónde colocarla en la suite (1 = primera); vacío la deja donde está o al final"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "save_request", Description: "Crea una petición en una suite, o cambia una existente (solo los campos que se den). Devuelve la petición guardada."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a saveReqArgs) (*mcp.CallToolResult, any, error) {
			if strings.TrimSpace(a.Suite) == "" {
				return nil, nil, fmt.Errorf("falta suite")
			}
			suites, _ := loadSuites()
			su := findSuite(suites, a.Suite)
			if su == nil {
				su = &Suite{Name: strings.TrimSpace(a.Suite), Vars: map[string]string{}}
			}
			idx, r := -1, (*Request)(nil)
			if a.Request != "" {
				idx, r = su.find(a.Request)
				if r == nil {
					return nil, nil, fmt.Errorf("no hay una petición %q en %q; peticiones: %s", a.Request, su.Name, reqNames(su))
				}
			}
			created := r == nil
			if created {
				r = &Request{ID: newID(), Method: "GET"}
			}
			if a.Name != "" {
				r.Name = a.Name
			}
			if a.Method != "" {
				m := strings.ToUpper(strings.TrimSpace(a.Method))
				if !isMethod(m) {
					return nil, nil, fmt.Errorf("método %q desconocido; usa %s", a.Method, strings.Join(Methods, ", "))
				}
				r.Method = m
			}
			if a.URL != "" {
				r.URL = a.URL
			}
			if a.Headers != nil {
				r.Headers = nil
				for _, h := range a.Headers {
					r.Headers = append(r.Headers, Header{Key: h.Key, Value: h.Value, Off: h.Disabled})
				}
			}
			if a.Body != nil {
				r.Body = *a.Body
			}
			if a.Checks != nil {
				r.Checks = a.Checks
			}
			if r.Name == "" {
				r.Name = r.Method + " " + r.URL
			}
			if created {
				su.Requests = append(su.Requests, r)
				idx = len(su.Requests) - 1
			}
			if a.Position > 0 {
				to := min(a.Position, len(su.Requests)) - 1
				su.Requests = append(su.Requests[:idx], su.Requests[idx+1:]...)
				su.Requests = append(su.Requests[:to], append([]*Request{r}, su.Requests[to:]...)...)
			}
			if err := su.save(); err != nil {
				return nil, nil, err
			}
			b, _ := json.MarshalIndent(r, "", "  ")
			verb := "Actualizada"
			if created {
				verb = "Creada"
			}
			return text(fmt.Sprintf("%s en %q:\n%s", verb, su.Name, b)), nil, nil
		})

	type reqArgs struct {
		Suite   string `json:"suite"`
		Request string `json:"request" jsonschema:"id, nombre o posición (1 = la primera)"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "delete_request", Description: "Borra una petición de una suite."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a reqArgs) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			i, r := su.find(a.Request)
			if r == nil {
				return nil, nil, fmt.Errorf("no hay una petición %q en %q; peticiones: %s", a.Request, su.Name, reqNames(su))
			}
			su.Requests = append(su.Requests[:i], su.Requests[i+1:]...)
			if err := su.save(); err != nil {
				return nil, nil, err
			}
			out, _ := json.MarshalIndent(r, "", "  ")
			return text(fmt.Sprintf("Borrada %q de %q. Era:\n%s", r.Name, su.Name, out)), nil, nil
		})

	type runReqArgs struct {
		Suite        string `json:"suite"`
		Request      string `json:"request" jsonschema:"id, nombre o posición (1 = la primera)"`
		Env          string `json:"env,omitempty" jsonschema:"entorno a usar; vacío usa el activo en la TUI"`
		MaxBodyChars int    `json:"max_body_chars,omitempty" jsonschema:"cuánto body devolver como mucho (por defecto 20000)"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "run_request", Description: "Envía una petición guardada y devuelve status, tiempo, headers, body y el resultado de sus checks. Las variables que fijen sus checks (set) se guardan."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a runReqArgs) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			_, r := su.find(a.Request)
			if r == nil {
				return nil, nil, fmt.Errorf("no hay una petición %q en %q; peticiones: %s", a.Request, su.Name, reqNames(su))
			}
			env, err := pickEnv(a.Env)
			if err != nil {
				return nil, nil, err
			}
			res := send(ctx, r, varsFor(su, env))
			saveLast(su.slug, r.ID, res)
			keepSet(su, env, res.Set)
			return text(describeResult(res, a.MaxBodyChars)), nil, nil
		})

	type runSuiteArgs struct {
		Suite string `json:"suite"`
		Env   string `json:"env,omitempty" jsonschema:"entorno a usar; vacío usa el activo en la TUI"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "run_suite", Description: "Ejecuta todas las peticiones de una suite en orden (las variables que fija una están para las siguientes) y devuelve un resumen: cuáles pasaron sus checks y por qué fallaron las demás."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a runSuiteArgs) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			env, err := pickEnv(a.Env)
			if err != nil {
				return nil, nil, err
			}
			results := runSuite(ctx, su, env, func(i int, r *Result) { saveLast(su.slug, su.Requests[i].ID, r) })
			set := map[string]string{}
			for _, r := range results {
				if r != nil {
					for k, v := range r.Set {
						set[k] = v
					}
				}
			}
			keepSet(su, env, set)
			return text(suiteReport(su, results)), nil, nil
		})

	type adhocArgs struct {
		Method       string      `json:"method,omitempty"`
		URL          string      `json:"url"`
		Headers      []mcpHeader `json:"headers,omitempty"`
		Body         string      `json:"body,omitempty"`
		Checks       []string    `json:"checks,omitempty"`
		Suite        string      `json:"suite,omitempty" jsonschema:"para usar las variables de esta suite"`
		Env          string      `json:"env,omitempty"`
		MaxBodyChars int         `json:"max_body_chars,omitempty"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "send_request", Description: "Envía una petición sin guardarla (para probar algo rápido). Puede usar las variables de una suite y un entorno."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a adhocArgs) (*mcp.CallToolResult, any, error) {
			r := &Request{Method: strings.ToUpper(firstNonEmpty(a.Method, "GET")), URL: a.URL, Body: a.Body, Checks: a.Checks}
			if !isMethod(r.Method) {
				return nil, nil, fmt.Errorf("método %q desconocido", a.Method)
			}
			for _, h := range a.Headers {
				r.Headers = append(r.Headers, Header{Key: h.Key, Value: h.Value, Off: h.Disabled})
			}
			var su *Suite
			if a.Suite != "" {
				var err error
				if su, err = needSuite(a.Suite); err != nil {
					return nil, nil, err
				}
			}
			env, err := pickEnv(a.Env)
			if err != nil {
				return nil, nil, err
			}
			return text(describeResult(send(ctx, r, varsFor(su, env)), a.MaxBodyChars)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_last_response", Description: "Devuelve la última respuesta guardada de una petición (enviada desde la TUI o desde aquí), sin volver a enviarla."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a reqArgs) (*mcp.CallToolResult, any, error) {
			su, err := needSuite(a.Suite)
			if err != nil {
				return nil, nil, err
			}
			_, r := su.find(a.Request)
			if r == nil {
				return nil, nil, fmt.Errorf("no hay una petición %q en %q", a.Request, su.Name)
			}
			res := loadLast(su.slug, r.ID)
			if res == nil {
				return text("Esa petición no se ha enviado todavía."), nil, nil
			}
			return text(describeResult(res, 0)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_environments", Description: "Lista los entornos con sus variables (los valores de nombres que parecen secretos van ocultos) y cuál está activo."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ none) (*mcp.CallToolResult, any, error) {
			envs, err := loadEnvs()
			if len(envs) == 0 {
				return text("No hay entornos. Crea uno con set_environment."), nil, err
			}
			active := activeEnvName()
			var b strings.Builder
			for _, e := range envs {
				mark := ""
				if fold(e.Name) == fold(active) {
					mark = " (activo)"
				}
				fmt.Fprintf(&b, "## %s%s\n", e.Name, mark)
				for _, k := range sortedKeys(e.Vars) {
					v := e.Vars[k]
					if secretName(k) {
						v = mask(v)
					}
					fmt.Fprintf(&b, "%s = %s\n", k, v)
				}
				b.WriteString("\n")
			}
			return text(b.String()), nil, err
		})

	type setEnvArgs struct {
		Name      string            `json:"name"`
		Variables map[string]string `json:"variables,omitempty" jsonschema:"se añaden o actualizan; un valor vacío borra la variable"`
		Activate  bool              `json:"activate,omitempty" jsonschema:"dejarlo como entorno activo (también en la TUI)"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "set_environment", Description: "Crea un entorno o cambia sus variables; opcionalmente lo deja activo."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a setEnvArgs) (*mcp.CallToolResult, any, error) {
			if strings.TrimSpace(a.Name) == "" {
				return nil, nil, fmt.Errorf("falta name")
			}
			envs, _ := loadEnvs()
			e := findEnv(envs, a.Name)
			if e == nil {
				e = &Env{Name: strings.TrimSpace(a.Name), Vars: map[string]string{}}
			}
			for k, v := range a.Variables {
				if v == "" {
					delete(e.Vars, k)
				} else {
					e.Vars[k] = v
				}
			}
			if err := e.save(); err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("Guardado el entorno %q (%d variables).", e.Name, len(e.Vars))
			if a.Activate {
				st := loadState()
				st.Env = e.Name
				if err := saveState(st); err != nil {
					return nil, nil, err
				}
				msg += " Ahora es el activo."
			}
			return text(msg), nil, nil
		})

	type importArgs struct {
		Path string `json:"path" jsonschema:"ruta absoluta al .json exportado de Postman (colección v2.0 o v2.1)"`
		Name string `json:"name,omitempty" jsonschema:"nombre para la suite; por defecto el de la colección"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "import_postman", Description: "Importa una colección de Postman como una suite nueva (nunca sobrescribe una existente)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a importArgs) (*mcp.CallToolResult, any, error) {
			su, notes, err := importPostman(expandHome(a.Path), a.Name)
			if err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("Importada como %q: %d peticiones, %d variables.", su.Name, len(su.Requests), len(su.Vars))
			for _, n := range notes {
				msg += "\n- " + n
			}
			return text(msg), nil, nil
		})

	return s
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func needSuite(ref string) (*Suite, error) {
	suites, err := loadSuites()
	if su := findSuite(suites, ref); su != nil {
		return su, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range suites {
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no hay ninguna suite %q (todavía no hay suites)", ref)
	}
	return nil, fmt.Errorf("no hay ninguna suite %q; hay: %s", ref, strings.Join(names, ", "))
}

func reqNames(s *Suite) string {
	var out []string
	for i, r := range s.Requests {
		out = append(out, fmt.Sprintf("%d %q", i+1, r.Name))
	}
	if len(out) == 0 {
		return "(ninguna)"
	}
	return strings.Join(out, ", ")
}

// pickEnv is the environment asked for, or the one active in the TUI.
func pickEnv(name string) (*Env, error) {
	envs, _ := loadEnvs()
	if name == "" {
		return findEnv(envs, activeEnvName()), nil
	}
	if e := findEnv(envs, name); e != nil {
		return e, nil
	}
	return nil, fmt.Errorf("no hay un entorno %q", name)
}

func varsFor(su *Suite, env *Env) Vars {
	v := Vars{}
	if su != nil {
		v.Suite = su.Vars
	}
	if env != nil {
		v.Env = env.Vars
	}
	return v
}

// keepSet writes the variables checks set to the environment, or to the suite without one.
func keepSet(su *Suite, env *Env, set map[string]string) {
	if len(set) == 0 {
		return
	}
	if env != nil {
		for k, v := range set {
			env.Vars[k] = v
		}
		logError("guardar entorno", env.save())
		return
	}
	if su.Vars == nil {
		su.Vars = map[string]string{}
	}
	for k, v := range set {
		su.Vars[k] = v
	}
	logError("guardar suite", su.save())
}

func describeResult(r *Result, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 20000
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", r.Method, r.URL)
	if len(r.Missing) > 0 {
		fmt.Fprintf(&b, "Variables sin valor: %s\n", strings.Join(r.Missing, ", "))
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "Error: %s\n", r.Error)
		return b.String()
	}
	fmt.Fprintf(&b, "Status: %d %s · %s · %s\n", r.Status, r.StatusText, humanTime(r.Millis), humanSize(r.Size))
	if len(r.Checks) > 0 {
		b.WriteString("\nChecks:\n")
		for _, c := range r.Checks {
			b.WriteString(checkLine(c) + "\n")
		}
	}
	if len(r.Set) > 0 {
		fmt.Fprintf(&b, "Variables guardadas: %s\n", strings.Join(sortedKeys(r.Set), ", "))
	}
	b.WriteString("\nHeaders:\n")
	for _, h := range r.Headers {
		fmt.Fprintf(&b, "%s: %s\n", h[0], h[1])
	}
	body := prettyBody(r.Body)
	b.WriteString("\nBody:\n")
	if len(body) > maxChars {
		fmt.Fprintf(&b, "%s\n… (cortado: %d de %d caracteres; pide más con max_body_chars)\n", body[:maxChars], maxChars, len(body))
	} else {
		b.WriteString(body + "\n")
	}
	return b.String()
}

func checkLine(c CheckResult) string {
	if c.OK {
		return "  ✓ " + c.Check
	}
	s := "  ✗ " + c.Check
	if c.Got != "" {
		s += "  (llegó: " + c.Got + ")"
	}
	if c.Note != "" {
		s += "  " + c.Note
	}
	return s
}

func suiteReport(su *Suite, results []*Result) string {
	var b strings.Builder
	pass, fail, skipped := 0, 0, 0
	for i, r := range results {
		req := su.Requests[i]
		if r == nil {
			skipped++
			continue
		}
		mark := "✓"
		if !r.passed() {
			mark = "✗"
			fail++
		} else {
			pass++
		}
		if r.Error != "" {
			fmt.Fprintf(&b, "%s %d. %s %s: %s\n", mark, i+1, req.Method, req.Name, r.Error)
			continue
		}
		fmt.Fprintf(&b, "%s %d. %s %s → %d · %s\n", mark, i+1, req.Method, req.Name, r.Status, humanTime(r.Millis))
		for _, c := range r.Checks {
			if !c.OK {
				b.WriteString("  " + checkLine(c) + "\n")
			}
		}
	}
	head := fmt.Sprintf("Suite %q: %d pasaron, %d fallaron", su.Name, pass, fail)
	if skipped > 0 {
		head += fmt.Sprintf(", %d sin ejecutar", skipped)
	}
	return head + "\n\n" + b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isMethod(m string) bool {
	for _, x := range Methods {
		if x == m {
			return true
		}
	}
	return false
}

// secretName says whether a variable or header holds something to hide when someone may be looking.
func secretName(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"token", "secret", "password", "passwd", "pass", "authorization", "cookie", "apikey", "api_key", "api-key", "key", "auth"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

// mask keeps the last 4 characters: enough to tell two tokens apart.
func mask(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return strings.Repeat("•", len(r))
	}
	return strings.Repeat("•", min(8, len(r)-4)) + string(r[len(r)-4:])
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return h + p[1:]
		}
	}
	return p
}
