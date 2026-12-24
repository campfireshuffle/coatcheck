import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const root = process.argv[2] || '.'
const { api, describe, mcpJSON, parseStatus, planServer, saveServer, signInNeed, source, warnings } = await import(pathToFileURL(resolve(root, 'web/src/api.ts')))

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

const server = (over) => ({ endpoint: '', signedIn: false, available: false, unavailable: '', skipped: [], signInError: null,
  clientId: '', scopes: [], authorizationServer: '', apiKeyHeader: '', clientSecretSet: false, apiKeySet: false, signInState: '', signInOffered: false, ...over })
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
// Editing targets the ID; a field left as it was, such as the icon, is not sent.
// Profiles change one link at a time, only those ticked or unticked, so a link made elsewhere meanwhile stays.
await check('set-server', 'edit targets the ID and moves', async () => {
  const plan = planServer(status, alpha, form({ name: 'alpha', address: 'https://mcp.example.com/v2', icon: '🔷', profiles: ['pid-home'], before: ['pid-work'] }))
  await saveServer(plan)
  assert.deepEqual(calls.map((c) => [c.tool, c.args]), [
    ['set_server', { server: 'sid-alpha', url: 'https://mcp.example.com/v2' }],
    ['link', { server: 'sid-alpha', profile: 'pid-home' }],
    ['link', { server: 'sid-alpha', profile: 'pid-work', unlink: true }],
  ])
})
await check('set-server', 'edit a folder server', async () => {
  const plan = planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '/other', before: ['pid-work'] }))
  await saveServer(plan)
  assert.deepEqual(sent()[1], { server: 'sid-skills', dir: '/other' })
})
await check('set-server', 'edit renames by ID', async () => {
  const plan = planServer(status, skills, form({ name: 'team', kind: 'dir', address: '/skills', before: ['pid-work'] }))
  await saveServer(plan)
  assert.deepEqual(sent()[1], { server: 'sid-skills', name: 'team', dir: '/skills' })
})
// A stdio server: the command, its variables (blank rows dropped) and an optional folder.
await check('stdio', 'add a command', async () => {
  const plan = planServer(status, undefined, form({ kind: 'command', address: 'npx -y pkg', env: [['TOKEN', 'a=b'], ['', '']], cwd: '' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(sent()[1], { name: 'new', command: 'npx -y pkg', env: { TOKEN: 'a=b' }, profiles: ['pid-work'] })
})
await check('stdio', 'edit replaces the variables and keeps the folder', async () => {
  const plan = planServer(status, memory, form({ name: 'memory', kind: 'command', address: 'uvx pkg', env: [], cwd: '~/work', profiles: [] }))
  await saveServer(plan)
  assert.deepEqual(sent()[1], { server: 'sid-memory', command: 'uvx pkg', env: {}, cwd: '~/work' })
})
await check('stdio', 'clearing the folder sets home', () =>
  assert.equal(planServer(status, memory, form({ name: 'memory', kind: 'command', address: 'npx -y pkg', env: [], cwd: '' })).spec.cwd, '~'))
await check('stdio', 'a command server becomes a URL server', () =>
  assert.deepEqual(planServer(status, memory, form({ name: 'memory' })).spec, { url: 'https://example.com/mcp' }))
// The form checks only what it alone can tell, a variable set twice; the daemon judges the rest.
await check('stdio-invalid', 'a variable set twice', () => {
  const plan = (over) => planServer(status, undefined, form({ kind: 'command', address: 'npx -y pkg', ...over }))
  assert.deepEqual(plan({ env: [['TZ', 'UTC'], ['A', '1'], ['TZ', 'GMT']] }), { kind: 'invalid', field: 'env', message: 'TZ is set twice.', rows: [0, 2] })
  assert.deepEqual(plan({ env: [['1X', 'v']], cwd: 'work' }).spec, { name: 'new', command: 'npx -y pkg', env: { '1X': 'v' }, cwd: 'work', profiles: ['pid-work'] })
})
await check('stdio', 'status keeps the command, variables and folder', () => {
  const [s] = parseStatus({ servers: [{ id: 's', name: 'm', transport: 'stdio', command: 'npx -y pkg', env: { A: '1' }, cwd: '~/w', profiles: [] }], profiles: [] }).servers
  assert.deepEqual([s.command, s.env, s.cwd], ['npx -y pkg', { A: '1' }, '~/w'])
})
await check('status', 'a server being checked says so', () =>
  assert.equal(parseStatus({ servers: [{ id: 's', name: 'm', checking: true, profiles: [] }], profiles: [] }).servers[0].checking, true))
// The icon goes only when the form changed it; none is "auto", the type's glyph.
await check('icon', 'the icon is sent when it changes', () => {
  assert.equal(planServer(status, undefined, form({})).spec.icon, undefined)
  assert.equal(planServer(status, undefined, form({ icon: '🐙' })).spec.icon, '🐙')
  assert.equal(planServer(status, alpha, form({ name: 'alpha', icon: '🔷' })).spec.icon, undefined)
  assert.equal(planServer(status, alpha, form({ name: 'alpha', icon: '' })).spec.icon, 'auto')
  assert.equal(planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '/skills', icon: '' })).spec.icon, undefined)
})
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

// What a server change did comes from the daemon: the name it has now and whether it lost its sign-in.
await check('signed-out', 'a save says what it did', async () => {
  answer = () => ({ content: [], structuredContent: { id: 'sid-alpha', name: 'alpha', changed: true, signedOut: true } })
  try {
    assert.deepEqual(await api.setServer('sid-alpha', { dir: '/skills' }), { name: 'alpha', signedOut: true, warning: '' })
  } finally {
    answer = () => ({ content: [], structuredContent: { result: 'ok' } })
  }
})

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
// A change done only in part says so, whichever tool made it and however many calls it took.
await check('warning', 'a result\'s warning is kept', () => {
  assert.deepEqual(warnings({ result: 'removed', warning: 'the old sign-in could not be removed' }), ['the old sign-in could not be removed'])
  assert.deepEqual(warnings([{ result: 'removed' }, { result: 'removed', warning: 'w' }, undefined]), ['w'])
  assert.deepEqual(warnings({ name: 'alpha', changed: true }), [])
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

// The page never shows the CLI's next step ("; next: coatcheck …"): what is wrong stays, the command goes, in a
// sign-in's detail from a tool or the status, and in a refusal's message. Its own controls are the next step.
await check('signin-next', 'a failure keeps what is wrong, without the CLI\'s next step', async () => {
  const raw = (detail) => ({ servers: [{ id: 's', name: 'team', url: 'https://example.com/mcp', profiles: [], signInError: { cause: 'token request refused', detail } }], profiles: [] })
  const detail = (d) => parseStatus(raw(d)).servers[0].signInError.detail
  assert.equal(detail('invalid_client: bad secret: the client secret may be missing or wrong; next: coatcheck server edit --server team --client-secret'),
    'invalid_client: bad secret: the client secret may be missing or wrong')
  assert.equal(detail('next: coatcheck server edit --server team --client-id ID'), '')
  assert.equal(detail('; next: coatcheck server edit --server team --client-secret'), '')
  assert.equal(detail('HTTP 404 from the next: hop'), 'HTTP 404 from the next: hop')
  const why = { cause: 'server needs a client ID', detail: 'next: coatcheck server edit --server team --client-id ID' }
  await failing({ content: [{ type: 'text', text: 'sign-in failed: server needs a client ID; next: coatcheck server edit --server team --client-id ID' }], structuredContent: why }, () =>
    assert.rejects(api.signIn('s'), (error) => {
      assert.deepEqual(error.why, { cause: 'server needs a client ID', detail: '' })
      return true
    }))
  const refusal = 'team: a client secret needs a client ID; next: coatcheck server edit --server team --client-id ID --client-secret'
  await failing({ content: [{ type: 'text', text: refusal }], structuredContent: { field: 'client_secret' } }, () =>
    assert.rejects(api.setServer('s', { client_secret: 'x' }), (error) => {
      assert.deepEqual([error.message, error.field], ['team: a client secret needs a client ID', 'client_secret'])
      return true
    }))
  await failing({ content: [{ type: 'text', text: 'team: needs an API key; next: coatcheck server edit --server team --api-key' }] }, () =>
    assert.rejects(api.signIn('s'), (error) => {
      assert.equal(describe(error, 'sign in to team'), "Couldn't sign in to team: team: needs an API key")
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
// A target that no longer exists is known by the field the daemon names, not by its words.
for (const field of ['server', 'profile', 'profiles'])
  await check('gone', `a missing ${field} says so`, async () => {
    await failing({ content: [{ type: 'text', text: 'not found' }], structuredContent: { field } }, () =>
      assert.rejects(api.removeServer('sid-alpha'), (error) => {
        assert.equal(describe(error, 'remove alpha'), "Couldn't remove alpha: it no longer exists.")
        return true
      }))
  })
await check('gone', 'words alone keep the daemon\'s reason', async () => {
  await failing({ content: [{ type: 'text', text: 'no server "sid-alpha"' }] }, () =>
    assert.rejects(api.removeServer('sid-alpha'), (error) => {
      assert.equal(describe(error, 'remove alpha'), 'Couldn\'t remove alpha: no server "sid-alpha"')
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
// The server form leaves names and addresses to the daemon, whose refusal names the field at fault.
// An empty field says so under itself without a call; anything else filled in goes to the daemon to judge.
await check('server-empty', 'an empty name or address stops under its field', () => {
  assert.deepEqual(planServer(status, undefined, form({ name: '' })), { kind: 'invalid', field: 'name', message: 'Enter a name.' })
  assert.deepEqual(planServer(status, undefined, form({ address: '' })), { kind: 'invalid', field: 'address', message: 'Enter a URL.' })
  assert.deepEqual(planServer(status, undefined, form({ kind: 'command', address: '' })), { kind: 'invalid', field: 'address', message: 'Enter a command.' })
  assert.deepEqual(planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '' })), { kind: 'invalid', field: 'address', message: 'Enter a folder.' })
  assert.equal(planServer(status, undefined, form({ name: 'Local', address: 'ftp://x' })).kind, 'save')
})
await check('server-error', 'a refusal keeps its reason and its field', () =>
  failing({ content: [{ type: 'text', text: 'server names: use lowercase letters, digits and dashes, not an ID' }], structuredContent: { field: 'name' } }, () =>
    assert.rejects(api.setServer(undefined, { name: 'Local' }), (error) => {
      assert.deepEqual([error.kind, error.field, error.message], ['tool', 'name', 'server names: use lowercase letters, digits and dashes, not an ID'])
      return true
    })))
// Sign-in (decision 004): the form sends set_server's sign-in fields, only those changed. A secret goes only when
// typed in, or as "" when cleared; API key clears the OAuth fields, and OAuth the API key; a command or a folder drops
// them all. Status keeps the fields and whether each secret is set; never a secret.
const oauth = (over) => ({ method: 'oauth', clientId: '', scopes: '', authorizationServer: '', header: 'Authorization', ...over })
const acme = server({ id: 'sid-acme', name: 'acme', url: 'https://acme.example.com/mcp', icon: 'auto', profiles: [], clientId: 'acme-client', scopes: ['files.read'], clientSecretSet: true })
const keyed = server({ id: 'sid-keyed', name: 'keyed', url: 'https://keyed.example.com/mcp', icon: 'auto', profiles: [], apiKeyHeader: 'X-API-Key', apiKeySet: true })
const signIn = (editing, over, kind = 'url') =>
  planServer({ ...status, servers: [...status.servers, acme, keyed] }, editing, form({ name: editing?.name ?? 'new', kind, address: kind === 'url' ? 'https://e.example.com/mcp' : 'npx pkg', profiles: [], signIn: over })).spec
await check('signin-spec', 'an add sends only the fields filled in', () => {
  assert.deepEqual(signIn(undefined, oauth({})), { name: 'new', url: 'https://e.example.com/mcp', profiles: [] })
  assert.deepEqual(signIn(undefined, oauth({ clientId: ' my-client ', clientSecret: 's', scopes: ' a  b ', authorizationServer: 'https://auth.example.com' })),
    { name: 'new', url: 'https://e.example.com/mcp', profiles: [], client_id: 'my-client', scopes: ['a', 'b'], authorization_server: 'https://auth.example.com', client_secret: 's' })
  assert.deepEqual(signIn(undefined, oauth({ method: 'apiKey', header: '', apiKey: 'k' })),
    { name: 'new', url: 'https://e.example.com/mcp', profiles: [], api_key: 'Authorization', api_key_value: 'k' })
})
await check('signin-spec', 'an edit sends what changed, and keeps a secret left alone', () => {
  const as = (over) => oauth({ clientId: 'acme-client', scopes: 'files.read', ...over })
  assert.deepEqual(signIn(acme, as({})), { url: 'https://e.example.com/mcp' })
  assert.deepEqual(signIn(acme, as({ clientSecret: undefined })), { url: 'https://e.example.com/mcp' })
  assert.deepEqual(signIn(acme, as({ clientSecret: null })), { url: 'https://e.example.com/mcp', client_secret: '' })
  assert.deepEqual(signIn(acme, as({ clientSecret: 'new' })), { url: 'https://e.example.com/mcp', client_secret: 'new' })
  assert.deepEqual(signIn(acme, as({ clientId: '', scopes: '' })), { url: 'https://e.example.com/mcp', client_id: '', scopes: [] })
  assert.deepEqual(signIn(keyed, oauth({ method: 'apiKey', header: 'X-API-Key' })), { url: 'https://e.example.com/mcp' })
  assert.deepEqual(signIn(keyed, oauth({ method: 'apiKey', header: 'X-API-Key', apiKey: null })), { url: 'https://e.example.com/mcp', api_key_value: '' })
})
await check('signin-spec', 'one method clears the other; a command clears both', () => {
  assert.deepEqual(signIn(acme, oauth({ method: 'apiKey', apiKey: 'k' })),
    { url: 'https://e.example.com/mcp', client_id: '', scopes: [], api_key: 'Authorization', api_key_value: 'k' })
  assert.deepEqual(signIn(keyed, oauth({ clientId: 'c' })), { url: 'https://e.example.com/mcp', api_key: '', client_id: 'c' })
  assert.deepEqual(signIn(acme, oauth({}), 'command'), { command: 'npx pkg', env: {}, client_id: '', scopes: [] })
  assert.deepEqual(signIn(keyed, oauth({}), 'command'), { command: 'npx pkg', env: {}, api_key: '' })
  // Without the sign-in form, a URL keeps what the server has.
  assert.deepEqual(planServer(status, acme, form({ name: 'acme', profiles: [] })).spec, { url: 'https://example.com/mcp' })
})
await check('signin-need', 'a sign-in that needs a change names the field and why', () => {
  const need = (signInState, signInError = null) => signInNeed(server({ name: 'x', signInState, signInError }))
  assert.deepEqual(need('needs client ID', { cause: 'server needs a client ID', detail: 'next: …' }), { field: 'client-id', why: 'Server needs a client ID.' })
  assert.deepEqual(need('needs sign-in metadata', { cause: 'publishes no sign-in metadata', detail: '' }), { field: 'authorization-server', why: 'Publishes no sign-in metadata.' })
  assert.deepEqual(need('needs an API key'), { field: 'api-key', why: 'Needs an API key.' })
  for (const state of ['', 'signed in', 'not signed in', 'key set']) assert.equal(need(state), null)
})
await check('signin-status', 'status keeps the sign-in fields, only whether a secret is set, and whether a sign-in is offered', () => {
  const raw = { servers: [{ id: 's', name: 'acme', url: 'https://acme.example.com/mcp', profiles: [], state: 'signedIn', clientId: 'c', scopes: ['a', 'b'],
    authorizationServer: 'https://auth.example.com', apiKeyHeader: '', clientSecretSet: true, apiKeySet: false, signInState: 'signed in', next: '' }], profiles: [] }
  const [acmeStatus] = parseStatus(raw).servers
  assert.deepEqual([acmeStatus.clientId, acmeStatus.scopes, acmeStatus.authorizationServer, acmeStatus.apiKeyHeader, acmeStatus.clientSecretSet, acmeStatus.apiKeySet, acmeStatus.signInState],
    ['c', ['a', 'b'], 'https://auth.example.com', '', true, false, 'signed in'])
  const offered = parseStatus({ servers: [{ id: 'o', name: 'drive', url: 'https://drive.example.com/mcp', profiles: [], state: 'available', available: true, signInOffered: true }], profiles: [] })
  assert.deepEqual([offered.servers[0].signInOffered, acmeStatus.signInOffered], [true, false])
})

// A folder in a home folder shows as ~.
await check('source', 'home folders read as ~', () => {
  assert.equal(source(server({ dir: '/home/someone/skills' })), '~/skills')
  assert.equal(source(server({ dir: '/home/someone' })), '~')
  assert.equal(source(server({ dir: '/srv/skills' })), '/srv/skills')
  assert.equal(source(server({ url: 'https://mcp.example.com/mcp', dir: '' })), 'mcp.example.com')
  assert.equal(source(memory), 'npx -y pkg')
  // In a command, each word that starts with a home folder; another user's path inside a word stays.
  assert.equal(source(server({ command: 'node /Users/someone/mcp/index.js --root=/home/other/data' })), 'node ~/mcp/index.js --root=~/data')
  assert.equal(source(server({ command: 'uvx pkg --x=/opt/home/someone /Users/someone' })), 'uvx pkg --x=/opt/home/someone ~')
})

if (failed) {
  console.log(`FAIL: ${failed} API contract assertions`)
  process.exit(1)
}
console.log('PASS: UI API contract (signin-spec, signin-need, signin-status, set-server, existing-name, icon, tags, duplicate, signed-out, profile, export, remove, sign-in, warning, status, skipped, sign-in-error, signin-next, tool-error, gone, refused, server-empty, server-error, source, stdio, stdio-invalid)')
