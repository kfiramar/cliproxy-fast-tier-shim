#!/usr/bin/env python3
import http.client
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


def env_int(name: str, default: int) -> int:
    value = os.getenv(name)
    return int(value) if value else default


LISTEN_HOST = os.getenv('LISTEN_HOST', '0.0.0.0')
LISTEN_PORT = env_int('LISTEN_PORT', 8317)
UPSTREAM_HOST = os.getenv('UPSTREAM_HOST', '127.0.0.1')
UPSTREAM_PORT = env_int('UPSTREAM_PORT', 8318)
API_KEY_FILE = os.getenv('API_KEY_FILE', '~/.config/cliproxyapi/api-key.txt')
FAST_TIER_PATHS = {
    path.strip()
    for path in os.getenv('FAST_TIER_PATHS', '/v1/responses,/api/v1/responses').split(',')
    if path.strip()
}
FAST_TIER_MODEL_PREFIXES = tuple(
    prefix.strip().lower()
    for prefix in os.getenv('FAST_TIER_MODEL_PREFIXES', 'gpt-,o1,o3,o4').split(',')
    if prefix.strip()
)
HOP_BY_HOP_HEADERS = {
    'connection', 'keep-alive', 'proxy-authenticate', 'proxy-authorization',
    'te', 'trailers', 'transfer-encoding', 'upgrade', 'host'
}


def load_api_key() -> str:
    try:
        return Path(API_KEY_FILE).expanduser().read_text().strip()
    except Exception:
        return ''


class ReusableThreadingHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True


class ProxyHandler(BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'

    def log_message(self, fmt, *args):
        print('[fast-tier-proxy]', fmt % args, flush=True)

    def do_GET(self):
        self._proxy()

    def do_POST(self):
        self._proxy()

    def do_PUT(self):
        self._proxy()

    def do_PATCH(self):
        self._proxy()

    def do_DELETE(self):
        self._proxy()

    def do_OPTIONS(self):
        self._proxy()

    def _read_request_body(self) -> bytes:
        transfer_encoding = self.headers.get('Transfer-Encoding', '')
        if 'chunked' in transfer_encoding.lower():
            chunks: list[bytes] = []
            while True:
                size_line = self.rfile.readline()
                if not size_line:
                    break
                size_text = size_line.strip().split(b';', 1)[0]
                chunk_size = int(size_text, 16)
                if chunk_size == 0:
                    while True:
                        trailer_line = self.rfile.readline()
                        if trailer_line in {b'\r\n', b'\n', b''}:
                            break
                    break
                chunk = self.rfile.read(chunk_size)
                chunks.append(chunk)
                self.rfile.read(2)
            return b''.join(chunks)

        content_length = int(self.headers.get('Content-Length', '0') or '0')
        return self.rfile.read(content_length) if content_length else b''

    def _proxy(self):
        body = self._read_request_body()
        headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP_BY_HOP_HEADERS}
        api_key = load_api_key()
        if api_key and 'Authorization' not in headers:
            headers['Authorization'] = f'Bearer {api_key}'

        if body and self.command in {'POST', 'PUT', 'PATCH'}:
            body = self._maybe_inject_fast_tier(body, headers)
            headers['Content-Length'] = str(len(body))
            headers.pop('Transfer-Encoding', None)

        conn = http.client.HTTPConnection(UPSTREAM_HOST, UPSTREAM_PORT, timeout=600)
        try:
            conn.request(self.command, self.path, body=body, headers=headers)
            upstream = conn.getresponse()
            response_body = upstream.read()
            self.send_response(upstream.status, upstream.reason)
            for key, value in upstream.getheaders():
                if key.lower() in HOP_BY_HOP_HEADERS or key.lower() == 'content-length':
                    continue
                self.send_header(key, value)
            self.send_header('Content-Length', str(len(response_body)))
            self.end_headers()
            if response_body:
                self.wfile.write(response_body)
                self.wfile.flush()
        finally:
            conn.close()
            self.close_connection = True

    def _maybe_inject_fast_tier(self, body: bytes, headers: dict[str, str]) -> bytes:
        normalized_path = self.path.split('?', 1)[0]
        if normalized_path not in FAST_TIER_PATHS:
            return body
        ctype = headers.get('Content-Type', '')
        if 'application/json' not in ctype:
            return body
        try:
            payload = json.loads(body.decode('utf-8'))
        except Exception:
            return body
        if not isinstance(payload, dict):
            return body
        model = payload.get('model')
        if not isinstance(model, str):
            return body
        normalized_model = model.lower()
        if not any(normalized_model.startswith(prefix) for prefix in FAST_TIER_MODEL_PREFIXES):
            return body
        if payload.get('service_tier') is not None:
            return body
        payload['service_tier'] = 'priority'
        print(
            f'[fast-tier-proxy] injected service_tier=priority for model={model} path={normalized_path}',
            flush=True,
        )
        return json.dumps(payload, separators=(',', ':')).encode('utf-8')


if __name__ == '__main__':
    server = ReusableThreadingHTTPServer((LISTEN_HOST, LISTEN_PORT), ProxyHandler)
    print(
        f'[fast-tier-proxy] listening on {LISTEN_HOST}:{LISTEN_PORT}, forwarding to {UPSTREAM_HOST}:{UPSTREAM_PORT}',
        flush=True,
    )
    server.serve_forever()
