#!/usr/bin/env python3
"""Serve a built web/dist and an in-memory admin MCP on 127.0.0.1, for motion checks.

POST /mock/sign-in/<server> flips a server to signed in without a browser,
so the next status poll changes a row the way a finished sign-in does.
"""
import json
import pathlib
import socketserver
import sys
import urllib.parse
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

port, dist = int(sys.argv[1]), pathlib.Path(sys.argv[2])


def uid(n):
    return '01900000-0000-7000-8000-%012x' % n


PROFILES = [(uid(0xa001), 'example', '🧭'), (uid(0xa002), 'work', '💼'), (uid(0xa003), 'research', '🧪')]
# work holds many servers; example a few; research none; one server is in no profile.
servers = []
for i in range(43):
    servers.append({'id': uid(0xb000 + i), 'name': f'svc-{i:02d}', 'url': f'https://mcp{i}.example.com/mcp',
                    'profiles': [PROFILES[1][0]], 'signedIn': i % 3 == 0})
for i, name in enumerate(['alpha', 'demo', 'notes']):
    servers.append({'id': uid(0xc000 + i), 'name': name, 'url': f'https://{name}.example.com/mcp',
                    'profiles': [PROFILES[0][0], PROFILES[1][0]] if name == 'alpha' else [PROFILES[0][0]], 'signedIn': False})
servers.append({'id': uid(0xc003), 'name': 'loose', 'url': 'https://loose.example.com/mcp', 'profiles': [], 'signedIn': False})
profiles = [{'id': pid, 'name': name, 'icon': icon} for pid, name, icon in PROFILES]


def state(server):
    '''What the server's row shows, derived as the daemon does (ServerStatus.state in internal/server/server.go).'''
    for key, value in (('available', 'available'), ('unavailable', 'unavailable'), ('signedIn', 'signedIn'), ('checking', 'checking')):
        if server.get(key):
            return value
    return 'signedOut'


def status():
    out_servers = [{'id': s['id'], 'name': s['name'], 'url': s['url'], 'icon': 'auto', 'profiles': s['profiles'],
                    'endpoint': f'http://127.0.0.1:{port}/v1/mcp/{s["name"]}-{s["id"][-12:]}', 'signedIn': s['signedIn']} for s in servers]
    for out in out_servers:
        out['state'] = state(out)
    out_profiles = [{**p, 'servers': [s['id'] for s in servers if p['id'] in s['profiles']]} for p in profiles]
    return {'listen': f'127.0.0.1:{port}', 'config': '', 'state': '', 'profiles': out_profiles, 'servers': out_servers}


def find(items, ref):
    return next((i for i in items if ref in (i['id'], i['name'])), None)


def tool(name, args):
    '''Runs one admin tool on the lists above and returns its structured result.'''
    if name == 'status':
        return status()
    if name == 'set_server':
        server = find(servers, args.get('server', ''))
        if server is None:
            server = {'id': uid(0xd000 + len(servers)), 'name': args['name'], 'url': '', 'profiles': [], 'signedIn': False}
            servers.append(server)
        for key in ('name', 'url', 'profiles'):
            server[key] = args.get(key, server[key])
        return {'id': server['id'], 'name': server['name']}
    if name == 'remove_server':
        servers.remove(find(servers, args['server']))
    elif name == 'set_profile':
        profile = find(profiles, args.get('profile', ''))
        if profile is None:
            profile = {'id': uid(0xe000 + len(profiles)), 'name': args['name'], 'icon': ''}
            profiles.append(profile)
        profile.update({k: v for k, v in args.items() if k != 'profile'})
        return {k: profile[k] for k in ('id', 'name', 'icon')}
    elif name == 'sign_out':
        find(servers, args['server'])['signedIn'] = False
    return {'result': 'ok'}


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
        if path[0] != 'assets' and not (dist / '/'.join(path)).is_file():
            self.path = '/index.html'
        return super().do_GET()

    def do_POST(self):
        path, _ = self.parts()
        if path[:2] == ['mock', 'sign-in']:
            find(servers, path[2])['signedIn'] = True
            return self.reply(204)
        if path != ['v1', 'admin', 'mcp']:
            return self.reply(404)
        message = self.body()
        if 'id' not in message:
            return self.reply(202)
        if message['method'] == 'initialize':
            result = {'protocolVersion': message['params']['protocolVersion'], 'capabilities': {'tools': {}},
                      'serverInfo': {'name': 'coatcheck', 'version': '1'}}
        else:
            result = {'content': [], 'structuredContent': tool(message['params']['name'], message['params'].get('arguments', {}))}
        return self.reply(200, {'jsonrpc': '2.0', 'id': message['id'], 'result': result})


class Server(ThreadingHTTPServer):
    # HTTPServer looks up the host's full name, which can take half a minute where reverse DNS is slow.
    def server_bind(self):
        socketserver.TCPServer.server_bind(self)
        self.server_name, self.server_port = self.server_address[:2]


Server(('127.0.0.1', port), Handler).serve_forever()
