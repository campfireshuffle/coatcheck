// Client for the CoatCheck /v1 API.
// No path aliases here: verification/ui/check-api.mjs imports this file directly.

/** A server's membership in one profile. */
export type Membership = {
  id: string
  name: string
  endpoint: string
  signedIn: boolean
  /** Usable without sign-in (a skills folder). */
  available: boolean
  /** Why the server cannot be used now, such as a missing skills folder; empty when it can. */
  unavailable: string
  /** Why the last sign-in failed, until the next one. */
  signInError: SignInError | null
  clients: string[]
}

/** Why a sign-in failed, in the daemon's words: one plain line and an optional detail. */
export type SignInError = { cause: string; detail: string }

export type Server = { id: string; name: string; url: string; dir: string; icon: string; profiles: Membership[] }

export type Profile = {
  id: string
  name: string
  icon: string
  servers: { id: string; name: string; endpoint: string }[]
}

/** The profile that is never deleted. It holds the servers in no other profile, and reads as none. */
export const isFallback = (p: { name: string }) => p.name === 'default'

export type Status = { listen: string; config: string; profiles: Profile[]; servers: Server[] }

/** HTTP errors retain the daemon's validation message for field-level feedback. */
export class ApiError extends Error {
  readonly kind: 'offline' | 'http' | 'shape'
  readonly status: number
  constructor(kind: 'offline' | 'http' | 'shape', status = 0, message: string = kind) {
    super(message)
    this.kind = kind
    this.status = status
  }
}

async function request(method: string, path: string, body?: unknown, keepalive = false) {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      keepalive,
      headers: { 'X-Coatcheck': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) },
      body: body ? JSON.stringify(body) : undefined,
    })
  } catch {
    throw new ApiError('offline')
  }
  if (!res.ok) throw new ApiError('http', res.status, (await res.text()).trim())
  if (res.status === 204) return undefined
  try {
    return (await res.json()) as unknown
  } catch {
    throw new ApiError('shape')
  }
}

/** A sign-in the daemon tried and could not finish. */
export class SignInFailed extends ApiError {
  readonly why: SignInError
  constructor(why: SignInError) {
    super('http', 502, why.cause)
    this.why = why
  }
}

const parseJSON = (s: string): unknown => {
  try {
    return JSON.parse(s)
  } catch {
    return undefined
  }
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null
const text = (v: unknown) => (typeof v === 'string' ? v : '')
const strings = (v: unknown) =>
  Array.isArray(v) ? v.filter((s): s is string => typeof s === 'string' && s !== '') : []
const objects = (v: unknown) => (Array.isArray(v) ? v.filter(isObject) : [])
const signInError = (v: unknown): SignInError | null =>
  isObject(v) && text(v.cause) ? { cause: text(v.cause), detail: text(v.detail) } : null

/** Accepts any payload: a missing list is an error, never an empty one. */
export function parseStatus(raw: unknown): Status {
  if (!isObject(raw) || !Array.isArray(raw.servers) || !Array.isArray(raw.profiles)) throw new ApiError('shape')
  const servers = objects(raw.servers).flatMap((s): Server[] => {
    const id = text(s.id)
    const name = text(s.name)
    if (!id || !name) return []
    const profiles = objects(s.profiles).flatMap((p): Membership[] => {
      if (!text(p.id) || !text(p.name)) return []
      const unavailable = text(p.unavailable)
      return [
        {
          id: text(p.id),
          name: text(p.name),
          endpoint: text(p.endpoint),
          signedIn: p.signedIn === true && !unavailable,
          available: p.available === true,
          unavailable,
          signInError: signInError(p.signInError),
          clients: strings(p.clients),
        },
      ]
    })
    return [{ id, name, url: text(s.url), dir: text(s.dir), icon: text(s.icon), profiles }]
  })
  const profiles = objects(raw.profiles).flatMap((p): Profile[] =>
    text(p.id) && text(p.name)
      ? [
          {
            id: text(p.id),
            name: text(p.name),
            icon: text(p.icon),
            servers: objects(p.servers)
              .map((s) => ({ id: text(s.id), name: text(s.name), endpoint: text(s.endpoint) }))
              .filter((s) => s.id && s.endpoint),
          },
        ]
      : [],
  )
  return { listen: text(raw.listen), config: text(raw.config), profiles, servers }
}

export type ServerSpec = { name?: string; url?: string; dir?: string; icon?: string; profiles: string[] }
export type ProfileSpec = { name?: string; icon: string }

const seg = encodeURIComponent

// Targets are IDs, so a rename elsewhere never redirects a request.
export const api = {
  status: async () => parseStatus(await request('GET', '/v1/status')),
  /** The profile's endpoints exactly as the daemon serves them. */
  profileEndpoints: async (profile: string) => {
    const raw = await request('GET', `/v1/profiles/${seg(profile)}`)
    if (!isObject(raw) || !Array.isArray(raw.servers)) throw new ApiError('shape')
    return JSON.stringify(raw, null, 2)
  },
  /** Creates or replaces a server: exactly one of url / dir, its icon, and its profile IDs. */
  setServer: (server: string, spec: ServerSpec) => request('PUT', `/v1/servers/${seg(server)}`, spec),
  /** Takes the server out of one profile; out of its last, it is removed. */
  leaveProfile: (server: string, profile: string, keepalive = false) =>
    request('DELETE', `/v1/servers/${seg(server)}?profile=${seg(profile)}`, undefined, keepalive),
  /** Creates or replaces a profile; `name` renames it. */
  setProfile: (profile: string, spec: ProfileSpec) => request('PUT', `/v1/profiles/${seg(profile)}`, spec),
  removeProfile: (profile: string, keepalive = false) =>
    request('DELETE', `/v1/profiles/${seg(profile)}`, undefined, keepalive),
  signIn: async (profile: string, server: string) => {
    try {
      const r = await request('POST', `/v1/sign-in/${seg(profile)}/${seg(server)}`)
      return isObject(r) ? text(r.result) : ''
    } catch (e) {
      const why = e instanceof ApiError && e.status === 502 ? signInError(parseJSON(e.message)) : null
      throw why ? new SignInFailed(why) : e
    }
  },
  signOut: (profile: string, server: string, keepalive = false) =>
    request('POST', `/v1/sign-out/${seg(profile)}/${seg(server)}`, undefined, keepalive),
}

/** Lowercase letters, digits and dashes, and not something that reads as an ID. */
export const validName = (name: string) =>
  /^[a-z0-9][a-z0-9-]*$/.test(name) && !/^[0-9a-f]{12}$/.test(name)

/** scheme://host:port; sign-ins belong to it, so changing it clears them. */
export function origin(url: string) {
  try {
    return new URL(url).origin
  } catch {
    return url
  }
}

/** Whether saving this spec over the server clears sign-ins it holds. */
export const clearsSignIns = (server: Server, spec: ServerSpec) =>
  !server.dir && server.profiles.some((p) => p.signedIn) && origin(server.url) !== origin(spec.url ?? '')

export type Plan =
  | { kind: 'save'; target: string; spec: ServerSpec }
  | { kind: 'exists'; server: Server }
  | { kind: 'invalid'; field: 'name' | 'address' | 'profiles'; message: string }

/**
 * What saving the server form does. Adding or renaming never touches another server:
 * a taken name returns that server so the user can edit it instead.
 */
export function planServer(
  status: Status,
  editing: Server | undefined,
  form: { name: string; kind: 'url' | 'dir'; address: string; profiles: string[] },
): Plan {
  const renamed = editing !== undefined && form.name !== editing.name
  if (!editing || renamed) {
    if (!validName(form.name))
      return { kind: 'invalid', field: 'name', message: 'Use lowercase letters, digits and dashes.' }
    const taken = status.servers.find((s) => s.name === form.name && s.id !== editing?.id)
    if (taken) return { kind: 'exists', server: taken }
  }
  if (form.kind === 'url') {
    let ok = false
    try {
      ok = ['https:', 'http:'].includes(new URL(form.address).protocol)
    } catch {}
    if (!ok) return { kind: 'invalid', field: 'address', message: 'Enter a URL starting with https://.' }
  } else if (!form.address) return { kind: 'invalid', field: 'address', message: 'Enter a folder path.' }
  if (form.profiles.length === 0) return { kind: 'invalid', field: 'profiles', message: 'Pick a profile.' }
  const source = form.kind === 'url' ? { url: form.address } : { dir: form.address }
  return {
    kind: 'save',
    target: editing?.id ?? form.name,
    spec: { ...(renamed ? { name: form.name } : {}), ...source, ...(editing ? { icon: editing.icon } : {}), profiles: [...new Set(form.profiles)] },
  }
}

/** One sentence for any failure; never the daemon's raw text. */
export function describe(e: unknown, action: string) {
  if (e instanceof ApiError && e.kind === 'offline')
    return `Couldn't ${action}: CoatCheck isn't running. Start it with \`coatcheck serve\`.`
  if (e instanceof ApiError && e.status === 404) return `Couldn't ${action}: it no longer exists.`
  if (e instanceof SignInFailed) return `Couldn't ${action}: ${e.why.cause}.`
  return `Couldn't ${action}.`
}
