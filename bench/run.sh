#!/usr/bin/env bash
set -eo pipefail
cd "$(dirname "$0")/.."
usage() {
  printf '%s\n' 'Usage: bench/run.sh --scratch DIR [--port 17830] [--mutant | --fault NAME]'  \
    'Runs all performance anchors (~45 seconds plus builds and Keychain lookups).' \
    'DIR holds the binary, isolated config, logs and optional mutant overlay.' \
    '--mutant builds a temporary overlay with a 5 ms proxy-path delay.' \
    '--fault selects another doctor: sse, load-errors, resources, rss, or status.' \
    'Exit 0: all anchors met. Exit 1: an anchor or setup failed.'
}
scratch=''
port=17830
mutant=none
while (($#)); do
  case "$1" in
    --scratch) scratch="${2:?missing --scratch value}"; shift 2 ;;
    --port) port="${2:?missing --port value}"; shift 2 ;;
    --mutant) mutant=request; shift ;;
    --fault) mutant="${2:?missing --fault value}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 1 ;;
  esac
done
if [[ -z "$scratch" ]]; then usage >&2; exit 1; fi
mkdir -p "$scratch"
scratch="$(cd "$scratch" && pwd)"
export COATCHECK_BENCH_DIR="$scratch" COATCHECK_BENCH_PORT="$port"
export COATCHECK_BENCH_BINARY="$scratch/coatcheck"
overlay=()
if [[ "$mutant" != none ]]; then
  python3 - "$PWD" "$scratch" "$mutant" <<'PY'
import json, pathlib, sys
root, scratch = map(pathlib.Path, sys.argv[1:3])
fault = sys.argv[3]
if fault not in ('request', 'sse', 'load-errors', 'resources', 'rss', 'status'):
    sys.exit('unknown fault: ' + fault)
source = root / ('internal/proxy/proxy.go' if fault in ('request', 'sse', 'load-errors', 'resources') else 'internal/server/server.go')
text = source.read_text()
def insert(needle, addition):
    global text
    assert text.count(needle) == 1, needle
    text = text.replace(needle, needle + addition)
proxy = 'func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {'
if fault == 'request':
    insert(proxy, '\n\ttime.Sleep(5 * time.Millisecond)')
elif fault == 'load-errors':
    insert(proxy, '\n if r.URL.Query().Get("perf-load") == "1" { http.Error(w, "mutant load error", 503); return }')
elif fault == 'sse':
    insert(proxy, '\n\tif r.Header.Get("Accept") == "text/event-stream" { w = mutantWriter{w} }')
    text += '''
type mutantWriter struct { http.ResponseWriter }
func (w mutantWriter) Write(b []byte) (int, error) {
    time.Sleep(5 * time.Millisecond)
    return w.ResponseWriter.Write(b)
}
func (w mutantWriter) Flush() { w.ResponseWriter.(http.Flusher).Flush() }
'''
elif fault == 'resources':
    insert('import (', '\n "net"\n "sync"')
    insert('upstream, err := url.Parse(srv.URL)', '\n mutantLeak(upstream.Host)')
    text += '''
var mutantMu sync.Mutex
var mutantCalls int
var mutantConns []net.Conn
func mutantLeak(address string) {
    mutantMu.Lock()
    defer mutantMu.Unlock()
    mutantCalls++
    if mutantCalls % 100 != 0 { return }
    c, err := net.Dial("tcp", address)
    if err == nil { mutantConns = append(mutantConns, c) }
    go func() { time.Sleep(time.Hour) }()
}
'''
elif fault == 'rss':
    insert('import (', '\n "runtime"')
    insert('func New(configPath string, cfg *config.Config, ui fs.FS) *Server {', '\n runtime.KeepAlive(mutantMemory)')
    text += '''
var mutantMemory = make([]byte, 40 << 20)
func init() { for i := range mutantMemory { mutantMemory[i] = byte(i) } }
'''
elif fault == 'status':
    insert('func (s *Server) status(w http.ResponseWriter, r *http.Request) {', '\n time.Sleep(25 * time.Millisecond)')
replacement = scratch / (fault + '-mutant.go')
replacement.write_text(text)
(scratch / 'overlay.json').write_text(json.dumps({'Replace': {str(source): str(replacement)}}))
PY
  overlay=(-overlay "$scratch/overlay.json")
fi
printf 'Building real coatcheck serve (mutant=%s)\n' "$mutant"
go build "${overlay[@]}" -o "$COATCHECK_BENCH_BINARY" ./cmd/coatcheck
printf 'Measuring all anchors; a FAIL is a measured range miss, not suppressed.\n'
# go test returns 1 on any failed anchor, after running every subtest.
go test "${overlay[@]}" ./bench -run '^TestPerformance$' -count=1 -timeout=4m -v
