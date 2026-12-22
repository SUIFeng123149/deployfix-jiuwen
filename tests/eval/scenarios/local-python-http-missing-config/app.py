"""stdlib HttpServer 服务：依赖 config.json（缺失则启动即退出）。"""

import http.server
import json
import socketserver

PORT = 5088

with open("config.json", "r", encoding="utf-8") as fh:
    CONFIG = json.load(fh)


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("ok:" + CONFIG["name"]).encode()
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


socketserver.TCPServer.allow_reuse_address = True
with socketserver.TCPServer(("0.0.0.0", PORT), Handler) as httpd:
    print("listening", PORT)
    httpd.serve_forever()
