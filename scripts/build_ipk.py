#!/usr/bin/env python3
"""Build luci-app-wolplus ipk package without OpenWrt buildroot.

Output: luci-app-wolplus_<ver>-<rel>_<arch>.ipk
Format: gzipped tar (OpenWrt 24.10+ / ImmortalWrt compatible)
Requires: Python 3.5+ (tarfile, io, os — all stdlib)
"""

import os, io, sys, tarfile
from datetime import datetime

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lmo as lmo_mod

PROJECT_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BUILD_DIR = os.path.join(PROJECT_ROOT, "build")
PKG_NAME = "luci-app-wolplus"
PKG_VER = "2.2"
# time suffix: repeated same-day builds must be seen as NEWER by opkg, otherwise it
# silently skips the install and the router keeps running the previous artefact.
PKG_REL = datetime.now().strftime("%Y%m%d.%H%M")
PKG_ARCH = os.environ.get("WOLPLUS_PKG_ARCH", "aarch64_cortex-a53")
SOURCE_DATE_EPOCH = str(int(datetime.now().timestamp()))

# --- i18n: po/zh_Hans -> build/wolplus.zh-cn.lmo, generated at packaging time.
# LuCI only reads the binary .lmo; shipping it inside the main ipk makes a plain
# "opkg install" a fully working Chinese UI (no extra luci-i18n package needed).
PO_SRC = "po/zh_Hans/wolplus.po"
LMO_TMP = "build/wolplus.zh-cn.lmo"
LMO_DEST = "usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo"


def build_lmo():
    src = os.path.join(PROJECT_ROOT, PO_SRC)
    if not os.path.exists(src):
        print(f"  WARN: {PO_SRC} missing, ipk ships no translation")
        return None
    os.makedirs(os.path.join(PROJECT_ROOT, "build"), exist_ok=True)
    out = os.path.join(PROJECT_ROOT, LMO_TMP)
    size, n = lmo_mod.write_lmo(lmo_mod.parse_po(src), out)
    print(f"  + {LMO_TMP}  ({n} entries, {size} bytes)")
    return out


# --- files to package: (source_relpath, dest_abspath, perms) ---
FILES = [
    # LuCI controller / model / view
    ("luasrc/controller/wolplus.lua", "usr/lib/lua/luci/controller/wolplus.lua", 0o644),
    ("luasrc/model/cbi/wolplus.lua",    "usr/lib/lua/luci/model/cbi/wolplus.lua",    0o644),
    ("luasrc/view/wolplus/index.htm",   "usr/lib/lua/luci/view/wolplus/index.htm",   0o644),
    ("luasrc/view/wolplus/awake.htm",   "usr/lib/lua/luci/view/wolplus/awake.htm",   0o644),
    # UCI config
    ("root/etc/config/wolplus",         "etc/config/wolplus",                         0o644),
    # uci-defaults (first-boot setup)
    ("root/etc/uci-defaults/luci-app-wolplus", "etc/uci-defaults/luci-app-wolplus",   0o755),
    # rpcd ACL
    ("root/usr/share/rpcd/acl.d/luci-app-wolplus.json", "usr/share/rpcd/acl.d/luci-app-wolplus.json", 0o644),
    # rapi CGI (must be executable) + session login helper
    ("root/www/cgi-bin/rapi",                    "www/cgi-bin/rapi",                           0o755),
    ("__LMO__",                                LMO_DEST,                                     0o644),
    # headless RDP login client: built by scripts/build_rdp_login.ps1 (Docker cross
    # build of wol-rdp/), NOT tracked in git -> packaging fails without it
    ("root/usr/share/wolplus/wol-rdp-login",     "usr/share/wolplus/wol-rdp-login",             0o755),
]


def check_required_binaries():
    """The RDP login client is a build artefact, so refuse to produce a crippled ipk."""
    missing = [
        src for src, _dst, _perm in FILES
        if src.endswith("wol-rdp-login") and not os.path.exists(os.path.join(PROJECT_ROOT, src))
    ]
    if missing:
        for m in missing:
            print(f"  ERROR: required binary missing: {m}")
        print("  run scripts/build_rdp_login.ps1 first (needs Docker)")
        raise SystemExit(1)


def build_control_tar():
    """Build control.tar.gz bytes."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:

        # control file
        ctrl = (
            f"Package: {PKG_NAME}\n"
            f"Version: {PKG_VER}-{PKG_REL}\n"
            f"Architecture: {PKG_ARCH}\n"
            f"Depends: libc, etherwake, curl, lua-cjson\n"
            f"Maintainer: sundaqiang\n"
            f"SourceDateEpoch: {SOURCE_DATE_EPOCH}\n"
            f"Description: LuCI support for WolPlus - Wake-on-LAN with status detection and remote shutdown\n"
        )
        ti = tarfile.TarInfo("./control")
        ti.size = len(ctrl)
        ti.mode = 0o644
        tar.addfile(ti, io.BytesIO(ctrl.encode()))

        # postinst script — ensure CGI accessible + Luci picks up new page
        postinst = (
            "#!/bin/sh\n"
            '[ "${IPKG_NO_SCRIPT}" = "1" ] && exit 0\n'
            '[ -n "${IPKG_INSTROOT}" ] && exit 0\n'
            "chmod 755 /www/cgi-bin/rapi 2>/dev/null\n"
            "chmod 755 /usr/share/wolplus/wol-rdp-login 2>/dev/null\n"
            "rm -f /usr/share/wolplus/wol-rdp-login.py\n"
            "rm -f /www/cgi-bin/wolplus-api 2>/dev/null\n"
            "if ! uci -q get wolplus.main >/dev/null 2>&1; then uci -q set wolplus.main=api; uci -q commit wolplus; fi\n"
            "if ! uci -q get uhttpd.main.interpreter | grep -q '\\.lua=/usr/bin/lua'; then\n"
            "\tuci -q add_list uhttpd.main.interpreter='.lua=/usr/bin/lua'\n"
            "\tuci commit uhttpd\n"
            "fi\n"
            "rm -f /tmp/luci-indexcache\n"
            "/etc/init.d/uhttpd restart 2>/dev/null\n"
            "exit 0\n"
        )
        ti = tarfile.TarInfo("./postinst")
        ti.size = len(postinst)
        ti.mode = 0o755
        tar.addfile(ti, io.BytesIO(postinst.encode()))

        # conffiles (marks config files so they survive upgrades)
        conffiles = "/etc/config/wolplus\n"
        ti = tarfile.TarInfo("./conffiles")
        ti.size = len(conffiles)
        ti.mode = 0o644
        tar.addfile(ti, io.BytesIO(conffiles.encode()))

    return buf.getvalue()


def build_data_tar():
    """Build data.tar.gz bytes with all package files."""
    buf = io.BytesIO()
    seen_dirs = set()
    with tarfile.open(fileobj=buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
        for src_rel, dst_path, perms in FILES:
            src = os.path.join(PROJECT_ROOT, src_rel)
            if not os.path.exists(src):
                print(f"  WARN: source not found: {src_rel}")
                continue

            with open(src, "rb") as fh:
                content = fh.read()

            arcname = "./" + dst_path.replace("\\", "/")

            # ensure parent directory entries exist (opkg does not mkdir -p)
            parts = arcname.strip("./").split("/")
            for i in range(1, len(parts)):
                d = "./" + "/".join(parts[:i]) + "/"
                if d not in seen_dirs:
                    seen_dirs.add(d)
                di = tarfile.TarInfo(d)
                di.type = tarfile.DIRTYPE
                di.mode = 0o755
                di.uid = 0; di.gid = 0
                di.uname = "root"; di.gname = "root"
                tar.addfile(di)

            ti = tarfile.TarInfo(arcname)
            ti.size = len(content)
            ti.mode = perms
            ti.uid = 0
            ti.gid = 0
            ti.uname = "root"
            ti.gname = "root"
            tar.addfile(ti, io.BytesIO(content))
            print(f"  + {dst_path}")

    return buf.getvalue()


def main():
    check_required_binaries()
    lmo_path = build_lmo()
    rel = os.path.relpath(lmo_path, PROJECT_ROOT).replace(os.sep, "/") if lmo_path else None
    FILES[:] = [(rel if s == "__LMO__" else s, d, p) for s, d, p in FILES
                if s != "__LMO__" or rel]
    os.makedirs(BUILD_DIR, exist_ok=True)

    debian_binary = b"2.0\n"
    control_tar = build_control_tar()
    data_tar = build_data_tar()

    ipk_name = f"{PKG_NAME}_{PKG_VER}-{PKG_REL}_{PKG_ARCH}.ipk"
    ipk_path = os.path.join(BUILD_DIR, ipk_name)

    # Build the outer tar.gz with debian-binary, control.tar.gz, data.tar.gz
    with tarfile.open(ipk_path, "w:gz", format=tarfile.GNU_FORMAT) as outer:
        # debian-binary
        ti = tarfile.TarInfo("./debian-binary")
        ti.size = len(debian_binary)
        ti.mode = 0o644
        outer.addfile(ti, io.BytesIO(debian_binary))

        # control.tar.gz
        ti = tarfile.TarInfo("./control.tar.gz")
        ti.size = len(control_tar)
        ti.mode = 0o644
        outer.addfile(ti, io.BytesIO(control_tar))

        # data.tar.gz
        ti = tarfile.TarInfo("./data.tar.gz")
        ti.size = len(data_tar)
        ti.mode = 0o644
        outer.addfile(ti, io.BytesIO(data_tar))

    size_kb = os.path.getsize(ipk_path) / 1024
    print(f"\n  -> {ipk_path}  ({size_kb:.1f} KB)")

    # Stable alias so that README/页面 can use a never-changing
    # releases/latest/download/<name>.ipk link; the opkg version inside stays
    # timestamped so upgrades are still recognised.
    alias = os.path.join(BUILD_DIR, f"{PKG_NAME}_{PKG_ARCH}.ipk")
    with open(ipk_path, "rb") as src, open(alias, "wb") as dst:
        dst.write(src.read())
    print(f"  -> {alias}  (stable link target)")

    # Also create raw data.tar.gz for manual extraction
    tgz_name = f"{PKG_NAME}_{PKG_VER}-{PKG_REL}_raw.tar.gz"
    tgz_path = os.path.join(BUILD_DIR, tgz_name)
    with open(tgz_path, "wb") as f:
        f.write(data_tar)
    print(f"  -> {tgz_path}  (raw data.tar.gz, extract to /)")


if __name__ == "__main__":
    main()

