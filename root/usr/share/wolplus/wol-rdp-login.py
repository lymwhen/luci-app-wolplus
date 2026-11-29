#!/usr/bin/env python3
"""wol-rdp-login: headless RDP login (NLA) to create/revive a user session.

WolAgent runs in Session 0 and a cold-booted PC has no user session, so
scheduled GUI tasks have nowhere to attach. One headless RDP login (then an
immediate clean disconnect) leaves the user session alive and disconnected -
exactly what the scheduled-task launcher needs.

Used by /cgi-bin/rapi/v1/session/create:
    wol-rdp-login.py --host IP --user USER (--pass PASS | --pass-file PATH)
                     [--wait SECONDS] [--port 3389]
Legacy/manual usage without --host falls back to /etc/wol-rdp.conf
    (HOST= PORT= USER= PASS= DOMAIN= WAIT=)

Exit: 0 session ensured, 1 port wait timeout, 2 connect/auth failure
"""
import argparse
import os
import socket
import sys
import time

CONF = "/etc/wol-rdp.conf"


def load_conf():
    cfg = {}
    if os.path.exists(CONF):
        for line in open(CONF):
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            cfg[k.strip().lower()] = v.strip()
    return cfg


def wait_port(host, port, seconds):
    end = time.time() + seconds
    while time.time() < end:
        try:
            s = socket.create_connection((host, port), timeout=3)
            s.close()
            return True
        except OSError:
            time.sleep(2)
    return False


def do_login(host, port, user, password, domain):
    from twisted.internet import reactor
    from rdpy3.protocol.rdp import rdp
    import rdpy3.core.log as log
    log._LOG_LEVEL = log.Level.WARNING

    state = {"result": 2}

    class LoginObserver(rdp.RDPClientObserver):
        def onReady(self):
            pass

        def onUpdate(self, destLeft, destTop, destRight, destBottom,
                     width, height, bitsPerPixel, isCompress, data):
            pass

        def onSessionReady(self):
            state["result"] = 0
            print("[wol-rdp-login] SESSION READY on %s" % host)
            reactor.callLater(1.5, self._controller.close)

        def onClose(self):
            if reactor.running:
                try:
                    reactor.stop()
                except Exception:
                    pass

    class LoginFactory(rdp.ClientFactory):
        def __init__(self):
            self._security = rdp.SecurityLevel.RDP_LEVEL_NLA

        def buildObserver(self, controller, addr):
            controller.setScreen(1280, 720)
            controller.setUsername(user)
            controller.setPassword(password)
            controller.setDomain(domain)
            controller.setHostname("wol-rdp-login")
            controller.setSecurityLevel(self._security)
            return LoginObserver(controller)

        def _stop(self, connector, reason):
            print("[wol-rdp-login] closed: %s" % reason.getErrorMessage())
            if reactor.running:
                try:
                    reactor.stop()
                except Exception:
                    pass

        clientConnectionLost = _stop
        clientConnectionFailed = _stop

    reactor.connectTCP(host, int(port), LoginFactory())
    reactor.callLater(40, lambda: reactor.running and reactor.stop())
    reactor.run()
    return state["result"]


def main():
    ap = argparse.ArgumentParser(add_help=True)
    ap.add_argument("--host", default="")
    ap.add_argument("--port", default="")
    ap.add_argument("--user", default="")
    ap.add_argument("--pass", dest="pwd", default=None)
    ap.add_argument("--pass-file", dest="pass_file", default=None)
    ap.add_argument("--domain", default=None)
    ap.add_argument("--wait", default=None)
    a = ap.parse_args()

    cfg = load_conf() if not a.host else {}
    host = a.host or cfg.get("host", "")
    if not host:
        print("[wol-rdp-login] no host (use --host or %s)" % CONF)
        return 2
    port = int(a.port or cfg.get("port", "3389"))
    user = a.user or cfg.get("user", "")
    if a.pass_file:
        try:
            password = open(a.pass_file).read()
        except OSError:
            print("[wol-rdp-login] cannot read pass file")
            return 2
        try:
            os.unlink(a.pass_file)  # consume once
        except OSError:
            pass
    else:
        password = a.pwd if a.pwd is not None else cfg.get("pass", "")
    domain = a.domain if a.domain is not None else cfg.get("domain", "")
    wait = int(a.wait if a.wait is not None else cfg.get("wait", "0"))

    if not user:
        print("[wol-rdp-login] no user configured")
        return 2

    if wait > 0:
        print("[wol-rdp-login] waiting up to %ds for %s:%d" % (wait, host, port))
        if not wait_port(host, port, wait):
            print("[wol-rdp-login] TIMEOUT waiting for RDP port")
            return 1

    rc = do_login(host, port, user, password, domain)
    print("[wol-rdp-login] result=%d" % rc)
    return rc


if __name__ == "__main__":
    sys.exit(main())
