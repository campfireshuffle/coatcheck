import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const root = process.argv[2] || '.'
const { api, clearsSignIn, describe, mcpJSON, parseStatus, planServer, serverProblem, source } = await import(pathToFileURL(resolve(root, 'web/src/api.ts')))

// An admin MCP in memory: it answers initialize, records each tool call and answers it with `answer`.
const calls = []
let answer = () => ({ content: [], structuredContent: { result: 'ok' } })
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
const check = async (property, label, run) => {
  try {
    calls.length = 0
    await run()
  } catch (e) {
    failed++
    console.log(`FAIL ${property} ${label}: ${e.message.split('\n')[0]}`)
  }
}
// The one tool call made: its name and arguments, sent to the admin MCP with the browser header.
const sent = () => {
  assert.equal(calls.length, 1, 'one tool call')
  assert.equal(new URL(calls[0].url).pathname, '/v1/admin/mcp')
  assert.equal(calls[0].method, 'POST')
  assert.equal(calls[0].header, '1')
  return [calls[0].tool, calls[0].args]
}

const server = (over) => ({ endpoint: '', signedIn: false, available: false, unavailable: '', skipped: [], ...over })
const alpha = server({ id: 'sid-alpha', name: 'alpha', url: 'https://mcp.example.com/mcp', dir: '', icon: '🔷', profiles: ['pid-work'], signedIn: true })
const skills = server({ id: 'sid-skills', name: 'skills', url: '', dir: '/skills', icon: 'auto', profiles: ['pid-work'] })
const memory = server({ id: 'sid-memory', name: 'memory', url: '', dir: '', command: 'npx -y pkg', env: { TOKEN: 'x' }, cwd: '~/work', icon: 'auto', profiles: [] })
const status = { listen: '', config: '', profiles: [], servers: [alpha, skills, memory, server({ id: 'sid-alpha-2', name: 'alpha-2', profiles: ['pid-home'] })] }
const form = (over) => ({ name: 'new', kind: 'url', address: 'https://example.com/mcp', profiles: ['pid-work'], ...over })

// Adding never changes or drops an existing server: a taken name is reported, not sent.
await check('existing-name', 'add with a taken name', () => {
  const plan = planServer(status, undefined, form({ name: 'alpha' }))
  assert.equal(plan.kind, 'exists')
  assert.equal(plan.server.id, alpha.id)
})
await check('set-server', 'add a new server', async () => {
  const plan = planServer(status, undefined, form({}))
  assert.equal(plan.kind, 'save')
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent(), ['set_server', { name: 'new', url: 'https://example.com/mcp', profiles: ['pid-work'] }])
})
// Editing targets the ID; what the form does not show, such as the icon, stays as it is.
await check('set-server', 'edit targets the ID and moves', async () => {
  const plan = planServer(status, alpha, form({ name: 'alpha', address: 'https://mcp.example.com/v2', profiles: ['pid-home'] }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent(), ['set_server', { server: 'sid-alpha', url: 'https://mcp.example.com/v2', profiles: ['pid-home'] }])
})
await check('set-server', 'edit a folder server', async () => {
  const plan = planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '/other' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent()[1], { server: 'sid-skills', dir: '/other', profiles: ['pid-work'] })
})
await check('set-server', 'edit renames by ID', async () => {
  const plan = planServer(status, skills, form({ name: 'team', kind: 'dir', address: '/skills' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent()[1], { server: 'sid-skills', name: 'team', dir: '/skills', profiles: ['pid-work'] })
})
// A stdio server: the command, its variables (blank rows dropped) and an optional folder.
await check('stdio', 'add a command', async () => {
  const plan = planServer(status, undefined, form({ kind: 'command', address: 'npx -y pkg', env: [['TOKEN', 'a=b'], ['', '']], cwd: '' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent()[1], { name: 'new', command: 'npx -y pkg', env: { TOKEN: 'a=b' }, profiles: ['pid-work'] })
})
await check('stdio', 'edit replaces the variables and keeps the folder', async () => {
  const plan = planServer(status, memory, form({ name: 'memory', kind: 'command', address: 'uvx pkg', env: [], cwd: '~/work' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent()[1], { server: 'sid-memory', command: 'uvx pkg', env: {}, cwd: '~/work', profiles: ['pid-work'] })
})
await check('stdio', 'clearing the folder sets home', () =>
  assert.equal(planServer(status, memory, form({ name: 'memory', kind: 'command', address: 'npx -y pkg', env: [], cwd: '' })).spec.cwd, '~'))
await check('stdio', 'a command server becomes a URL server', () =>
  assert.deepEqual(planServer(status, memory, form({ name: 'memory' })).spec, { url: 'https://example.com/mcp', profiles: ['pid-work'] }))
await check('stdio-invalid', 'a command, variable names and a folder path', () => {
  const plan = (over) => planServer(status, undefined, form({ kind: 'command', address: 'npx -y pkg', ...over }))
  assert.deepEqual(plan({ address: '' }), { kind: 'invalid', field: 'address', message: 'Enter a command.' })
  assert.deepEqual(plan({ env: [['1X', 'v']] }), { kind: 'invalid', field: 'env', message: "1X isn't a variable name.", rows: [0] })
  assert.deepEqual(plan({ env: [['', ''], ['', 'v']] }), { kind: 'invalid', field: 'env', message: 'Enter a variable name.', rows: [1] })
  assert.deepEqual(plan({ env: [['TZ', 'UTC'], ['A', '1'], ['TZ', 'GMT']] }), { kind: 'invalid', field: 'env', message: 'TZ is set twice.', rows: [0, 2] })
  assert.deepEqual(plan({ cwd: 'work' }), { kind: 'invalid', field: 'cwd', message: 'Enter a path starting with / or ~.' })
  assert.deepEqual(serverProblem('server q: env: "X-Y" is not a variable name'), { field: 'env', message: '"X-Y" is not a variable name' })
  assert.deepEqual(serverProblem('server q: command: unterminated quoted string'), { field: 'address', message: 'unterminated quoted string' })
})
await check('stdio', 'status keeps the command, variables and folder', () => {
  const [s] = parseStatus({ servers: [{ id: 's', name: 'm', transport: 'stdio', command: 'npx -y pkg', env: { A: '1' }, cwd: '~/w', profiles: [] }], profiles: [] }).servers
  assert.deepEqual([s.command, s.env, s.cwd], ['npx -y pkg', { A: '1' }, '~/w'])
})
await check('status', 'a server being checked says so', () =>
  assert.equal(parseStatus({ servers: [{ id: 's', name: 'm', checking: true, profiles: [] }], profiles: [] }).servers[0].checking, true))
await check('existing-name', 'a rename onto another server stops', () =>
  assert.deepEqual(planServer(status, skills, form({ name: 'alpha', kind: 'dir', address: '/skills' })), { kind: 'exists', server: alpha }))
// A tag change sends that one tag, never a list of profiles; Duplicate leaves the name to the daemon.
await check('tags', 'a tag change sends that one tag', async () => {
  await api.link('sid-alpha', 'pid-home')
  assert.deepEqual(sent(), ['link', { server: 'sid-alpha', profile: 'pid-home' }])
  calls.length = 0
  await api.link('sid-alpha', 'pid-home', true)
  assert.deepEqual(sent(), ['link', { server: 'sid-alpha', profile: 'pid-home', unlink: true }])
})
await check('duplicate', 'duplicate names the server alone', async () => {
  await api.duplicateServer('sid-alpha')
  assert.deepEqual(sent(), ['duplicate_server', { server: 'sid-alpha' }])
})

// A new origin clears the server's sign-in, so the form must say so first.
await check('origin-warning', 'new host', () =>
  assert.equal(clearsSignIn(alpha, { url: 'https://mcp2.example.com/mcp', profiles: [] }), true))
await check('origin-warning', 'url to folder', () =>
  assert.equal(clearsSignIn(alpha, { dir: '/skills', profiles: [] }), true))
await check('origin-warning', 'same origin, new path', () =>
  assert.equal(clearsSignIn(alpha, { url: 'https://MCP.example.com:443/v2', profiles: [] }), false))
await check('origin-warning', 'nothing signed in', () =>
  assert.equal(clearsSignIn({ ...alpha, signedIn: false }, { url: 'https://x.example/mcp', profiles: [] }), false))

await check('profile', 'create, rename and delete by ID', async () => {
  await api.setProfile(undefined, { name: 'research', icon: '🧪' })
  assert.deepEqual(sent(), ['set_profile', { name: 'research', icon: '🧪' }])
  calls.length = 0
  await api.setProfile('pid-work', { name: 'job', icon: '💼' })
  assert.deepEqual(sent(), ['set_profile', { profile: 'pid-work', name: 'job', icon: '💼' }])
  calls.length = 0
  await api.removeProfile('pid-work')
  assert.deepEqual(sent(), ['remove_profile', { profile: 'pid-work' }])
})
// MCP JSON is the export tool's entries for the servers asked for, in their order.
await check('export', 'MCP JSON is what the export tool returns', async () => {
  answer = () => ({ content: [], structuredContent: { mcpServers: { alpha: { type: 'http', url: 'http://e/a' }, other: { type: 'http', url: 'http://e/o' }, skills: { type: 'http', url: 'http://e/s' } } } })
  const json = await mcpJSON([alpha, skills])
  answer = () => ({ content: [], structuredContent: { result: 'ok' } })
  assert.deepEqual(sent(), ['export', {}])
  assert.equal(json, '{\n  "mcpServers": {\n    "alpha": {\n      "type": "http",\n      "url": "http://e/a"\n    },\n    "skills": {\n      "type": "http",\n      "url": "http://e/s"\n    }\n  }\n}\n')
})
await check('remove', 'removing a row removes the server', async () => {
  await api.removeServer('sid-alpha')
  assert.deepEqual(sent(), ['remove_server', { server: 'sid-alpha' }])
})
await check('sign-in', 'sign-in and sign-out name the server alone', async () => {
  await api.signIn('sid-alpha')
  await api.signOut('sid-alpha')
  assert.deepEqual(calls.map((c) => [c.tool, c.args]), [['sign_in', { server: 'sid-alpha' }], ['sign_out', { server: 'sid-alpha' }]])
})

// An unavailable server keeps its reason, never only a flag.
await check('status', 'unavailable keeps the reason', async () => {
  const reason = 'folder ~/team not found'
  const raw = { servers: [{ id: 's', name: 'team', dir: '~/team', profiles: ['p'], unavailable: reason, signedIn: true }], profiles: [] }
  const [team] = parseStatus(raw).servers
  assert.equal(team.unavailable, reason)
  assert.equal(team.signedIn, false)
  assert.deepEqual(team.profiles, ['p'])
  answer = () => ({ content: [], structuredContent: raw })
  try {
    assert.equal((await api.status()).servers[0].unavailable, reason)
    assert.deepEqual(sent(), ['status', {}])
  } finally {
    answer = () => ({ content: [], structuredContent: { result: 'ok' } })
  }
})

const failing = async (result, run) => {
  answer = () => ({ isError: true, ...result })
  try {
    await run()
  } finally {
    answer = () => ({ content: [], structuredContent: { result: 'ok' } })
  }
}

// A folder keeps the reason for each skill it skipped.
await check('skipped', 'skipped skills keep their reasons', () => {
  const skipped = ['old: unexpected frontmatter field version']
  const raw = { servers: [{ id: 's', name: 'team', dir: '~/team', profiles: [], available: true, skipped }], profiles: [] }
  assert.deepEqual(parseStatus(raw).servers[0].skipped, skipped)
})

// A failed sign-in says why, in the toast and on the row.
await check('sign-in-error', 'a failed sign-in keeps its cause and detail', async () => {
  const why = { cause: 'authorization failed', detail: 'GET auth.example.com/.well-known/oauth-authorization-server: HTTP 404' }
  const raw = { servers: [{ id: 's', name: 'team', url: 'https://example.com/mcp', profiles: ['p'], signInError: why }], profiles: [] }
  assert.deepEqual(parseStatus(raw).servers[0].signInError, why)
  await failing({ content: [{ type: 'text', text: 'sign-in failed: authorization failed' }], structuredContent: why }, () =>
    assert.rejects(api.signIn('s'), (error) => {
      assert.deepEqual(error.why, why)
      assert.equal(describe(error, 'sign in to team'), "Couldn't sign in to team: authorization failed.")
      return true
    }))
})

await check('profile-error', 'preserve the tool validation error', async () => {
  const message = 'profile research: icon must be at most 64 bytes of text without control characters'
  await failing({ content: [{ type: 'text', text: message }] }, () =>
    assert.rejects(api.setProfile('research', { icon: '\t' }), (error) => {
      assert.equal(error.kind, 'tool')
      assert.equal(error.message, message)
      return true
    }))
})
await check('tool-error', 'a refused change keeps the daemon\'s reason', async () => {
  await failing({ content: [{ type: 'text', text: 'save config.toml: permission denied' }] }, () =>
    assert.rejects(api.setServer('sid-alpha', { profiles: [] }), (error) => {
      assert.equal(describe(error, 'change the profiles of alpha'), "Couldn't change the profiles of alpha: save config.toml: permission denied")
      return true
    }))
})
await check('gone', 'a target that no longer exists says so', async () => {
  await failing({ content: [{ type: 'text', text: 'no server "sid-alpha"' }] }, () =>
    assert.rejects(api.removeServer('sid-alpha'), (error) => {
      assert.equal(describe(error, 'remove alpha'), "Couldn't remove alpha: it no longer exists.")
      return true
    }))
})

// Only a request that got no answer reads as "not running"; a refusal keeps the daemon's words.
const answering = async (reply, run) => {
  answer = reply
  try {
    await run()
  } finally {
    answer = () => ({ content: [], structuredContent: { result: 'ok' } })
  }
}
await check('refused', 'no answer is offline', () =>
  answering(() => { throw new TypeError('fetch failed') }, () =>
    assert.rejects(api.status(), (error) => {
      assert.equal(error.kind, 'offline')
      assert.match(describe(error, 'load'), /isn't running/)
      return true
    })))
await check('refused', 'an HTTP 403 keeps its message', () =>
  answering(() => new Response('forbidden origin', { status: 403 }), () =>
    assert.rejects(api.status(), (error) => {
      assert.equal(error.kind, 'refused')
      assert.match(describe(error, 'load'), /^Couldn't load: .*forbidden origin$/)
      return true
    })))
await check('refused', 'a JSON-RPC error keeps its message', () =>
  answering(() => ({ rpcError: { code: -32602, message: 'unknown tool "nope"' } }), () =>
    assert.rejects(api.status(), (error) => {
      assert.equal(error.kind, 'refused')
      assert.match(describe(error, 'load'), /unknown tool "nope"/)
      return true
    })))
// The server form: an empty name asks for one; the daemon's reason shows under its own field.
await check('server-empty', 'an empty name asks for one', () =>
  assert.deepEqual(planServer(status, undefined, form({ name: '' })), { kind: 'invalid', field: 'name', message: 'Enter a name.' }))
await check('server-error', 'a refused URL keeps its reason', () => {
  assert.deepEqual(serverProblem('server q1: url must not contain a query'), { field: 'address', message: 'url must not contain a query' })
  assert.deepEqual(serverProblem('folder /nope/x not found'), { field: 'address', message: 'folder /nope/x not found' })
  assert.deepEqual(serverProblem('server q1: name already used'), { field: 'name', message: 'name already used' })
})
// A folder in a home folder shows as ~.
await check('source', 'home folders read as ~', () => {
  assert.equal(source(server({ dir: '/home/someone/skills' })), '~/skills')
  assert.equal(source(server({ dir: '/home/someone' })), '~')
  assert.equal(source(server({ dir: '/srv/skills' })), '/srv/skills')
  assert.equal(source(server({ url: 'https://mcp.example.com/mcp', dir: '' })), 'mcp.example.com')
  assert.equal(source(memory), 'npx -y pkg')
})

if (failed) {
  console.log(`FAIL: ${failed} API contract assertions`)
  process.exit(1)
}
console.log('PASS: UI API contract (set-server, existing-name, tags, duplicate, origin-warning, profile, export, remove, sign-in, status, skipped, sign-in-error, tool-error, gone, refused, server-empty, server-error, source, stdio, stdio-invalid)')
