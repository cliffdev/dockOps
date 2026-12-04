package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/go-chi/chi/v5"
)

// 阶段十七 P1-3：容器配置模板 API（全局共享；创建者/管理员可删）。

func templateListHandler(store container.TemplateStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "template store not configured")
			return
		}
		list, err := store.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, list)
	}
}

func templateSaveHandler(store container.TemplateStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "template store not configured")
			return
		}
		var body struct {
			Name    string          `json:"name"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid JSON body")
			return
		}
		uid := userIDFrom(r)
		tpl, err := store.Save(r.Context(), body.Name, body.Payload, uid)
		if err != nil {
			writeErr(w, 422, 4220, err.Error())
			return
		}
		writeJSON(w, 201, tpl)
	}
}

func templateDeleteHandler(store container.TemplateStore, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		if store == nil {
			writeErr(w, 501, 5000, "template store not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid template id")
			return
		}
		if err := store.Delete(r.Context(), id); err != nil {
			writeDomainErr(w, err)
			return
		}
		w.WriteHeader(204)
	}
}
