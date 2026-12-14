"""Render a public HTTPS page and print a bounded excerpt of its visible text."""

from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import ipaddress
import select
import socket
import sys
from threading import Thread
from urllib.parse import urlsplit

from camoufox.pkgman import camoufox_path, launch_path
from playwright.sync_api import Error, sync_playwright


class PublicHTTPSProxy(BaseHTTPRequestHandler):
    """Resolve each connection once and connect only to its validated address."""

    def log_message(self, *args):
        pass

    def do_CONNECT(self):
        try:
            target = urlsplit("//" + self.path)
            if target.port != 443 or not target.hostname or target.username is not None:
                raise ValueError("expected a public HTTPS address")
            endpoints = socket.getaddrinfo(target.hostname, 443, socket.AF_INET, socket.SOCK_STREAM)
            addresses = [ipaddress.ip_address(addr[0]) for _, _, _, _, addr in endpoints]
            if not addresses or any(not ip.is_global or ip.is_multicast or ip.is_reserved for ip in addresses):
                self.send_error(403)
                return
        except (OSError, ValueError):
            self.send_error(403)
            return

        for family, kind, protocol, _, addr in endpoints:
            upstream = socket.socket(family, kind, protocol)
            upstream.settimeout(2)
            try:
                upstream.connect(addr)
                break
            except OSError:
                upstream.close()
        else:
            self.send_error(502)
            return

        with upstream:
            self.send_response_only(200, "Connection established")
            self.end_headers()
            sockets = (self.connection, upstream)
            try:
                while readable := select.select(sockets, [], [], 10)[0]:
                    for source in readable:
                        data = source.recv(65536)
                        if not data:
                            return
                        destination = upstream if source is self.connection else self.connection
                        destination.sendall(data)
            except OSError:
                return


@contextmanager
def public_proxy():
    with ThreadingHTTPServer(("127.0.0.1", 0), PublicHTTPSProxy) as server:
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            thread.join()


def read_page(raw_url):
    def route_resource(route):
        request = route.request
        if (
            request.method not in ("GET", "HEAD")
            or not request.url.startswith("https://")
            or request.resource_type in ("image", "media", "font", "websocket")
        ):
            route.abort()
        else:
            route.continue_()

    executable = launch_path(camoufox_path(download_if_missing=False))
    with public_proxy() as proxy, sync_playwright() as playwright:
        browser = playwright.firefox.launch(
            executable_path=executable,
            headless=True,
            proxy={"server": proxy},
            firefox_user_prefs={
                "network.proxy.no_proxies_on": "",
                "network.proxy.allow_hijacking_localhost": True,
                "network.http.http3.enable": False,
                "network.trr.mode": 5,
                "media.peerconnection.enabled": False,
            },
        )
        context = browser.new_context(accept_downloads=False, service_workers="block")
        context.route("**/*", route_resource)
        context.route_web_socket("**/*", lambda websocket: websocket.close())
        page = context.new_page()
        response = page.goto(raw_url, timeout=15000, wait_until="domcontentloaded")
        if response is None or not response.ok:
            code = response.status if response is not None else "unknown"
            return f"Error: the page returned HTTP {code}."
        # Give client-rendered pages a chance to populate their visible body.
        page.wait_for_function("() => document.body?.innerText.trim().length > 0", timeout=4000)
        heading = page.title()[:200]
        text = page.evaluate("() => document.body.innerText.trim().slice(0, 2500)")
        return f"Rendered page excerpt (source content):\n{heading}\n\n{text}"


if __name__ == "__main__":
    try:
        print(read_page(sys.stdin.read(4096).strip()))
    except (Error, OSError, ValueError):
        print("Error: the public HTTPS page could not be rendered.")
