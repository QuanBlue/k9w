package auth

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminWrappersAndGroupPolicy(t *testing.T) {
	h, b, _ := adminSetup(t)
	svc := h.svc

	if gp := svc.GroupPolicy(); gp == nil || len(gp.Allowed()) == 0 {
		t.Fatalf("GroupPolicy = %v", gp)
	}

	var gotSess Session
	okHandler := func(w http.ResponseWriter, r *http.Request, sess Session) error {
		gotSess = sess
		w.WriteHeader(http.StatusNoContent)
		return nil
	}

	addAuth := func(req *http.Request) {
		req.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
		req.Header.Set("Origin", b.origin)
		req.Header.Set("X-CSRF-Token", b.csrf)
	}

	// GET via AdminOnly(false) and Scoped(false)
	for name, handler := range map[string]http.Handler{
		"AdminOnly": svc.AdminOnly(false, okHandler),
		"Scoped":    svc.Scoped(false, okHandler),
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/x", nil)
		addAuth(req)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusNoContent {
			t.Fatalf("%s GET = %d %s", name, rr.Code, rr.Body.String())
		}
	}

	// POST via AdminOnlyBody, ScopedBody, AdminAction, AdminActionBody
	for name, handler := range map[string]http.Handler{
		"AdminOnlyBody":   svc.AdminOnlyBody(1024, okHandler),
		"ScopedBody":      svc.ScopedBody(1024, okHandler),
		"AdminAction":     svc.AdminAction(okHandler),
		"AdminActionBody": svc.AdminActionBody(1024, okHandler),
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/x", bytes.NewReader([]byte(`{}`)))
		addAuth(req)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusNoContent {
			t.Fatalf("%s POST = %d %s", name, rr.Code, rr.Body.String())
		}
	}

	// AdminUpload with multipart/form-data
	uploadReq := httptest.NewRequest(http.MethodPost, "/api/admin/upload", bytes.NewReader([]byte("--b--\r\n")))
	addAuth(uploadReq)
	uploadReq.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	rr := httptest.NewRecorder()
	svc.AdminUpload(1024, okHandler).ServeHTTP(rr, uploadReq)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("AdminUpload = %d %s", rr.Code, rr.Body.String())
	}

	// CheckAdminStepUp: valid right after login, then expired after AdminStepUpWindow.
	if err := svc.CheckAdminStepUp(gotSess); err != nil {
		t.Fatalf("CheckAdminStepUp fresh = %v", err)
	}
	h.clock.Advance(AdminStepUpWindow + 1)
	if err := svc.CheckAdminStepUp(gotSess); err != ErrStepUpRequired {
		t.Fatalf("CheckAdminStepUp expired = %v", err)
	}
}
