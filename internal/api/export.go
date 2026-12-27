package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"psp/internal/model"
)

// export.go — GET /api/v1/users/{id}/export?format=json|csv
//
// Полный дамп личной истории (GDPR-дух): каждая оценка + снапшот
// условий того дня. JSON — вложенный и самодостаточный, CSV — плоская
// таблица оценок (колонка conditions — JSON-строка снапшота дня).

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}

	format := r.URL.Query().Get("format")
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		s.failUser(w, r, u, http.StatusBadRequest, "export_bad_format")
		return
	}

	pairs, err := s.store.ExportPairs(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=psp_export_"+time.Now().UTC().Format("20060102")+".csv")
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"rated_on", "rated_for", "value", "note", "rated_at", "conditions"})
		for _, p := range pairs {
			_ = cw.Write([]string{
				p.RatedOn,
				p.RatedFor,
				strconv.Itoa(p.Value),
				p.Note,
				p.RatedAt.UTC().Format(time.RFC3339),
				string(reclassifyConditionsPayload(p.Payload)),
			})
		}
		cw.Flush()
		return
	}

	type pair struct {
		RatedOn    string            `json:"rated_on"`
		RatedFor   string            `json:"rated_for"`
		Value      int               `json:"value"`
		Note       string            `json:"note"`
		RatedAt    time.Time         `json:"rated_at"`
		Conditions *model.Conditions `json:"conditions,omitempty"`
	}
	items := make([]pair, 0, len(pairs))
	for _, p := range pairs {
		var c model.Conditions
		if json.Unmarshal(reclassifyConditionsPayload(p.Payload), &c) == nil {
			items = append(items, pair{RatedOn: p.RatedOn, RatedFor: p.RatedFor, Value: p.Value, Note: p.Note, RatedAt: p.RatedAt, Conditions: &c})
		} else {
			items = append(items, pair{RatedOn: p.RatedOn, RatedFor: p.RatedFor, Value: p.Value, Note: p.Note, RatedAt: p.RatedAt})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":      id,
		"generated_at": time.Now().UTC(),
		"count":        len(items),
		"items":        items,
	})
}
