package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
)

// auditListHandler queries audit records with four-dimension filtering
// (time range / operator / type / result) and pagination.
func auditListHandler(repo audit.Repo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if repo == nil {
			writeErr(w, 500, 5000, "audit repository unavailable")
			return
		}
		q := r.URL.Query()
		f := audit.Filter{
			User:    q.Get("user"),
			Type:    q.Get("type"),
			Result:  q.Get("result"),
			Page:    atoiOr(q.Get("page"), 1),
			PerPage: atoiOr(q.Get("per_page"), 20),
		}
		if from := q.Get("from"); from != "" {
			if t, err := time.Parse(time.RFC3339, from); err == nil {
				f.From = t
			}
		}
		if to := q.Get("to"); to != "" {
			if t, err := time.Parse(time.RFC3339, to); err == nil {
				f.To = t
			}
		}
		// convenience ranges: today / 7d / 30d / all
		switch q.Get("range") {
		case "today":
			f.From = time.Now().Add(-24 * time.Hour)
		case "7d":
			f.From = time.Now().Add(-7 * 24 * time.Hour)
		case "30d":
			f.From = time.Now().Add(-30 * 24 * time.Hour)
		}

		items, total, err := repo.List(r.Context(), f)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		// M26: 成功率按筛选条件下的全量结果统计。只有仓储具备统计能力时
		// 才展示，绝不用当前页 items 推算（第 1 页全成功会显示 100%）。
		var successRate any
		if sr, ok := repo.(audit.StatsRepo); ok {
			success, all, err := sr.ResultCounts(r.Context(), f)
			if err != nil {
				log.Printf("audit success rate: %v", err)
			} else {
				successRate = rate(success, all)
			}
		}
		writeJSON(w, 200, map[string]any{
			"items":        items,
			"total":        total,
			"page":         f.Page,
			"per_page":     f.PerPage,
			"success_rate": successRate,
		})
	}
}

// auditExportHandler streams the filtered audit log as CSV
// (gated by audit:export on the route table).
func auditExportHandler(repo audit.Repo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if repo == nil {
			writeErr(w, 500, 5000, "audit repository unavailable")
			return
		}
		q := r.URL.Query()
		f := audit.Filter{
			User:   q.Get("user"),
			Type:   q.Get("type"),
			Result: q.Get("result"),
			Page:   -1, // export ignores pagination
		}
		if from := q.Get("from"); from != "" {
			if t, err := time.Parse(time.RFC3339, from); err == nil {
				f.From = t
			}
		}
		if to := q.Get("to"); to != "" {
			if t, err := time.Parse(time.RFC3339, to); err == nil {
				f.To = t
			}
		}

		items, _, err := repo.List(r.Context(), f)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		filename := fmt.Sprintf("dockops-audit-%s.csv", nowStamp())
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "time", "user", "node", "type", "action", "result", "params", "client_ip", "duration_ms"})
		for _, it := range items {
			// M25: neutralize spreadsheet formula injection in every cell.
			_ = cw.Write(audit.EscapeCSVFields([]string{
				fmt.Sprintf("%d", it.ID),
				it.OccurredAt.Format("2006-01-02 15:04:05"),
				it.ActorName, it.NodeName, it.ObjectType, it.Action, it.Result,
				paramsToCSV(it.Params), it.ClientIP,
				ptrToDur(it.DurationMs),
			}))
		}
		cw.Flush()
	}
}

// ─── shared helpers ──────────────────────────────────────────

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return def
}

func rate(success, total int) any {
	if total == 0 {
		return nil
	}
	v := float64(success) / float64(total) * 100
	return float64(int(v*10)) / 10 // one decimal
}

func paramsToCSV(p any) string {
	if p == nil {
		return ""
	}
	if b, err := json.Marshal(p); err == nil {
		return string(b)
	}
	return ""
}

func ptrToDur(p *int64) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%dms", *p)
}
