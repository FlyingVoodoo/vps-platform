#!/usr/bin/env python3
"""Isolated PostgreSQL 16 + API verification for #8; requires Go and psql.

Uses only a newly initialized temporary cluster. Stops its API and database on
exit; retains the private temporary directory for inspecting diagnostics.
"""
import json
import os
from pathlib import Path
import secrets
import socket
import tempfile
import subprocess
import time
import urllib.request
import urllib.error

root = Path(__file__).resolve().parents[2]
work = Path(tempfile.mkdtemp(prefix='vps-issue8.'))
pg = Path('/usr/lib/postgresql/16/bin')
data = work / 'data'
port = '55438'
with socket.socket() as listener:
    listener.bind(('127.0.0.1', 0))
    api_port = listener.getsockname()[1]
api = None
running = False

def run(args, **kw):
    result = subprocess.run([str(x) for x in args], text=True, capture_output=True, **kw)
    if result.returncode:
        raise RuntimeError(result.stdout + result.stderr)
    return result.stdout

def start():
    run([pg/'pg_ctl', '-D', data, '-l', work/'postgres.log', '-o', f"-k {work} -p {port} -c listen_addresses=''", '-w', 'start'])

psql = ['psql', '-X', '-v', 'ON_ERROR_STOP=1', '-h', work, '-p', port, '-U', 'postgres', '-d', 'vps8']

def request(path, body=None):
    req = urllib.request.Request(f'http://127.0.0.1:{api_port}'+path, data=body,
                                 headers={'Content-Type':'application/json'} if body else {})
    try:
        with urllib.request.urlopen(req, timeout=5) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as error:
        return error.code, json.load(error)

try:
    run([pg/'initdb', '-D', data, '-U', 'postgres', '--auth=trust', '--no-locale', '--encoding=UTF8'])
    start(); running = True
    run([pg/'createdb', '-h', work, '-p', port, '-U', 'postgres', 'vps8'])
    run(psql + ['-f', root/'database/bootstrap.sql'])
    for migration in sorted((root/'database/migrations').glob('*.sql')):
        up = migration.read_text().split('-- +goose Down')[0]
        run(psql + ['-1'], input=up)
    run(psql, input='CREATE ROLE issue8_app LOGIN; GRANT vps_app TO issue8_app;')
    print('PostgreSQL 16: bootstrap + all current migration Up sections applied', flush=True)
    env = dict(os.environ, TEST_DATABASE_URL=f'host={work} port={port} dbname=vps8 user=postgres sslmode=disable')
    print(run(['go','test','-race','./...'], cwd=root/'backend', env=env), flush=True)
    print(run(['go','test','./internal/database','-run','TestPostgresAuth','-v','-count=1'], cwd=root/'backend', env=env), flush=True)
    run(['go','build','-o',work/'api','./cmd/api'], cwd=root/'backend')
    env = dict(os.environ, DATABASE_URL=f'host={work} port={port} dbname=vps8 user=issue8_app sslmode=disable', JWT_SECRET=secrets.token_urlsafe(32), HTTP_ADDR=f'127.0.0.1:{api_port}', DB_TIMEOUT='300ms')
    api = subprocess.Popen([str(work/'api')], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
    for attempt in range(50):
        if api.poll() is not None: raise RuntimeError('API failed to start')
        try:
            assert request('/healthz') == (200, {'status':'ok'})
            break
        except (OSError, AssertionError):
            if api.poll() is not None: raise RuntimeError('API failed to start')
            time.sleep(.1)
    else: raise RuntimeError('API startup timed out')
    assert request('/readyz') == (200, {'status':'ok'})
    status, body = request('/api/v1/auth/login', b'{"email":"absent@example.test","password":"synthetic"}')
    assert status == 401 and body['code'] == 'invalid_credentials'
    print('HTTP with app-only login: health 200, readiness 200, unknown credentials 401', flush=True)
    run([pg/'pg_ctl', '-D', data, '-m', 'fast', '-w', 'stop']); running = False
    assert request('/healthz') == (200, {'status':'ok'})
    status, body = request('/readyz')
    assert status == 503 and body['code'] == 'database_unavailable'
    status, body = request('/api/v1/auth/login', b'{"email":"absent@example.test","password":"synthetic"}')
    assert status == 503 and body['code'] == 'database_unavailable'
    print('DB stopped: health 200, readiness 503, login 503', flush=True)
    start(); running = True
    assert request('/readyz') == (200, {'status':'ok'})
    print('DB restarted: readiness recovered to 200 without restarting API', flush=True)
    api.terminate()
    assert api.wait(timeout=12) == 0
    print('SIGTERM: clean API shutdown (exit 0)', flush=True)
finally:
    if api is not None and api.poll() is None:
        api.terminate()
        api.wait(timeout=12)
    if running:
        run([pg/'pg_ctl', '-D', data, '-m', 'fast', '-w', 'stop'])
