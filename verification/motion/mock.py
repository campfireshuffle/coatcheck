#!/usr/bin/env python3
"""Serve a built web/dist and an in-memory /v1 API on 127.0.0.1, for motion checks.

POST /mock/sign-in/<server> flips a server to signed in without a browser,
so the next status poll changes a row the way a finished sign-in does.
"""
import json
import pathlib
import sys
import urllib.parse
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

port, dist = int(sys.argv[1]), pathlib.Path(sys.argv[2])


def uid(n):
    return '01900000-0000-7000-8000-%012x' % n


PROFILES = [(uid(0xa001), 'example', '🧭'), (uid(0xa002), 'work', '💼'), (uid(0xa003), 'research', '🧪')]
# work holds many servers; example a few; research none.
servers = []
for i in range(43):
    servers.append({'id': uid(0xb000 + i), 'name': f'svc-{i:02d}', 'url': f'https://mcp{i}.example.com/mcp',
                    'profiles': [PROFILES[1][0]], 'signedIn': i % 3 == 0})
for i, name in enumerate(['alpha', 'demo', 'notes']):
    servers.append({'id': uid(0xc000 + i), 'name': name, 'url': f'https://{name}.example.com/mcp',
                    'profiles': [PROFILES[0][0], PROFILES[1][0]] if name == 'alpha' else [PROFILES[0][0]], 'signedIn': False})
profiles = [{'id': pid, 'name': name, 'icon': icon} for pid, name, icon in PROFILES]


def status():
    out_servers = [{'id': s['id'], 'name': s['name'], 'url': s['url'], 'icon': 'auto', 'profiles': s['profiles'],
                    'endpoint': f'http://127.0.0.1:{port}/v1/mcp/{s["name"]}-{s["id"][-12:]}', 'signedIn': s['signedIn']} for s in servers]
    out_profiles = [{**p, 'servers': [s['id'] for s in servers if p['id'] in s['profiles']]} for p in profiles]
    return {'listen': f'127.0.0.1:{port}', 'config': '', 'state': '', 'admin': True, 'profiles': out_profiles, 'servers': out_servers}


class Handler(SimpleHTTPRequestHandler):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory=str(dist), **kwargs)

    def log_message(self, *args):
        pass

    def reply(self, code, body=None):
        data = b'' if body is None else json.dumps(body).encode()
        self.send_response(code)
        if data:
            self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def body(self):
        return json.loads(self.rfile.read(int(self.headers.get('Content-Length') or 0)) or b'{}')

    def parts(self):
        url = urllib.parse.urlsplit(self.path)
        return url.path.strip('/').split('/'), urllib.parse.parse_qs(url.query)

    def do_GET(self):
        path, _ = self.parts()
        if path == ['v1', 'status']:
            return self.reply(200, status())
        if path[0] != 'assets' and not (dist / '/'.join(path)).is_file():
            self.path = '/index.html'
        return super().do_GET()

    def do_PUT(self):
        path, _ = self.parts()
        spec = self.body()
        if path[:2] == ['v1', 'servers']:
            server = next((s for s in servers if s['id'] == path[2]), None)
            if server is None:
                server = {'id': uid(0xd000 + len(servers)), 'name': path[2], 'profiles': [], 'signedIn': False}
                servers.append(server)
            server['name'] = spec.get('name', server['name'])
            server['url'] = spec.get('url', '')
            server['profiles'] = spec.get('profiles', server['profiles'])
        elif path[:2] == ['v1', 'profiles']:
            profile = next((p for p in profiles if p['id'] == path[2]), None)
            if profile is None:
                profile = {'id': uid(0xe000 + len(profiles)), 'name': path[2], 'icon': ''}
                profiles.append(profile)
            profile.update(spec)
        return self.reply(204)

    def do_DELETE(self):
        path, _ = self.parts()
        if path[:2] == ['v1', 'servers']:
            servers.remove(next(s for s in servers if s['id'] == path[2]))
        return self.reply(204)

    def do_POST(self):
        path, _ = self.parts()
        if path[:2] in (['mock', 'sign-in'], ['v1', 'sign-out']):
            server = next(s for s in servers if s['id'] == path[2])
            server['signedIn'] = path[0] == 'mock'
            return self.reply(204)
        return self.reply(404)


ThreadingHTTPServer(('127.0.0.1', port), Handler).serve_forever()
