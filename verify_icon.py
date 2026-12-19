#!/usr/bin/env python3
"""Verify the mandatory PE icon group and all its images against the bundled ICO."""
import struct
import sys
from pathlib import Path


def verify(exe, ico):
    pe, icon = Path(exe).read_bytes(), Path(ico).read_bytes()
    def read(fmt, at):
        return struct.unpack_from('<' + fmt, pe, at)
    header, = read('I', 0x3c)
    if pe[header:header+4] != b'PE\0\0':
        raise ValueError('not a PE executable')
    count, = read('H', header+6)
    optsize, = read('H', header+20)
    opt = header+24
    if read('H', opt) != (0x20b,):
        raise ValueError('not PE32+')
    rva, size = read('II', opt+112+16)
    if not rva or not size:
        raise ValueError('missing PE resources')
    sections = [read('IIII', opt+optsize+i*40+8) for i in range(count)]
    def offset(addr, length):
        for _, va, rawsize, raw in sections:
            if va <= addr and addr+length <= va+rawsize and raw+addr-va+length <= len(pe):
                return raw+addr-va
        raise ValueError('unmapped resource RVA')
    root = offset(rva, size)
    def entries(rel):
        if rel+16 > size:
            raise ValueError('invalid resource directory')
        named, ids = read('HH', root+rel+12)
        if rel+16+8*(named+ids) > size:
            raise ValueError('invalid resource entries')
        return dict(read('II', root+rel+16+i*8) for i in range(named+ids))
    def directory(rel, ident):
        value = entries(rel)[ident]
        if not value & 0x80000000:
            raise ValueError('expected resource directory')
        return value & 0x7fffffff
    def resource(kind, ident):
        lang = directory(directory(0, kind), ident)
        data = entries(lang)[1033]
        if data & 0x80000000 or data+16 > size:
            raise ValueError('invalid resource data entry')
        addr, length, _, _ = read('IIII', root+data)
        pos = offset(addr, length)
        return pe[pos:pos+length]
    reserved, kind, n = struct.unpack_from('<HHH', icon)
    if reserved or kind != 1 or not n:
        raise ValueError('invalid ICO')
    expected = bytearray(struct.pack('<HHH', 0, 1, n))
    for i in range(n):
        w, h, colors, zero, planes, bpp, length, pos = struct.unpack_from('<BBBBHHII', icon, 6+16*i)
        if pos+length > len(icon) or resource(3, i+1) != icon[pos:pos+length]:
            raise ValueError('icon image mismatch')
        expected.extend(struct.pack('<BBBBHHIH', w, h, colors, 0, planes, bpp, length, i+1))
    if resource(14, 1) != expected:
        raise ValueError('icon group #1 mismatch')
    print(f'PE icon group #1 verified ({n} image(s))')


if __name__ == '__main__':
    verify(*sys.argv[1:])
