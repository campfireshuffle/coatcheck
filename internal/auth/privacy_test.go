package auth

import (
	"net/http/httptest"
	"strings"
	"testing"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
)

func TestCallbackDoesNotReflectProviderError(t *testing.T) {
	manager := NewManager("http://127.0.0.1/v1/oauth/callback", nil)
	pending := make(chan *mcpauth.AuthorizationResult, 1)
	manager.pending["waiting"] = &callback{code: pending}
	r := httptest.NewRequest("GET", "http://127.0.0.1/v1/oauth/callback?state=waiting&error=private-access-token", nil)
	w := httptest.NewRecorder()
	manager.Callback(w, r)
	if w.Code != 400 || strings.Contains(w.Body.String(), "private-access-token") {
		t.Fatalf("callback reflected provider error: %d %s", w.Code, w.Body)
	}
	select {
	case _, open := <-pending:
		if open {
			t.Fatal("refused sign-in was not cancelled")
		}
	default:
		t.Fatal("refused sign-in was not cancelled")
	}
}
