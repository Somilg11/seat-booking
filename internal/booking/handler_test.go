package booking

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPI(t *testing.T) {
	mux := http.NewServeMux()
	NewHandler(NewService(NewConcurrentStore(time.Minute), DefaultMovies)).Register(mux)

	call := func(method, path, body string, wantStatus int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != wantStatus {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, rec.Code, rec.Body, wantStatus)
		}
		if wantStatus == http.StatusNoContent {
			return nil
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: body %q is not a JSON object", method, path, rec.Body)
		}
		if wantStatus >= 400 && out["error"] == nil {
			t.Fatalf("%s %s: missing error message", method, path)
		}
		return out
	}
	const alice, bob = `{"user_id":"alice"}`, `{"user_id":"bob"}`

	call("POST", "/movies/dune/seats/A1/hold", `not json`, 400)
	call("POST", "/movies/dune/seats/A1/hold", `{}`, 400)
	call("POST", "/movies/nope/seats/A1/hold", alice, 404)
	call("POST", "/movies/dune/seats/Z9/hold", alice, 404)
	call("GET", "/movies/nope/seats", "", 404)

	held := call("POST", "/movies/dune/seats/A1/hold", alice, 201)
	if held["movie_id"] != "dune" || held["status"] != StatusHeld || held["expires_at"] == nil {
		t.Fatalf("unexpected hold response: %v", held)
	}
	session := "/sessions/" + held["session_id"].(string)

	call("POST", "/movies/dune/seats/A1/hold", bob, 409)
	call("PUT", session+"/confirm", bob, 403)
	call("DELETE", session, bob, 403)
	call("PUT", session+"/confirm", alice, 200)
	call("DELETE", session, alice, 409)
	call("PUT", "/sessions/unknown/confirm", alice, 404)

	other := call("POST", "/movies/dune/seats/A2/hold", bob, 201)
	call("DELETE", "/sessions/"+other["session_id"].(string), bob, 204)
}
