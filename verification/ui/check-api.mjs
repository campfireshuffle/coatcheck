import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const root = process.argv[2] || '.'
const { api, clearsSignIns, describe, parseStatus, planServer } = await import(pathToFileURL(resolve(root, 'web/src/api.ts')))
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

const member = (id, signedIn) => ({ id, name: id, endpoint: '', signedIn, available: false, unavailable: '', clients: [] })
const linear = {
  id: 'sid-linear', name: 'linear', url: 'https://mcp.linear.app/mcp', dir: '', icon: '🔷',
  profiles: [member('pid-work', true), member('pid-home', false)],
}
const skills = { id: 'sid-skills', name: 'skills', url: '', dir: '/skills', icon: 'auto', profiles: [member('pid-work', false)] }
const status = { listen: '', config: '', profiles: [], servers: [linear, skills] }
const form = (over) => ({ name: 'new', kind: 'url', address: 'https://example.com/mcp', profiles: ['pid-work'], ...over })

// Adding never changes or drops an existing server: a taken name is reported, not sent.
await check('existing-name', 'add with a taken name', () => {
  const plan = planServer(status, undefined, form({ name: 'linear' }))
  assert.equal(plan.kind, 'exists')
  assert.equal(plan.server.id, linear.id)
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
// Editing targets the ID and keeps what the form does not show (the icon).
await check('set-server', 'edit keeps the icon and targets the ID', async () => {
  const plan = planServer(status, linear, form({ name: 'linear', address: 'https://mcp.linear.app/v2', profiles: ['pid-work', 'pid-work'] }))
  await api.setServer(plan.target, plan.spec)
  const sent = mutation()
  assert.equal(sent.path, '/v1/servers/sid-linear')
  assert.deepEqual(sent.body, { url: 'https://mcp.linear.app/v2', icon: '🔷', profiles: ['pid-work'] })
})
await check('set-server', 'edit a folder server', async () => {
  const plan = planServer(status, skills, form({ name: 'skills', kind: 'dir', address: '/other', profiles: ['pid-work'] }))
  await api.setServer(plan.target, plan.spec)
  assert.deepEqual(mutation().body, { dir: '/other', icon: 'auto', profiles: ['pid-work'] })
})
await check('set-server', 'edit renames by ID', async () => {
  const plan = planServer(status, skills, form({ name: 'team', kind: 'dir', address: '/skills', profiles: ['pid-work'] }))
  await api.setServer(plan.target, plan.spec)
  const sent = mutation()
  assert.equal(sent.path, '/v1/servers/sid-skills')
  assert.deepEqual(sent.body, { name: 'team', dir: '/skills', icon: 'auto', profiles: ['pid-work'] })
})
await check('existing-name', 'a rename onto another server stops', () =>
  assert.deepEqual(planServer(status, skills, form({ name: 'linear', kind: 'dir', address: '/skills' })), { kind: 'exists', server: linear }))

// A new origin clears the server's sign-ins, so the form must say so first.
await check('origin-warning', 'new host', () =>
  assert.equal(clearsSignIns(linear, { url: 'https://mcp2.linear.app/mcp', profiles: [] }), true))
await check('origin-warning', 'url to folder', () =>
  assert.equal(clearsSignIns(linear, { dir: '/skills', profiles: [] }), true))
await check('origin-warning', 'same origin, new path', () =>
  assert.equal(clearsSignIns(linear, { url: 'https://MCP.linear.app:443/v2', profiles: [] }), false))
await check('origin-warning', 'nothing signed in', () =>
  assert.equal(clearsSignIns({ ...linear, profiles: [member('pid-home', false)] }, { url: 'https://x.example/mcp', profiles: [] }), false))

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
await check('profile', 'copy all reads the profile endpoints', async () => {
  await api.profileEndpoints('pid-work')
  assert.deepEqual([calls[0].method, calls[0].path], ['GET', '/v1/profiles/pid-work'])
})
await check('leave', 'removing a row leaves one profile', async () => {
  await api.leaveProfile('sid-linear', 'pid-work')
  assert.deepEqual([calls[0].method, calls[0].path], ['DELETE', '/v1/servers/sid-linear?profile=pid-work'])
})

// An unavailable server keeps its reason, never only a flag.
await check('status', 'unavailable keeps the reason', () => {
  const reason = 'folder ~/team not found'
  const raw = { servers: [{ id: 's', name: 'team', dir: '~/team', profiles: [{ id: 'p', name: 'work', unavailable: reason, signedIn: true }] }], profiles: [] }
  const [membership] = parseStatus(raw).servers[0].profiles
  assert.equal(membership.unavailable, reason)
  assert.equal(membership.signedIn, false)
})

// A failed sign-in says why, in the toast and on the row.
await check('sign-in-error', 'a failed sign-in keeps its cause and detail', async () => {
  const why = { cause: 'authorization failed', detail: 'GET auth.example.com/.well-known/oauth-authorization-server: HTTP 404' }
  const raw = { servers: [{ id: 's', name: 'team', url: 'https://example.com/mcp', profiles: [{ id: 'p', name: 'work', signInError: why }] }], profiles: [] }
  assert.deepEqual(parseStatus(raw).servers[0].profiles[0].signInError, why)
  const fetch = globalThis.fetch
  globalThis.fetch = async () => new Response(JSON.stringify(why), { status: 502, headers: { 'Content-Type': 'application/json' } })
  try {
    await assert.rejects(api.signIn('p', 's'), (error) => {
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
console.log('PASS: UI API contract (set-server, existing-name, origin-warning, profile, leave, status, sign-in-error)')
