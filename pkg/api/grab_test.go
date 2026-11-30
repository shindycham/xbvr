package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	restful "github.com/emicklei/go-restful/v3"
)

// The Downloads page triggers the poll with a body-less POST. Refresh used to
// answer 415 Unsupported Media Type for that, because the route inherited the
// web service's JSON-only Consumes although it reads no entity.
func TestGrabRefreshAcceptsPostWithoutBody(t *testing.T) {
	container := restful.NewContainer()
	container.Add(GrabResource{}.WebService())

	req := httptest.NewRequest(http.MethodPost, "/api/grab/refresh", nil)
	rec := httptest.NewRecorder()
	container.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/grab/refresh without body = %d, want %d (body %q)",
			rec.Code, http.StatusOK, rec.Body.String())
	}
}
