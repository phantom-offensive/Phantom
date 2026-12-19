#!/usr/bin/env python3
"""Render the C2 route path lines of a Caddyfile from a Phantom profile.

Usage: render_caddyfile.py <profile.yaml> <input_caddyfile> <output_caddyfile>

Supports both the flat profile format (register_uri / checkin_uri /
decoy_uris) and nested redirector-style profiles (client.register_uris /
client.checkin_uris lists). The first entry of each list is used for the
beacon routes; all listed URIs are accepted by the listener.
"""
import os
import re
import sys

AUX_BASE = [
    "/api/v1/update", "/api/v1/mobile/*", "/api/v1/creds",
    "/app", "/app/download", "/app/qr",
]
DEFAULT_REGISTER = "/api/v1/auth"
DEFAULT_CHECKIN = "/api/v1/status"
DEFAULT_DECOYS = ["/api/v1/health", "/api/v1/version"]


def grab_scalar(text, key):
    m = re.search(r"^\s*" + re.escape(key) + r":\s*[\"']?([^\"'\n#]+)", text, re.M)
    return m.group(1).strip() if m else None


def grab_list(text, key):
    m = re.search(r"^\s*" + re.escape(key) + r":\s*\n((?:[ \t]*-[^\n]*\n?)+)", text, re.M)
    if not m:
        return []
    return [i.strip() for i in re.findall(r"^[ \t]*-\s*[\"']?([^\"'\n#]+)", m.group(1), re.M)]


def parse_profile(path):
    reg = [DEFAULT_REGISTER]
    chk = [DEFAULT_CHECKIN]
    decoys = list(DEFAULT_DECOYS)
    if path and os.path.isfile(path):
        text = open(path, "r", encoding="utf-8", errors="replace").read()

        r = grab_scalar(text, "register_uri")
        rl = grab_list(text, "register_uris")
        if r:
            reg = [r] + rl
        elif rl:
            reg = rl

        c = grab_scalar(text, "checkin_uri")
        cl = grab_list(text, "checkin_uris")
        if c:
            chk = [c] + cl
        elif cl:
            chk = cl

        dl = grab_list(text, "decoy_uris")
        if dl:
            decoys = dl
    return reg, chk, decoys


def main():
    if len(sys.argv) < 4:
        print(__doc__.strip())
        sys.exit(2)
    profile_path, in_path, out_path = sys.argv[1], sys.argv[2], sys.argv[3]

    reg, chk, decoys = parse_profile(profile_path)
    beacon_paths = " ".join(dict.fromkeys(reg + chk))
    aux_paths = " ".join(dict.fromkeys(AUX_BASE + decoys))

    with open(in_path, "r", encoding="utf-8") as f:
        text = f.read()

    def replace_block_path(body, new_paths):
        return re.sub(r"(?m)^(\s*)path\s+[^\n]+$", r"\1path " + new_paths, body, count=1)

    beacon_re = re.compile(r"(@c2_beacon\s*\{)(.*?)(\n\s*\})", re.S)
    aux_re = re.compile(r"(@c2_aux\s*\{)(.*?)(\n\s*\})", re.S)

    text, n1 = beacon_re.subn(lambda m: m.group(1) + replace_block_path(m.group(2), beacon_paths) + m.group(3), text, count=1)
    text, n2 = aux_re.subn(lambda m: m.group(1) + replace_block_path(m.group(2), aux_paths) + m.group(3), text, count=1)

    if not n1 or not n2:
        print("[-] could not find @c2_beacon / @c2_aux blocks in %s" % in_path)
        sys.exit(1)

    tmp = out_path + ".tmp"
    with open(tmp, "w", encoding="utf-8", newline="\n") as f:
        f.write(text)
    os.replace(tmp, out_path)
    print("[caddy] beacon: %s" % beacon_paths)
    print("[caddy] aux:    %s" % aux_paths)
    print("[caddy] wrote %s from %s + %s" % (out_path, in_path, profile_path))


if __name__ == "__main__":
    main()
