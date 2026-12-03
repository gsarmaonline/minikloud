package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"minikloud/internal/scan"
	"minikloud/internal/store"
)

type inventoryHandlers struct {
	store *store.Store
	scans *scan.Service
}

func (h *inventoryHandlers) register(api *gin.RouterGroup) {
	api.GET("/scans", h.listScans)
	api.POST("/scans", h.triggerScan)
	api.GET("/scans/:id", h.getScan)
	api.GET("/resources", h.listResources)
	api.GET("/resources/detail", h.getResource) // ?arn=...; ARNs contain slashes
	api.GET("/inventory/stats", h.stats)
	api.GET("/inventory/graph", h.graph)
	api.GET("/inventory/rds-access", h.rdsAccess)
}

func internalError(c *gin.Context, err error) {
	_ = c.Error(err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

func (h *inventoryHandlers) listScans(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	scans, err := h.store.ListScans(c, limit)
	if err != nil {
		internalError(c, err)
		return
	}
	running, _ := h.scans.Running()
	c.JSON(http.StatusOK, gin.H{"scans": scans, "runningId": running})
}

func (h *inventoryHandlers) triggerScan(c *gin.Context) {
	sc, err := h.scans.Trigger(scan.TriggerManual)
	if errors.Is(err, scan.ErrRunning) {
		running, _ := h.scans.Running()
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "runningId": running})
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, sc)
}

func (h *inventoryHandlers) getScan(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid scan id"})
		return
	}
	sc, err := h.store.GetScan(c, id)
	if errors.Is(err, store.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "scan not found"})
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, sc)
}

// filterFromQuery reads ?region=a,b&type=x,y&q=...&deleted=true.
func filterFromQuery(c *gin.Context) store.ResourceFilter {
	return store.ResourceFilter{
		Regions:        splitParam(c.QueryArray("region")),
		Types:          splitParam(c.QueryArray("type")),
		Query:          c.Query("q"),
		IncludeDeleted: c.Query("deleted") == "true",
	}
}

func splitParam(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (h *inventoryHandlers) listResources(c *gin.Context) {
	f := filterFromQuery(c)
	f.Limit, _ = strconv.Atoi(c.DefaultQuery("limit", "100"))
	f.Offset, _ = strconv.Atoi(c.DefaultQuery("offset", "0"))
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	f.Offset = max(f.Offset, 0)
	items, total, err := h.store.ListResources(c, f)
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

func (h *inventoryHandlers) getResource(c *gin.Context) {
	arn := c.Query("arn")
	if arn == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "arn is required"})
		return
	}
	r, err := h.store.GetResource(c, arn)
	if errors.Is(err, store.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "resource not found"})
		return
	}
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, r)
}

func (h *inventoryHandlers) stats(c *gin.Context) {
	st, err := h.store.Stats(c)
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

func (h *inventoryHandlers) graph(c *gin.Context) {
	g, err := h.store.Graph(c, filterFromQuery(c))
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, g)
}

func (h *inventoryHandlers) rdsAccess(c *gin.Context) {
	rows, err := h.store.RDSAccess(c)
	if err != nil {
		internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"databases": rows})
}
