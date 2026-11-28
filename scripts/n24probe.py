#!/usr/bin/env python3
"""Phase-0 probe for the Napisy24 source (docs/spec-napisy24.md §6).

Reads hashes from a JSON list [{name,size,md5,fh}], queries Napisy24 through
both candidate endpoints and prints status, header fields and ZIP contents.

  python3 -I scripts/n24probe.py hashes.json OUTDIR [agent-ua agent-pass]
"""
import io
import json
import os
import sys
import urllib.request
import uuid
import zipfile

BASE = "http://napisy24.pl/run/"
POST_VER = "v1.99.1"
UA = "napi-probe/0.1 (+https://github.com/blazejp83/napi)"


def encode(value: str) -> str:
    out = ""
    for i, b in enumerate(value.encode("cp1250", "replace"), start=1):
        out = "%02X" % (b ^ ((i * i + 0x7F) & 0xFF)) + out
    return out


def post(url, fields, multipart):
    if multipart:
        boundary = uuid.uuid4().hex
        body = b"".join(
            f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n'
            f"Content-Transfer-Encoding: 8bit\r\n\r\n{v}\r\n".encode() for k, v in fields.items()
        ) + f"--{boundary}--\r\n".encode()
        ctype = "multipart/form-data; boundary=" + boundary
    else:
        body = urllib.parse.urlencode(fields).encode()
        ctype = "application/x-www-form-urlencoded"
    req = urllib.request.Request(url, data=body, headers={"Content-Type": ctype, "User-Agent": UA})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()


def describe(body: bytes) -> str:
    p = body.find(b"||")
    head = body[: p if p >= 0 else 600]
    lines = [f"  bytes={len(body)} head={head[:600]!r}"]
    if p >= 0 and body[p + 2 : p + 4] == b"PK":
        try:
            z = zipfile.ZipFile(io.BytesIO(body[p + 2 :]))
            for zi in z.infolist():
                data = z.read(zi)
                lines.append(f"  zip: {zi.filename} {zi.file_size}B first={data[:80]!r}")
        except zipfile.BadZipFile as e:
            lines.append(f"  bad zip: {e}")
    return "\n".join(lines)


def main():
    items = json.load(open(sys.argv[1], encoding="utf-8-sig"))
    outdir = sys.argv[2]
    agent = sys.argv[3:5]
    os.makedirs(outdir, exist_ok=True)
    for n, it in enumerate(items):
        name, size, md5, fh = it["name"], str(it["size"]), it["md5"], it["fh"]
        print(f"=== {name}")
        variants = {
            "desktop-CheckSub2": (BASE + "CheckSub2.php", True, {
                "postAction": "CheckSub", "postVer": POST_VER,
                "fh": encode(fh), "md": encode(md5), "fs": encode(size), "fn": encode(name),
                "nl": encode("pl"),
            }),
            "agent-noauth": (BASE + "CheckSubAgent.php", False, {
                "postAction": "CheckSub", "fh": fh, "fs": size, "fn": name, "nl": "PL",
            }),
        }
        if agent:
            variants["agent-auth"] = (BASE + "CheckSubAgent.php", False, {
                "postAction": "CheckSub", "ua": agent[0], "ap": agent[1],
                "fh": fh, "fs": size, "fn": name, "nl": "PL",
            })
        for label, (url, mp, fields) in variants.items():
            status, body = post(url, fields, mp)
            open(os.path.join(outdir, f"{n}-{label}.bin"), "wb").write(body)
            print(f"-- {label}: HTTP {status}")
            print(describe(body))


if __name__ == "__main__":
    main()
