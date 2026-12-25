package auth

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
)

// docs/client-metadata.json, published at ClientMetadataURL, is the
// document sign-in relies on: the same fields as the code's, its own URL as
// client_id, and the default listener's redirect URL.
func TestClientMetadataDocument(t *testing.T) {
	raw, err := os.ReadFile("../../docs/client-metadata.json")
	if err != nil {
		t.Fatal(err)
	}
	var published, code map[string]any
	if err := json.Unmarshal(raw, &published); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(clientMetadata)
	json.Unmarshal(encoded, &code)
	if !reflect.DeepEqual(published, code) {
		t.Fatalf("published document\n%v\ndiffers from the code's\n%v", published, code)
	}
	if published["client_id"] != ClientMetadataURL {
		t.Errorf("client_id %v, want %s", published["client_id"], ClientMetadataURL)
	}
	if !slices.Contains(clientMetadata.RedirectURIs, defaultRedirect) {
		t.Errorf("redirect_uris %v lack %s", clientMetadata.RedirectURIs, defaultRedirect)
	}
}
