"""Serve the real installation page against an owned disposable Portal store.

Loopback only. Uses synthetic administrator/publisher/session data; no production
database, credentials, runtime or server configuration. Stop with Ctrl-C.
"""
import argparse
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time
from urllib.parse import urlsplit
from fixture_http import fixture_cookie, safe_response_header

PORTAL = Path(__file__).resolve().parents[1]
WEB = PORTAL / "web"
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--market", action="store_true", help="Include an owned synthetic TLS catalogue for market acceptance")
parser.add_argument("--fresh", action="store_true", help="Start with no application control identity or publisher trust")
parser.add_argument("--scenario", choices=("install", "progress", "paused", "recovery", "updateable", "disabled", "settings", "repair", "restore", "restore-paused", "delete-data"), default="install", help="Seed the real lifecycle projection to review")
args = parser.parse_args()
if args.market and args.fresh:
    parser.error("--fresh and --market are mutually exclusive")
if args.scenario != "install" and args.fresh:
    parser.error("lifecycle scenarios cannot combine --fresh")
if args.scenario not in ("install", "updateable") and args.market:
    parser.error("--market is only available for the install and updateable scenarios")

with tempfile.TemporaryDirectory(prefix="portal-install-browser-") as directory:
    target = Path(directory)
    (target / "node_modules").symlink_to(WEB / "node_modules", target_is_directory=True)
    source = target / "host.tsx"
    source.write_text("import " + json.dumps(str(WEB / "src/index.css")) + ";\n" + """import React from 'react';import {createRoot} from 'react-dom/client';
import {BrowserRouter,Routes,Route} from 'react-router';
import {ConfigProvider,App} from 'antd';
import {AuthProvider,useAuth} from """ + json.dumps(str(WEB / "src/auth.tsx")) + ";\nimport {PrefsProvider,usePrefs} from " + json.dumps(str(WEB / "src/prefs.tsx")) + ";\nimport {appsRoutes} from " + json.dumps(str(WEB / "src/pages/manage/appsRoutes.tsx")) + """;
import {portalTheme} from """ + json.dumps(str(WEB / "src/theme/portal.ts")) + """;
function Host(){const prefs=usePrefs();const auth=useAuth();return <ConfigProvider locale={prefs.antd} theme={portalTheme(prefs.dark)}><App><main style={{minHeight:'100vh',padding:24,background:prefs.dark?'#000':'#fff',color:prefs.dark?'#fff':'#000'}}><nav><button onClick={()=>prefs.setLang('en-US')}>English</button><button onClick={()=>prefs.setLang('zh-CN')}>Simplified Chinese</button><button onClick={()=>prefs.setLang('zh-TW')}>Traditional Chinese</button><button onClick={()=>prefs.setMode(prefs.dark?'light':'dark')}>Toggle theme</button></nav>{!auth.loading&&auth.admin&&<BrowserRouter><Routes><Route path='/manage'>{appsRoutes}</Route><Route path='/apps' element={<p>Application hub destination</p>}/><Route path='/apps/v2/:installation' element={<p>Application destination</p>}/></Routes></BrowserRouter>}</main></App></ConfigProvider>}
createRoot(document.getElementById('host')!).render(<PrefsProvider><AuthProvider><Host/></AuthProvider></PrefsProvider>);
""")
    config = target / "vite.config.mjs"
    aliases = {name: str(WEB / "node_modules" / name) for name in ("react", "react-dom", "antd", "react-router")}
    config.write_text("import {defineConfig} from 'vite';import react from '@vitejs/plugin-react';export default defineConfig({plugins:[react()],resolve:{alias:" + json.dumps(aliases) + "},define:{'process.env.NODE_ENV':JSON.stringify('production')},build:{target:'es2022',cssCodeSplit:false,outDir:" + json.dumps(str(target / "built")) + ",lib:{entry:" + json.dumps(str(source)) + ",name:'PortalInstallFixture',formats:['iife'],fileName:()=> 'host.js',cssFileName:'style'}}});")
    subprocess.run([str(WEB / "node_modules/.bin/vite"), "build", "--config", str(config)], cwd=WEB, check=True)
    state_file = target / "state.json"
    log_file = (target / "server.log").open("w+")
    process = None
    server = None
    try:
        env = dict(os.environ, APP_INSTALL_HTTP_STATE=str(state_file), GOWORK="off", GOTOOLCHAIN="local", GOMAXPROCS="2")
        env["APP_INSTALL_HTTP_MARKET"] = "1" if args.market else ""
        env["APP_INSTALL_HTTP_FRESH"] = "1" if args.fresh else ""
        env["APP_INSTALL_HTTP_SCENARIO"] = args.scenario
        # Never inherit a caller's integration-test database for this fixture.
        env.pop("TEST_POSTGRES_DSN", None)
        process = subprocess.Popen(["go", "test", "-count=1", "-timeout=17m", "./internal/app", "-run", "^TestPlatformManagementBrowserFixture$"], cwd=PORTAL, env=env, stdout=log_file, stderr=subprocess.STDOUT, start_new_session=True)
        deadline = time.monotonic() + 240
        while not state_file.exists():
            if process.poll() is not None:
                log_file.seek(0)
                raise RuntimeError(log_file.read())
            if time.monotonic() > deadline:
                raise TimeoutError("owned installation fixture startup deadline exceeded")
            time.sleep(0.1)
        state = json.loads(state_file.read_text())
        backend = urlsplit(state["url"])

        class Handler(BaseHTTPRequestHandler):
            def relay(self):
                if not self.path.startswith("/api/"):
                    return False
                length = int(self.headers.get("Content-Length", "0"))
                if length > 32768:
                    self.send_error(413)
                    return True
                body = self.rfile.read(length) if length else None
                headers = {key: self.headers[key] for key in ("Cookie", "Origin", "Content-Type", "Host", "Sec-Fetch-Site") if key in self.headers}
                connection = http.client.HTTPConnection(backend.hostname, backend.port, timeout=20)
                try:
                    connection.request(self.command, self.path, body=body, headers=headers)
                    response = connection.getresponse()
                    data = response.read()
                    self.send_response(response.status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Cache-Control", "no-store")
                    self.end_headers()
                    self.wfile.write(data)
                finally:
                    connection.close()
                return True

            def do_POST(self):
                if not self.relay():
                    self.send_error(404)

            # The SPA writes with every verb (account preferences are a PATCH), and an unrelayed
            # one answers 501, which the acceptance run counts as a page error.
            do_PATCH = do_POST
            do_PUT = do_POST
            do_DELETE = do_POST

            def do_GET(self):
                if self.relay():
                    return
                path = urlsplit(self.path).path
                set_cookie = None
                if path in ("/", "/manage/apps", "/apps") or path.startswith(("/manage/apps/", "/apps/")):
                    cookie = fixture_cookie(state["cookieName"], state["cookie"])
                    set_cookie = cookie
                    cookie_script = f"<script>document.cookie={json.dumps(cookie)}</script>"
                    data = ('<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Installation development fixture</title><link rel="icon" href="data:,"><link rel="stylesheet" href="/style.css"></head><body><div id="host"></div>' + cookie_script + '<script src="/host.js"></script></body></html>').encode()
                    mime = "text/html; charset=utf-8"
                elif path in ("/host.js", "/style.css"):
                    data = (target / "built" / path[1:]).read_bytes()
                    mime = "text/javascript" if path.endswith(".js") else "text/css"
                else:
                    self.send_error(404)
                    return
                self.send_response(200)
                self.send_header("Content-Type", mime)
                self.send_header("Cache-Control", "no-store")
                if set_cookie is not None and safe_response_header("Set-Cookie", set_cookie):
                    self.send_header("Set-Cookie", set_cookie)
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *args):
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        probe_path = "/manage/apps"
        if args.scenario in ("progress", "paused", "recovery") and state.get("operation"):
            probe_path += "?operation=" + state["operation"]
        elif args.scenario in ("settings", "repair", "restore", "restore-paused", "delete-data") and state.get("installation"):
            probe_path += "/installations/" + state["installation"]
        print(f"PROBE_URL=http://127.0.0.1:{server.server_port}{probe_path}", flush=True)
        if args.market:
            print("FIXTURE_CATALOGUE_URL=https://127.0.0.1/index.json", flush=True)
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        if server:
            server.server_close()
        if process:
            Path(str(state_file) + ".stop").touch()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGTERM)
                process.wait(timeout=10)
            if process.returncode != 0:
                log_file.seek(0)
                print(log_file.read())
        log_file.close()
