package skills

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"unicode/utf8"
)

// Extension is the MCP Skills extension identifier.
const Extension = "io.modelcontextprotocol/skills"

// versions lists the protocol revisions served, newest first. 2026-07-28 is
// stateless (server/discover); the rest negotiate through initialize.
var versions = []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26"}

// The snapshot only changes on config reload.
const ttlMs = 60_000

var (
	capabilities = map[string]any{
		"resources":  map[string]any{},
		"extensions": map[string]any{Extension: map[string]any{}}, // directoryRead defaults to false
	}
	serverInfo = map[string]any{"name": "coatcheck", "version": "1"}
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func invalid(msg string) *rpcError { return &rpcError{-32602, msg} }

// ServeHTTP answers one JSON-RPC message per POST with a JSON response, the
// Streamable HTTP subset that needs no SSE stream or session.
func (s *Set) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "use POST", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		reply(w, http.StatusBadRequest, nil, nil, &rpcError{-32600, "invalid JSON-RPC request"})
		return
	}
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted) // notification
		return
	}
	result, err := s.call(req.Method, req.Params)
	reply(w, http.StatusOK, req.ID, result, err)
}

func reply(w http.ResponseWriter, status int, id json.RawMessage, result map[string]any, err *rpcError) {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if id == nil {
		msg["id"] = nil
	}
	if err != nil {
		msg["error"] = err
	} else {
		result["resultType"] = "complete"
		result["ttlMs"] = ttlMs
		result["cacheScope"] = "private"
		msg["result"] = result
	}
	body, encErr := json.Marshal(msg)
	if encErr != nil {
		body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": &rpcError{-32603, "reply has no JSON form"}})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

func (s *Set) call(method string, raw json.RawMessage) (map[string]any, *rpcError) {
	var params struct {
		URI             string `json:"uri"`
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
		return nil, invalid("params must be an object")
	}
	switch method {
	case "initialize":
		version := versions[1]
		if slices.Contains(versions[1:], params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		return map[string]any{"protocolVersion": version, "capabilities": capabilities, "serverInfo": serverInfo}, nil
	case "server/discover":
		return map[string]any{
			"supportedVersions": versions,
			"capabilities":      capabilities,
			"_meta":             map[string]any{"io.modelcontextprotocol/serverInfo": serverInfo},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "skills/list":
		return map[string]any{"skills": s.skills}, nil
	case "skills/get":
		i := slices.IndexFunc(s.skills, func(sk *skill) bool { return sk.URI == params.URI })
		if i < 0 {
			return nil, invalid("unknown skill " + params.URI)
		}
		return map[string]any{"skill": s.skills[i]}, nil
	case "resources/list":
		return map[string]any{"resources": s.resources()}, nil
	case "resources/read":
		f := s.files[params.URI]
		if f == nil {
			return nil, invalid("unknown resource " + params.URI)
		}
		content := map[string]any{"uri": f.uri, "mimeType": f.mime}
		if utf8.Valid(f.data) {
			content["text"] = string(f.data) // JSON round-trips valid UTF-8 exactly
		} else {
			content["blob"] = base64.StdEncoding.EncodeToString(f.data)
		}
		return map[string]any{"contents": []any{content}}, nil
	}
	return nil, &rpcError{-32601, "method not found: " + method}
}

func (s *Set) resources() []map[string]any {
	out := []map[string]any{}
	for _, sk := range s.skills {
		for _, res := range sk.Resources {
			f := s.files[res.URI]
			entry := map[string]any{"uri": f.uri, "name": f.name, "mimeType": f.mime, "size": res.Size}
			if f.uri == sk.URI {
				entry["name"] = sk.Frontmatter["name"]
				entry["description"] = sk.Frontmatter["description"]
			}
			out = append(out, entry)
		}
	}
	return out
}
