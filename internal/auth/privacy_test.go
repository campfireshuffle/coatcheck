package auth

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCallbackDoesNotReflectProviderError(t *testing.T) {
	manager := NewManager("http://127.0.0.1/oauth/callback", nil)
	pending := make(chan answer, 1)
	manager.pending["waiting"] = &callback{code: pending}
	r := httptest.NewRequest("GET", "http://127.0.0.1/oauth/callback?state=waiting&error=private-access-token", nil)
	w := httptest.NewRecorder()
	manager.Callback(w, r)
	if w.Code != 400 || strings.Contains(w.Body.String(), "private-access-token") {
		t.Fatalf("callback reflected provider error: %d %s", w.Code, w.Body)
	}
	select {
	case got := <-pending:
		if got.err == nil {
			t.Fatal("refused sign-in was not cancelled")
		}
	default:
		t.Fatal("refused sign-in was not cancelled")
	}
}
