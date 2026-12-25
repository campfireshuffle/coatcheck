import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const root = process.argv[2] || '.'
const { call, describe, formOf, mcpJSON, parseStatus, saveServer, source } = await import(pathToFileURL(resolve(root, 'web/src/api.ts')))

// An admin MCP in memory: it answers initialize, records each tool call and answers it with `answer`.
const calls = []
const ok = () => ({ content: [], structuredContent: { result: 'ok' } })
let answer = ok
globalThis.fetch = async (url, init = {}) => {
  const message = JSON.parse(init.body ?? 'null')
  const headers = new Headers(init.headers)
  if (!message || !('id' in message)) return new Response(null, { status: 202 })
  let result
  if (message.method === 'initialize')
    result = { protocolVersion: message.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'coatcheck', version: '1' } }
  else {
    calls.push({ url: String(url), method: init.method, header: headers.get('X-Coatcheck'), tool: message.params.name, args: message.params.arguments })
    result = answer(message.params)
    if (result instanceof Response) return result
    if (result.rpcError) return new Response(JSON.stringify({ jsonrpc: '2.0', id: message.id, error: result.rpcError }), { status: 200, headers: { 'Content-Type': 'application/json' } })
  }
  return new Response(JSON.stringify({ jsonrpc: '2.0', id: message.id, result }), { status: 200, headers: { 'Content-Type': 'application/json' } })
}

let failed = 0
// Runs one check with the daemon answering `reply`.
const check = async (property, label, run, reply = ok) => {
  try {
    calls.length = 0
    answer = reply
    await run()
  } catch (e) {
    failed++
    console.log(`FAIL ${property} ${label}: ${e.message.split('\n')[0]}`)
  }
}
const sent = () => calls.map((c) => [c.tool, c.args])
const refusing = (text, structuredContent) => () => ({ isError: true, content: [{ type: 'text', text }], ...(structuredContent && { structuredContent }) })
// The error a failing call throws.
const thrown = (run) => run().then(() => assert.fail('nothing was refused'), (e) => e)

const [alpha, memory, acme, keyed] = parseStatus({ profiles: [], servers: [
  { id: 'sid-alpha', name: 'alpha', url: 'https://mcp.example.com/mcp', icon: '🔷' },
  { id: 'sid-memory', name: 'memory', transport: 'stdio', command: 'npx -y pkg', env: { TOKEN: 'x' }, cwd: '~/work' },
  { id: 'sid-acme', name: 'acme', url: 'https://acme.example.com/mcp', clientId: 'acme-client', scopes: ['files.read'], clientSecretSet: true },
  { id: 'sid-keyed', name: 'keyed', url: 'https://keyed.example.com/mcp', apiKeyHeader: 'X-API-Key', apiKeySet: true },
] }).servers
// What saving the form sends, once `change` is typed into the form of `server`, or of a new one.
const saved = async (server, change, secrets, profiles = []) => {
  calls.length = 0
  const opened = formOf(server ?? {}, profiles)
  await saveServer(server?.id, opened, { ...opened, ...change }, secrets)
  return sent()
}
const spec = async (...args) => (await saved(...args))[0][1]
const added = { name: 'new', address: 'https://e.example.com/mcp' }

await check('refused', 'a call goes to the admin MCP with the browser header', async () => {
  await call('link', { server: 's', profile: 'p' })
  assert.deepEqual(calls, [{ url: 'http://127.0.0.1/v1/admin/mcp', method: 'POST', header: '1', tool: 'link', args: { server: 's', profile: 'p' } }])
})
// Adding sends what was filled in. Editing targets the ID and sends the address and what changed; profiles go one link
// at a time, only those ticked or unticked, so a change made elsewhere meanwhile stays.
await check('set-server', 'add a server', async () =>
  assert.deepEqual(await saved(undefined, { ...added, profiles: ['pid-work'] }), [['set_server', { name: 'new', url: 'https://e.example.com/mcp', profiles: ['pid-work'] }]]))
await check('set-server', 'edit targets the ID and moves', async () =>
  assert.deepEqual(await saved(alpha, { address: 'https://mcp.example.com/v2', profiles: ['pid-home'] }, {}, ['pid-work']), [
    ['set_server', { server: 'sid-alpha', url: 'https://mcp.example.com/v2' }],
    ['link', { server: 'sid-alpha', profile: 'pid-home' }],
    ['link', { server: 'sid-alpha', profile: 'pid-work', unlink: true }],
  ]))
await check('set-server', 'edit renames by ID', async () =>
  assert.deepEqual(await spec(alpha, { name: ' team ' }), { server: 'sid-alpha', url: 'https://mcp.example.com/mcp', name: 'team' }))
await check('server-empty', 'an empty name or address goes to the daemon to judge', async () =>
  assert.deepEqual(await spec(undefined, {}), { url: '', profiles: [] }))
// A stdio server: the command, its variables (blank rows dropped) and an optional folder.
const env = (...rows) => rows.map(([name, value], key) => ({ key, name, value }))
await check('stdio', 'add a command', async () => {
  const command = { name: 'new', transport: 'stdio', address: 'npx -y pkg' }
  assert.deepEqual(await spec(undefined, command), { name: 'new', command: 'npx -y pkg', profiles: [] })
  assert.deepEqual(await spec(undefined, { ...command, env: env(['TOKEN', 'a=b'], ['', '']), cwd: 'work' }),
    { name: 'new', command: 'npx -y pkg', env: { TOKEN: 'a=b' }, cwd: 'work', profiles: [] })
})
await check('stdio', 'an edit replaces the variables, and an emptied folder is home', async () =>
  assert.deepEqual(await spec(memory, { env: [], cwd: '' }), { server: 'sid-memory', command: 'npx -y pkg', env: {}, cwd: '~' }))
await check('stdio', 'a command server becomes a URL server', async () =>
  assert.deepEqual(await spec(memory, { transport: 'http', address: 'https://example.com/mcp' }), { server: 'sid-memory', url: 'https://example.com/mcp' }))
// The icon goes only when the form changed it; none is "auto", the type's glyph.
await check('icon', 'the icon is sent when it changes', async () => {
  assert.equal((await spec(undefined, { ...added, icon: '🐙' })).icon, '🐙')
  assert.equal((await spec(alpha, { icon: '' })).icon, 'auto')
})
// Sign-in (decision 004): a secret goes only when typed in, or as "" when cleared; API key clears the OAuth fields, and
// OAuth the API key; a command or a folder drops them all.
await check('signin-spec', 'an add sends only the fields filled in', async () => {
  assert.deepEqual(await spec(undefined, { ...added, client_id: ' my-client ', scopes: ' a  b ', authorization_server: 'https://auth.example.com' }, { client_secret: 's' }),
    { name: 'new', url: 'https://e.example.com/mcp', profiles: [], client_id: 'my-client', scopes: ['a', 'b'], authorization_server: 'https://auth.example.com', client_secret: 's' })
  assert.deepEqual(await spec(undefined, { ...added, method: 'api_key', api_key: '' }, { api_key_value: 'k' }),
    { name: 'new', url: 'https://e.example.com/mcp', profiles: [], api_key: 'Authorization', api_key_value: 'k' })
})
const url = { server: 'sid-acme', url: 'https://acme.example.com/mcp' }
await check('signin-spec', 'an edit sends what changed', async () => {
  assert.deepEqual(await spec(acme, {}), url)
  assert.deepEqual(await spec(acme, { client_id: '', scopes: '' }, { client_secret: '' }), { ...url, client_id: '', scopes: [], client_secret: '' })
  assert.deepEqual(await spec(keyed, {}), { server: 'sid-keyed', url: 'https://keyed.example.com/mcp' })
})
await check('signin-spec', 'one method clears the other; a command clears both', async () => {
  assert.deepEqual(await spec(acme, { method: 'api_key' }), { ...url, client_id: '', scopes: [], api_key: 'Authorization' })
  assert.deepEqual(await spec(keyed, { method: 'oauth', client_id: 'c' }), { server: 'sid-keyed', url: 'https://keyed.example.com/mcp', api_key: '', client_id: 'c' })
  assert.deepEqual(await spec(acme, { transport: 'stdio', address: 'npx pkg' }), { server: 'sid-acme', command: 'npx pkg', client_id: '', scopes: [] })
  assert.deepEqual(await spec(keyed, { transport: 'stdio', address: 'npx pkg' }), { server: 'sid-keyed', command: 'npx pkg', api_key: '' })
})
await check('signed-out', 'a save answers with what it did', async () => {
  const opened = formOf(alpha, [])
  assert.deepEqual(await saveServer('sid-alpha', opened, opened), { name: 'alpha', signedOut: true })
}, () => ({ content: [], structuredContent: { name: 'alpha', signedOut: true } }))

// The status is shown as the daemon sends it, with what it leaves out when empty.
await check('signin-status', 'status keeps every field', () => {
  const full = { id: 's', name: 'acme', transport: 'http', url: 'https://acme.example.com/mcp', profiles: ['p'], state: 'unavailable', unavailable: 'folder ~/team not found',
    skipped: ['old: unexpected frontmatter field version'], clientId: 'c', scopes: ['a', 'b'], authorizationServer: 'https://auth.example.com', clientSecretSet: true,
    signInState: 'signed in', signInOffered: true, signInNeeds: 'client_id', env: { A: '1' }, cwd: '~/w' }
  const [server, bare] = parseStatus({ servers: [full, { id: 'b', name: 'bare', profiles: [] }], profiles: [] }).servers
  assert.deepEqual({ ...server, ...full }, server)
  assert.deepEqual([bare.unavailable, bare.skipped, bare.scopes, bare.signInError, bare.signInOffered, bare.clientSecretSet, bare.signInNeeds], ['', [], [], null, false, false, ''])
})
await check('status', 'a missing list is an error, never an empty one', () => {
  for (const raw of [{}, { servers: [] }, { profiles: [] }]) assert.throws(() => parseStatus(raw), { kind: 'shape' })
})
// MCP JSON is the export tool's entries for the servers asked for, in their order.
const entry = (n) => ({ type: 'http', url: `http://e/${n}` })
await check('export', 'MCP JSON is what the export tool returns', async () => {
  assert.equal(await mcpJSON([memory, alpha]), JSON.stringify({ mcpServers: { memory: entry('m'), alpha: entry('a') } }, null, 2) + '\n')
  assert.deepEqual(sent(), [['export', {}]])
}, () => ({ content: [], structuredContent: { mcpServers: { alpha: entry('a'), other: entry('o'), memory: entry('m') } } }))

// The page never shows the CLI's next step ("; next: coatcheck …"): what is wrong stays, the command goes, in a
// sign-in's detail from a tool or the status, and in a refusal's message.
await check('signin-next', 'a status keeps what is wrong, without the CLI\'s next step', () => {
  const detail = (detail) => parseStatus({ servers: [{ id: 's', name: 'team', signInError: { cause: 'token request refused', detail } }], profiles: [] }).servers[0].signInError.detail
  assert.equal(detail('invalid_client: bad secret; next: coatcheck server edit --server team --client-secret'), 'invalid_client: bad secret')
  assert.equal(detail('next: coatcheck server edit --server team --client-id ID'), '')
  assert.equal(detail('HTTP 404 from the next: hop'), 'HTTP 404 from the next: hop')
})
await check('sign-in-error', 'a failed sign-in keeps its cause and detail', async () => {
  const e = await thrown(() => call('sign_in', { server: 's' }))
  assert.deepEqual([describe(e, 'sign in to team'), e.detail], ["Couldn't sign in to team: authorization failed.", 'GET auth.example.com: HTTP 404'])
}, refusing('sign-in failed: authorization failed', { cause: 'authorization failed', detail: 'GET auth.example.com: HTTP 404; next: coatcheck server edit' }))
await check('tool-error', 'a refusal keeps its reason and its field', async () => {
  const e = await thrown(() => call('set_server', { server: 's', client_secret: 'x' }))
  assert.deepEqual([e.kind, e.message, e.field, describe(e, 'save team')],
    ['tool', 'team: a client secret needs a client ID', 'client_secret', "Couldn't save team: team: a client secret needs a client ID"])
}, refusing('team: a client secret needs a client ID; next: coatcheck server edit --server team', { field: 'client_secret' }))
// Only a request that got no answer reads as "not running"; a refusal keeps the daemon's words.
for (const [label, reply, kind, words] of [
  ['no answer is offline', () => { throw new TypeError('fetch failed') }, 'offline', /isn't running/],
  ['an HTTP 403 keeps its message', () => new Response('forbidden origin', { status: 403 }), 'refused', /^Couldn't load: .*forbidden origin$/],
  ['a JSON-RPC error keeps its message', () => ({ rpcError: { code: -32602, message: 'unknown tool "nope"' } }), 'refused', /unknown tool "nope"/],
])
  await check('refused', label, async () => {
    const e = await thrown(() => call('status'))
    assert.equal(e.kind, kind)
    assert.match(describe(e, 'load'), words)
  }, reply)

// A folder in a home folder shows as ~; in a command, each word that starts with one.
await check('source', 'home folders read as ~', () => {
  for (const [server, shown] of [
    [{ dir: '/home/someone/skills' }, '~/skills'],
    [{ dir: '/home/someone' }, '~'],
    [{ dir: '/srv/skills' }, '/srv/skills'],
    [{ url: 'https://mcp.example.com/mcp' }, 'mcp.example.com'],
    [{ command: 'node /Users/someone/mcp/index.js --root=/home/other/data' }, 'node ~/mcp/index.js --root=~/data'],
    [{ command: 'uvx pkg --x=/opt/home/someone /Users/someone' }, 'uvx pkg --x=/opt/home/someone ~'],
  ])
    assert.equal(source({ url: '', dir: '', command: '', ...server }), shown)
})

if (failed) {
  console.log(`FAIL: ${failed} API contract assertions`)
  process.exit(1)
}
console.log('PASS: UI API contract (refused, set-server, server-empty, stdio, icon, signin-spec, signed-out, signin-status, status, export, signin-next, sign-in-error, tool-error, source)')
