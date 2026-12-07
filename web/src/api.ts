export type Server = {
  name: string
  url: string
  endpoint: string
  signedIn: boolean
}

export type Profile = { name: string; servers: Server[] }

export type Status = { listen: string; profiles: Profile[] }

export type Event = {
  time: string
  profile: string
  server: string
  http: string
  method?: string
  tool?: string
  status: number
  durationMs: number
  error?: string
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: { 'X-Coatcheck': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  })
  if (!res.ok) throw new Error((await res.text()).trim() || res.statusText)
  return res.status === 204 ? (undefined as T) : res.json()
}

export const api = {
  status: () => request<Status>('GET', '/api/status'),
  activity: () => request<Event[]>('GET', '/api/activity'),
  addServer: (profile: string, name: string, url: string) =>
    request<void>('POST', '/api/servers', { profile, name, url }),
  removeServer: (profile: string, name: string) =>
    request<void>('DELETE', `/api/servers/${profile}/${name}`),
  login: (profile: string, name: string) =>
    request<{ result: string }>('POST', `/api/login/${profile}/${name}`),
  logout: (profile: string, name: string) =>
    request<void>('POST', `/api/logout/${profile}/${name}`),
}
