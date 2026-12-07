export type Account = {
  name: string
  endpoint: string
  signedIn: boolean
  unavailable?: string
}

export type Server = { name: string; url: string; accounts: Account[] }

export type Status = { listen: string; servers: Server[] }

export type Event = {
  time: string
  account: string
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
  addServer: (account: string, name: string, url: string) =>
    request<void>('POST', '/api/servers', { account, name, url }),
  removeServer: (server: string, account: string) =>
    request<void>('DELETE', `/api/servers/${server}/${account}`),
  login: (server: string, account: string) =>
    request<{ result: string }>('POST', `/api/login/${server}/${account}`),
  logout: (server: string, account: string) =>
    request<void>('POST', `/api/logout/${server}/${account}`),
}
