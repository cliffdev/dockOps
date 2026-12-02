package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
)

type csvRepo struct{ rows []audit.Record }

func (r *csvRepo) List(ctx context.Context, f audit.Filter) ([]audit.Record, int, error) {
	return r.rows, len(r.rows), nil
}

func TestAuditExportEscapesFormulaCells(t *testing.T) {
	repo := &csvRepo{rows: []audit.Record{{
		ID:         1,
		OccurredAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		ActorName:  "=HYPERLINK(\"http://evil\")",
		NodeName:   "+cmd|calc",
		ObjectType: "=", // CSV-injection payload
		Action:     "-1+1",
		Result:     "success",
		Params:     map[string]any{"k": "@import"},
	}}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/audit/export", nil)
	auditExportHandler(repo)(w, r)

	body := w.Body.String()
	if w.Code != 200 {
		t.Fatalf("status = %d %s", w.Code, body)
	}
	// Every cell beginning with a formula char must be prefixed with a quote.
	for _, dangerous := range []string{
		`'=HYPERLINK`, `'+cmd|calc`, `'=`, `'-1+1`,
	} {
		if !strings.Contains(body, dangerous) {
			t.Errorf("CSV missing escaped cell %q in:\n%s", dangerous, body)
		}
	}
	// JSON params are quoted by CSV writer; ensure the leading @ in the JSON
	// value is neutralized inside the params cell.
	if !strings.Contains(body, `@import`) {
		t.Errorf("params missing in CSV: %s", body)
	}
}
