import argparse
from http.server import BaseHTTPRequestHandler, HTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"mini-api ok\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main():
    parser = argparse.ArgumentParser(description="mini-api")
    parser.add_argument("--port", type=int, default=18099)
    args = parser.parse_args()
    with open("app.env", encoding="utf-8") as handle:
        handle.read()
    server = HTTPServer(("127.0.0.1", args.port), Handler)
    print(f"mini-api listening on http://127.0.0.1:{args.port}/", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
