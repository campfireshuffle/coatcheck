// The admin MCP in the page, before the app loads. The status tool answers with the
// fixture served at /fixture/status, and export with its servers' endpoints; every other tool call is recorded in
// window.__mcp.sent as "tool {arguments}" and succeeds, or fails with window.__mcp.fail: a message,
// {text, field} for a refusal that names the input at fault, or {text, cause, detail} for a sign-in that failed.
// window.__mcp.answer, when set, is added to every answer that succeeds. set_server and set_profile answer with the name,
// and refuse a new item without one, a new server without a url, dir or command, and a taken name, in the daemon's words.
// A listen saved with set_settings shows in the status as waiting for a restart.
// window.__mcp.statusDelay() holds status answers for that many milliseconds, and window.__mcp.toolDelay(name)
// other tool answers; a promise in window.__mcp.gates[name] holds that tool's answers (status's too) until it settles; window.__mcp.edit(status)
// returns the status to answer, as if it changed elsewhere.
// Each server's state is derived from its other fields as the daemon does (ServerStatus.state in internal/server/status.go).
;(() => {
  const stateOf = (s) =>
    s.available ? 'available' : s.unavailable ? 'unavailable' : s.signInState === 'key set' ? 'available' : s.signedIn ? 'signedIn' : s.checking ? 'checking' : 'signedOut'
  const fetch = window.fetch.bind(window)
  window.__mcp = { sent: [], fail: null, statusDelay: () => 0, toolDelay: () => 0, gates: {}, edit: (status) => status }
  const reply = (id, result) =>
    new Response(JSON.stringify({ jsonrpc: '2.0', id, result }), { status: 200, headers: { 'Content-Type': 'application/json' } })
  window.fetch = async (input, init = {}) => {
    if (!String(input instanceof Request ? input.url : input).endsWith('/v1/admin/mcp')) return fetch(input, init)
    const message = JSON.parse(init.body ?? 'null')
    if (!message || !('id' in message)) return new Response(null, { status: 202 })
    if (message.method === 'initialize')
      return reply(message.id, { protocolVersion: message.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'coatcheck', version: '1' } })
    const { name, arguments: args } = message.params
    if (name === 'status') {
      const delay = window.__mcp.statusDelay()
      if (delay) await new Promise((resolve) => setTimeout(resolve, delay))
      await window.__mcp.gates.status
      const status = await (await fetch('/fixture/status')).json()
      if (window.__mcp.listen && window.__mcp.listen !== status.listen) status.restart = window.__mcp.listen
      const answer = window.__mcp.edit(status)
      return reply(message.id, { content: [], structuredContent: { ...answer, servers: answer.servers.map((s) => ({ ...s, state: stateOf(s) })) } })
    }
    if (name === 'export') {
      const { servers } = await (await fetch('/fixture/status')).json()
      const mcpServers = Object.fromEntries(servers.map((s) => [s.name, { type: 'http', url: s.endpoint }]))
      return reply(message.id, { content: [], structuredContent: { mcpServers } })
    }
    window.__mcp.sent.push(`${name} ${JSON.stringify(args)}`)
    const delay = window.__mcp.toolDelay(name)
    if (delay) await new Promise((resolve) => setTimeout(resolve, delay))
    await window.__mcp.gates[name]
    const fail = window.__mcp.fail
    if (fail) {
      const { text, field, cause, detail } = typeof fail === 'string' ? { text: fail } : fail
      const structured = field ? { field } : cause ? { cause, detail } : null
      return reply(message.id, { isError: true, content: [{ type: 'text', text }], ...(structured ? { structuredContent: structured } : {}) })
    }
    if (name === 'set_settings') window.__mcp.listen = args.listen
    let answer = { result: 'ok' }
    if (name === 'set_server' || name === 'set_profile') {
      const status = await (await fetch('/fixture/status')).json()
      const [items, noun, ref] = name === 'set_server' ? [status.servers, 'server', args.server] : [status.profiles, 'profile', args.profile]
      const refuse = (text, field) => reply(message.id, { isError: true, content: [{ type: 'text', text }], ...(field && { structuredContent: { field } }) })
      const missing = noun === 'server' ? 'a new server needs a name and a url, dir or command' : 'a new profile needs a name'
      if (!ref && !args.name) return refuse(missing, 'name')
      if (!ref && noun === 'server' && !args.url && !args.dir && !args.command) return refuse(missing)
      if (items.some((item) => item.name === args.name && item.id !== ref)) return refuse(`${noun} names: ${args.name} is already used`, 'name')
      answer = { name: args.name ?? items.find((item) => item.id === ref)?.name, changed: true }
    }
    return reply(message.id, { content: [], structuredContent: { ...answer, ...window.__mcp.answer } })
  }
})()
