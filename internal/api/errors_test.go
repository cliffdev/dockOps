package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/user"
)

// L6：500 响应不得回传内部错误文本；4xx 领域错误仍要保留语义。
func TestWriteDomainErrHidesInternalDetail(t *testing.T) {
	rec := httptest.NewRecorder()
	writeDomainErr(rec, errors.New("pq: relation \"ops_users\" does not exist"))

	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "ops_users") || strings.Contains(rec.Body.String(), "pq:") {
		t.Errorf("500 响应泄漏内部错误: %s", rec.Body.String())
	}
}

func TestWriteDomainErrKeepsDomainStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	writeDomainErr(rec, user.ErrPasswordWeak)

	if rec.Code != 422 {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "4227") {
		t.Errorf("业务错误码丢失: %s", rec.Body.String())
	}
}
