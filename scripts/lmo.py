#!/usr/bin/env python3
"""Pure-python LuCI LMO writer / reader plus a minimal *.po parser.

LMO ("Lua Machine Objects") layout, matching the reference tools exactly
(https://github.com/openwrt/luci/blob/master/doc_gen/LMO.md,
 modules/luci-base/src/po2lmo.c and modules/luci-base/src/lib/lmo.c):

    <payload>       translated strings, each zero padded to a 4 byte boundary
    <index table>   N * (key_hash, plural_num + 1, offset, length), uint32 BE,
                    SORTED ASCENDING BY key_hash  <- the runtime binary searches it
    <uint32>        byte offset of the index table (== payload size)

Key hashing is the "Super Fast Hash" that LuCI uses. Only plain msgid/msgstr
catalogs are supported (no msgctxt, no plural forms) which is all luci-app-wolplus
needs; implementing a sorted index without the plural aware key encoding keeps
this file reviewable. Verify any change with --check, which replays the C
binary search of lmo_find_entry().
"""

import re
import struct
import sys

M32 = 0xFFFFFFFF


def sfh_hash(data):
    """Super Fast Hash, byte-for-byte compatible with LuCI's sfh_hash()."""
    if isinstance(data, str):
        data = data.encode("utf-8")
    length = len(data)
    if length <= 0:
        return 0
    hashv = length & M32
    rem = length & 3
    length >>= 2
    pos = 0

    def get16(i):
        return (data[i + 1] << 8) | data[i]

    for _ in range(length):
        hashv = (hashv + get16(pos)) & M32
        tmp = ((get16(pos + 2) << 11) ^ hashv) & M32
        hashv = ((hashv << 16) ^ tmp) & M32
        pos += 4
        hashv = (hashv + (hashv >> 11)) & M32

    if rem == 3:
        hashv = (hashv + get16(pos)) & M32
        hashv = (hashv ^ ((hashv << 16) & M32)) & M32
        hashv = (hashv ^ ((data[pos + 2] << 18) & M32)) & M32
        hashv = (hashv + (hashv >> 11)) & M32
    elif rem == 2:
        hashv = (hashv + get16(pos)) & M32
        hashv = (hashv ^ ((hashv << 11) & M32)) & M32
        hashv = (hashv + (hashv >> 17)) & M32
    elif rem == 1:
        hashv = (hashv + data[pos]) & M32
        hashv = (hashv ^ ((hashv << 10) & M32)) & M32
        hashv = (hashv + (hashv >> 1)) & M32

    hashv = (hashv ^ ((hashv << 3) & M32)) & M32
    hashv = (hashv + (hashv >> 5)) & M32
    hashv = (hashv ^ ((hashv << 4) & M32)) & M32
    hashv = (hashv + (hashv >> 17)) & M32
    hashv = (hashv ^ ((hashv << 25) & M32)) & M32
    hashv = (hashv + (hashv >> 6)) & M32
    return hashv


def pad_len(n):
    """Zero bytes needed to align n to the next 4 byte boundary."""
    return (4 - (n % 4)) % 4


def write_lmo(entries, path):
    """entries: iterable of (key, value); returns (file_size, record_count)."""
    payload = bytearray()
    rows = []
    seen = set()
    for key, val in entries:
        if not val or key in seen:
            continue
        seen.add(key)
        vb = val.encode("utf-8")
        key_id = sfh_hash(key)
        if key_id == sfh_hash(vb):      # po2lmo skips exact key/value hash collisions
            continue
        off = len(payload)
        payload += vb
        payload += b"\0" * pad_len(len(vb))
        rows.append((key_id, 1, off, len(vb)))

    rows.sort(key=lambda r: r[0])       # mandatory: lmo_find_entry() binary searches
    index_off = len(payload)
    out = bytearray(payload)
    for row in rows:
        out += struct.pack("!4I", *row)
    out += struct.pack("!I", index_off)
    with open(path, "wb") as fh:
        fh.write(bytes(out))
    return len(out), len(rows)


def read_index(path):
    """Return (payload, rows) with rows as the on-disk (big endian) tuples."""
    raw = open(path, "rb").read()
    index_off = struct.unpack("!I", raw[-4:])[0]
    if index_off >= len(raw):
        raise ValueError("bad lmo index offset")
    table = raw[index_off:-4]
    rows = [struct.unpack("!4I", table[i:i + 16]) for i in range(0, len(table), 16)]
    return raw[:index_off], rows


def lookup(path, key):
    """Replay lmo_find_entry(): binary search over the sorted key_id index."""
    payload, rows = read_index(path)
    if rows != sorted(rows, key=lambda r: r[0]):
        raise AssertionError("lmo index is not sorted by key_id")
    h = sfh_hash(key)
    lo, hi = 0, len(rows) - 1
    while hi >= lo:
        mid = lo + (hi - lo) // 2
        k = rows[mid][0]
        if k == h:
            off, ln = rows[mid][2], rows[mid][3]
            return payload[off:off + ln].decode("utf-8")
        if k > h:
            hi = mid - 1
        else:
            lo = mid + 1
    return None


_PO_ENTRY = re.compile(
    r'(?ms)^(?:#[^\n]*\n|\s*\n)*'
    r'(?:msgid "((?:[^"\\]|\\.)*)"\n'
    r'(?:"((?:[^"\\]|\\.)*)"\n)*)'
    r'(?:msgstr "((?:[^"\\]|\\.)*)"\n'
    r'(?:"((?:[^"\\]|\\.)*)"\n)*)'
)


def _unescape(s):
    return (s.replace(r'\n', '\n').replace(r'\t', '\t')
             .replace(r'\"', '"').replace(r'\\', '\\'))


def parse_po(path):
    """Parse a gettext .po into [(msgid, msgstr)], skipping header/empty ones."""
    with open(path, "r", encoding="utf-8", newline="") as fh:
        text = fh.read().replace("\r\n", "\n").replace("\r", "\n")
    out = []
    for m in _PO_ENTRY.finditer(text):
        msgid = _unescape((m.group(1) or "") + (m.group(2) or ""))
        msgstr = _unescape((m.group(3) or "") + (m.group(4) or ""))
        if msgid == "" or not msgstr:
            continue
        out.append((msgid, msgstr))
    return out


def main(argv):
    if len(argv) == 3:                              # po -> lmo, then self check
        entries = parse_po(argv[1])
        size, n = write_lmo(entries, argv[2])
        bad = [(k, v) for k, v in entries if lookup(argv[2], k) != v]
        print("po=%s: %d entries -> %s (%d bytes, %d records)" % (argv[1], len(entries), argv[2], size, n))
        for k, v in bad:
            print("  LOOKUP FAILED %r expected %r got %r" % (k, v, lookup(argv[2], k)))
        return 1 if bad else 0
    if len(argv) == 2:                              # dump an existing lmo
        payload, rows = read_index(argv[1])
        print("%s: %d records" % (argv[1], len(rows)))
        for key_id, _plural, off, ln in rows:
            print("  %08x -> %r" % (key_id, payload[off:off + ln].decode("utf-8", "replace")))
        return 0
    print("usage: lmo.py in.po out.lmo | lmo.py file.lmo")
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))