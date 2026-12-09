import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const root = process.argv[2] || '.'
const { api, clearsSignIn, describe, freeName, mcpJSON, parseStatus, planServer, specOf } = await import(pathToFileURL(resolve(root, 'web/src/api.ts')))
const calls = []
globalThis.fetch = async (path, options) => {
  calls.push({ path, ...options })
  if (options.method === 'GET') return { ok: true, status: 200, json: async () => ({ id: 'p', servers: [] }) }
  return { ok: true, status: 204 }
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
const mutation = () => {
  const sent = calls.filter((call) => call.method !== 'GET')
  assert.equal(sent.length, 1, 'one mutation')
  assert.equal(sent[0].headers['X-Coatcheck'], '1')
  assert.equal(sent[0].headers['Content-Type'], 'application/json')
  return { ...sent[0], body: JSON.parse(sent[0].body) }
}

const server = (over) => ({ endpoint: '', signedIn: false, available: false, unavailable: '', clients: [], ...over })
const alpha = server({ id: 'sid-alpha', name: 'alpha', url: 'https://mcp.example.com/mcp', dir: '', icon: '🔷', profiles: ['pid-work'], signedIn: true })
const skills = server({ id: 'sid-skills', name: 'skills', url: '', dir: '/skills', icon: 'auto', profiles: ['pid-work'] })
const status = { listen: '', config: '', profiles: [], servers: [alpha, skills, server({ id: 'sid-alpha-2', name: 'alpha-2', profiles: ['pid-home'] })] }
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
  const sent = mutation()
  assert.equal(sent.method, 'PUT')
  assert.equal(sent.path, '/v1/servers/new')
  assert.deepEqual(sent.body, { url: 'https://example.com/mcp', profiles: ['pid-work'] })
})
// Editing targets the ID and keeps what the form does not show (the icon); profiles replace its own.
await check('set-server', 'edit keeps the icon, targets the ID and moves', async () => {
  const plan = planServer(status, alpha, form({ name: 'alpha', address: 'https://mcp.example.com/v2', profiles: ['pid-home'] }))
  await api.setServer(plan.target, plan.spec)
  const sent = mutation()
  assert.equal(sent.path, '/v1/servers/sid-alpha')
  assert.deepEqual(sent.body, { url: 'https://mcp.example.com/v2', icon: '🔷', profiles: ['pid-home'] })
})
await check('set-server', 'edit a folder server', async () => {
  const plan = planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '/other' }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(mutation().body, { dir: '/other', icon: 'auto', profiles: ['pid-work'] })
})
await check('set-server', 'edit renames by ID', async () => {
  const plan = planServer(status, skills, form({ name: 'team', kind: 'dir', address: '/skills' }))
  await api.setServer(plan.target, plan.spec)
  const sent = mutation()
  assert.equal(sent.path, '/v1/servers/sid-skills')
  assert.deepEqual(sent.body, { name: 'team', dir: '/skills', icon: 'auto', profiles: ['pid-work'] })
})
await check('existing-name', 'a rename onto another server stops', () =>
  assert.deepEqual(planServer(status, skills, form({ name: 'alpha', kind: 'dir', address: '/skills' })), { kind: 'exists', server: alpha }))
// Tags and Duplicate resend the server as it is, in its profiles.
await check('tags', 'a tag change keeps the source and icon', () => {
  assert.deepEqual(specOf(alpha, ['pid-home']), { url: 'https://mcp.example.com/mcp', icon: '🔷', profiles: ['pid-home'] })
  assert.deepEqual(specOf(skills), { dir: '/skills', icon: 'auto', profiles: ['pid-work'] })
})
await check('duplicate', 'the next free name', () => {
  assert.equal(freeName(status, 'alpha'), 'alpha-3')
  assert.equal(freeName(status, 'skills'), 'skills-2')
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
  await api.setProfile('research', { icon: '🧪' })
  const created = mutation()
  assert.deepEqual([created.method, created.path], ['PUT', '/v1/profiles/research'])
  assert.deepEqual(created.body, { icon: '🧪' })
  calls.length = 0
  await api.setProfile('pid-work', { name: 'job', icon: '💼' })
  const renamed = mutation()
  assert.deepEqual([renamed.path, renamed.body.name], ['/v1/profiles/pid-work', 'job'])
  calls.length = 0
  await api.removeProfile('pid-work')
  assert.deepEqual([calls[0].method, calls[0].path], ['DELETE', '/v1/profiles/pid-work'])
  assert.equal(calls[0].headers['X-Coatcheck'], '1')
})
await check('settings', 'the admin switch', async () => {
  await api.setSettings({ admin: false })
  const sent = mutation()
  assert.deepEqual([sent.method, sent.path, sent.body], ['PUT', '/v1/settings', { admin: false }])
})
await check('export', 'MCP JSON as coatcheck export prints it', () =>
  assert.equal(mcpJSON([{ ...skills, endpoint: 'http://e/s' }, { ...alpha, endpoint: 'http://e/a' }]),
    '{\n  "mcpServers": {\n    "alpha": {\n      "type": "http",\n      "url": "http://e/a"\n    },\n    "skills": {\n      "type": "http",\n      "url": "http://e/s"\n    }\n  }\n}\n'))
await check('remove', 'removing a row removes the server', async () => {
  await api.removeServer('sid-alpha')
  assert.deepEqual([calls[0].method, calls[0].path], ['DELETE', '/v1/servers/sid-alpha'])
})
await check('sign-in', 'sign-in and sign-out name the server alone', async () => {
  await api.signIn('sid-alpha')
  await api.signOut('sid-alpha')
  assert.deepEqual(calls.map((c) => [c.method, c.path]), [['POST', '/v1/sign-in/sid-alpha'], ['POST', '/v1/sign-out/sid-alpha']])
})

// An unavailable server keeps its reason, never only a flag.
await check('status', 'unavailable keeps the reason', () => {
  const reason = 'folder ~/team not found'
  const raw = { servers: [{ id: 's', name: 'team', dir: '~/team', profiles: ['p'], unavailable: reason, signedIn: true }], profiles: [] }
  const [team] = parseStatus(raw).servers
  assert.equal(team.unavailable, reason)
  assert.equal(team.signedIn, false)
  assert.deepEqual(team.profiles, ['p'])
})

// A failed sign-in says why, in the toast and on the row.
await check('sign-in-error', 'a failed sign-in keeps its cause and detail', async () => {
  const why = { cause: 'authorization failed', detail: 'GET auth.example.com/.well-known/oauth-authorization-server: HTTP 404' }
  const raw = { servers: [{ id: 's', name: 'team', url: 'https://example.com/mcp', profiles: ['p'], signInError: why }], profiles: [] }
  assert.deepEqual(parseStatus(raw).servers[0].signInError, why)
  const fetch = globalThis.fetch
  globalThis.fetch = async () => new Response(JSON.stringify(why), { status: 502, headers: { 'Content-Type': 'application/json' } })
  try {
    await assert.rejects(api.signIn('s'), (error) => {
      assert.deepEqual(error.why, why)
      assert.equal(describe(error, 'sign in to team'), "Couldn't sign in to team: authorization failed.")
      return true
    })
  } finally {
    globalThis.fetch = fetch
  }
})

await check('profile-error', 'preserve the API validation error', async () => {
  const fetch = globalThis.fetch
  const message = 'profile research: icon must be at most 64 bytes of text without control characters'
  globalThis.fetch = async () => new Response(message + '\n', { status: 400 })
  try {
    await assert.rejects(api.setProfile('research', { icon: '\t' }), (error) => {
      assert.equal(error.status, 400)
      assert.equal(error.message, message)
      return true
    })
  } finally {
    globalThis.fetch = fetch
  }
})

if (failed) {
  console.log(`FAIL: ${failed} API contract assertions`)
  process.exit(1)
}
console.log('PASS: UI API contract (set-server, existing-name, tags, duplicate, origin-warning, profile, settings, export, remove, sign-in, status, sign-in-error)')
