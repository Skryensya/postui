# postui

Suites de peticiones HTTP en la terminal, como Postman. Con un servidor MCP para que Claude use las mismas suites.

```
╭─ Suites ──────────────╮╭─ Listar usuarios ───────────────────────────────╮
│  Usuarios API       3 ││ GET {{base_url}}/users?page=1                   │
│    POST Login         ││  → http://localhost:8765/users?page=1           │
│▌ • GET  Listar        ││ 1 Headers 2   2 Body   3 Checks 3               │
│    DEL  No existe     ││ Authorization: Bearer {{token}}                 │
│  + Nueva suite        │╰─────────────────────────────────────────────────╯
│                       │╭─ Respuesta ─────────────────────────────────────╮
│                       ││ 200 OK · 12 ms · 251 B · checks 3/3             │
│                       ││ 1 Body   2 Headers 3   3 Checks 3/3             │
│                       ││ { "total": 3, "users": [ …                      │
╰───────────────────────╯╰─────────────────────────────────────────────────╯
 s enviar   e editar url   tab sección   m método   E $EDITOR   c curl
```

## Instalar

```sh
make install          # deja postui en ~/.local/bin
```

Para que Claude Code lo use en cualquier proyecto:

```sh
claude mcp add --scope user postui -- ~/.local/bin/postui mcp
```

## Teclas

Abajo siempre están las teclas que sirven en ese momento. `?` las muestra todas y `:` busca cualquier acción por su nombre.

| Tecla | Qué hace |
|---|---|
| `s` / `S` | enviar la petición / ejecutar la suite entera |
| `a` / `A` | añadir petición / nueva suite |
| `← →` | moverse entre lista, petición y respuesta |
| `tab`, `1-4` | URL · Headers · Body · Checks (en la respuesta: Body · Headers · Checks) |
| `e` / `E` | editar aquí / en `$EDITOR` |
| `m` / `M` | cambiar el método |
| `r`, `d`, `u` | renombrar, borrar, deshacer el borrado |
| `J` / `K` | mover la petición dentro de la suite |
| `v` / `V` | elegir entorno / editar sus variables |
| `c` / `y` | copiar como curl / copiar el body de la respuesta |
| `ctrl+f`, `n N` | buscar en la respuesta |
| `/` | buscar en las suites (sin tildes ni mayúsculas) |
| `o` | mostrar u ocultar secretos (tokens, contraseñas) |
| `i` | importar una colección de Postman |
| `[ ]` | estrechar o ensanchar la lista |
| `esc` | atrás; cancela un envío en curso |
| `ctrl+r` | reiniciar en el mismo sitio |
| `q` | salir |

En un campo de una línea (URL, nombre), `⏎` guarda y `esc` cancela. En un texto (headers, body, checks, variables), `⏎` es nueva línea y `esc` termina guardando lo escrito.

El ratón también sirve: un click elige, un doble click abre o edita, la rueda desplaza lo que está debajo del puntero.

## Usarla

**Variables.** `{{nombre}}` en la URL, los headers o el body. Primero se busca en el entorno activo, luego en la suite. Las que no tienen valor se ven en rojo bajo la URL. Además están:

- `{{$timestamp}}`, `{{$isoTimestamp}}`, `{{$uuid}}`, `{{$randomInt}}`
- `{{$env.NOMBRE}}`: una variable del shell, para que un secreto no tenga que vivir en un archivo
- `{{$basic usuario:clave}}`: el valor de un header `Authorization: Basic …`

**Headers.** Uno por línea, `Clave: Valor`. Un `#` delante lo deja guardado sin enviarlo.

**Checks.** Lo que en Postman son los tests, en una línea cada uno:

```
status == 200
status < 400
time < 500
body contains ok
header Content-Type contains json
json data.id exists
json data.items.0.name == "Ana"
json items.length > 2
set token = data.access_token
```

`set` guarda un valor de la respuesta para las peticiones siguientes: va al entorno activo o, sin entorno, a la suite. Así se encadena un login con el resto: `set token = data.access_token` en el login y `Authorization: Bearer {{token}}` en las demás.

**Suites.** `S` ejecuta todas las peticiones de la suite en orden y muestra cuáles pasaron sus checks y por qué fallaron las demás. `⏎` sobre una abre esa petición con su respuesta.

**Desde la línea de comandos:**

```sh
postui run "Usuarios API" -e staging   # sale con 1 si algo falla: sirve en CI
postui import ~/Downloads/coleccion.json
```

## Con Claude

`postui mcp` es un servidor MCP por stdio. Claude puede listar y leer suites, crear y cambiar peticiones, enviarlas, ejecutar suites, manejar entornos e importar colecciones de Postman. Escribe en los mismos archivos que la TUI, y si la tienes abierta ves los cambios al momento.

Herramientas: `list_suites`, `get_suite`, `create_suite`, `delete_suite`, `save_request`, `delete_request`, `run_request`, `run_suite`, `send_request`, `get_last_response`, `list_environments`, `set_environment`, `import_postman`.

Algunos ejemplos de lo que se le puede pedir:

- "Arma en postui una suite para la API de pagos con login y las tres rutas de cobros"
- "Ejecuta la suite Usuarios en staging y dime qué falló"
- "Importa ~/Downloads/tienda.postman_collection.json y añade checks de status a cada petición"

## Tus datos

Todo vive en `~/.postui` (o en `$POSTUI_HOME`), en archivos que se pueden leer y editar a mano:

| Archivo | Qué guarda |
|---|---|
| `suites/<nombre>.json` | una suite: variables y peticiones, en orden |
| `envs/<nombre>.json` | un entorno y sus variables |
| `last/<suite>/<id>.json` | la última respuesta de cada petición |
| `state.json` | qué estaba abierto, el ancho de la lista y el entorno activo |
| `errors.log` | los errores, una línea cada uno |

Los archivos se crean privados (0600) porque guardan tokens. Borrar `state.json` hace que la TUI empiece de cero sin tocar las suites. `POSTUI_PLAIN=1` dibuja sin íconos de Nerd Font.

## Código

Go, con Bubble Tea y lipgloss, y el SDK oficial de MCP para Go. Toma varios patrones de experiencia de los que usan [gowa](https://github.com/Skryensya/gowa) y [rymus](https://github.com/Skryensya/rymus).

| Archivo | Qué hace |
|---|---|
| `store.go` | suites, entornos, estado y últimas respuestas en disco |
| `http.go` | variables, envío y ejecución de suites |
| `checks.go` | los checks y las rutas JSON |
| `postman.go` | importar colecciones de Postman, copiar como curl |
| `mcp.go` | el servidor MCP |
| `tui.go`, `view.go`, `draw.go` | la TUI |

```sh
go test ./...
```
