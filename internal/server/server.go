package server

import (
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"minikloud/internal/config"
	"minikloud/internal/scan"
	"minikloud/internal/store"
)

// Deps are the services the API is built on.
type Deps struct {
	Store *store.Store
	Scans *scan.Service
}

// New builds the HTTP handler: JSON API under /api, and the embedded SPA for
// everything else.
func New(cfg config.Config, deps Deps, dist fs.FS, logger *slog.Logger) http.Handler {
	gin.SetMode(cfg.Mode)

	r := gin.New()
	r.Use(gin.Recovery(), requestLogger(logger))

	api := r.Group("/api")
	api.GET("/health", health)
	api.GET("/resource-types", listResourceTypes)
	(&inventoryHandlers{store: deps.Store, scans: deps.Scans}).register(api)

	r.NoRoute(spaHandler(dist))
	return r
}

func health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// spaHandler serves static files from dist, falling back to index.html so
// client-side routes resolve. Unknown /api paths get a JSON 404 instead.
func spaHandler(dist fs.FS) gin.HandlerFunc {
	fileServer := http.FileServerFS(dist)
	_, err := fs.Stat(dist, "index.html")
	built := err == nil

	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		if !built {
			c.String(http.StatusServiceUnavailable,
				"frontend not built: run `make web-build`, or use the Vite dev server on :5173")
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Status(http.StatusMethodNotAllowed)
			return
		}

		path := strings.TrimPrefix(c.Request.URL.Path, "/")
		if path != "" {
			if _, err := fs.Stat(dist, path); err == nil {
				fileServer.ServeHTTP(c.Writer, c.Request)
				return
			}
		}
		c.FileFromFS("/", http.FS(dist))
	}
}

func requestLogger(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		logger.Info("request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
		)
	}
}
