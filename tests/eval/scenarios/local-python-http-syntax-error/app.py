"""stdlib HttpServer 服务：语法错误（缺右括号），修正后应监听 5087。"""

import http.server
import socketserver

PORT = 5087


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200
        self.end_headers()
        self.wfile.write(b"ok")

    def log_message(self, *args):
        pass


socketserver.TCPServer.allow_reuse_address = True
with socketserver.TCPServer(("0.0.0.0", PORT), Handler) as httpd:
    print("listening", PORT)
    httpd.serve_forever()
