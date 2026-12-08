package server

import (
	"encoding/json"
	"net/http"
	"strconv"

	"mooncast/internal/fnmedia"
)

func (h *Handler) SetFnMedia(mgr *fnmedia.Manager) {
	h.fnmedia = mgr
}

func (h *Handler) adminFnMediaStatus(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusOK, fnmedia.StatusSnapshot{
			Supported:  false,
			CanEnable:  false,
			StatusText: "飞牛影视接管模块未初始化",
			Reason:     "飞牛影视接管模块未初始化",
			Owner:      "none",
		})
		return
	}
	writeJSON(w, http.StatusOK, h.fnmedia.Status(r.Context()))
}

func (h *Handler) adminFnMediaEnable(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	snap, err := h.fnmedia.Enable(r.Context())
	if err != nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{
			"error":  err.Error(),
			"status": snap,
		})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) adminFnMediaDisable(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	snap, err := h.fnmedia.Disable(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":  err.Error(),
			"status": snap,
		})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) adminFnMediaRebind(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	snap, err := h.fnmedia.Rebind(r.Context())
	if err != nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{
			"error":  err.Error(),
			"status": snap,
		})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) adminFnMediaSelfCheck(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	var req struct {
		Keyword string `json:"keyword"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	res := h.fnmedia.SelfCheck(r.Context(), req.Keyword)
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) adminFnMediaLogs(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	level := r.URL.Query().Get("level")
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	items := h.fnmedia.Logs(level, limit)
	if items == nil {
		items = []fnmedia.LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) adminFnMediaClearLogs(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia != nil {
		h.fnmedia.ClearLogs()
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}

func (h *Handler) adminFnMediaGetConfig(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"config":      fnmedia.DefaultConfig(),
			"chart_defs":  fnmedia.AllDoubanChartDefs(),
			"cache_stats": map[string]any{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":      h.fnmedia.GetConfig(),
		"chart_defs":  fnmedia.AllDoubanChartDefs(),
		"cache_stats": h.fnmedia.CacheStats(),
	})
}

func (h *Handler) adminFnMediaUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	var req fnmedia.FnMediaConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "配置参数解析失败: " + err.Error()})
		return
	}
	saved, err := h.fnmedia.UpdateConfig(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "保存配置失败: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":      saved,
		"status":      h.fnmedia.Status(r.Context()),
		"cache_stats": h.fnmedia.CacheStats(),
	})
}

func (h *Handler) adminFnMediaRefreshCharts(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	count := h.fnmedia.RefreshCharts(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"count":       count,
		"cache_stats": h.fnmedia.CacheStats(),
	})
}

func (h *Handler) adminFnMediaClearCache(w http.ResponseWriter, r *http.Request) {
	if h.fnmedia == nil {
		writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "飞牛影视接管模块未初始化"})
		return
	}
	var req struct {
		Scope string `json:"scope"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	stats := h.fnmedia.ClearCache(req.Scope)
	writeJSON(w, http.StatusOK, map[string]any{
		"scope":       req.Scope,
		"cache_stats": stats,
	})
}
