# minikloud

A graphical, drag-and-drop experience on top of AWS, focused on EKS and RDS.

## Stack

- **Backend:** Go + [Gin](https://gin-gonic.com/) (`cmd/`, `internal/`)
- **Frontend:** Vite + React + TypeScript, [Mantine](https://mantine.dev/) UI,
  [React Flow](https://reactflow.dev/) canvas, TanStack Query, Zustand (`web/`)
- **Packaging:** the built SPA is embedded into the Go binary (`web/embed.go`)

## Requirements

- Go 1.26+
- Node 24+ and pnpm 11+

## Development

```sh
make dev     # Go API on :8080 + Vite on :5173 (open http://localhost:5173)
make test    # Go tests
make lint    # go vet + oxlint
```

## Production build

```sh
make build   # builds web/dist, then bin/minikloud with the SPA embedded
make run     # serves UI + API on :8080
```

## Configuration

| Variable         | Default | Description                  |
| ---------------- | ------- | ---------------------------- |
| `MINIKLOUD_ADDR` | `:8080` | Listen address               |
| `MINIKLOUD_MODE` | `debug` | Gin mode: `debug`, `release` |

## Layout

```
cmd/minikloud/        entrypoint
internal/config/      env-based config
internal/server/      Gin router, API handlers, SPA fallback
web/                  Vite app; web/dist is embedded at build time
```
