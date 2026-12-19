#!/usr/bin/env python3
"""Append a standard RT_ICON / RT_GROUP_ICON resource section to a Go PE32+ executable.
No external modules required. Use only on an unsigned executable after go build.
"""
import struct
import sys
import re
from pathlib import Path


def align(x, n):
    return (x + n - 1) // n * n


def version_resource():
    source = Path(__file__).with_name('language.go').read_text(encoding='utf-8')
    version = re.search(r'const appVersion = "(\d+\.\d+\.\d+)"', source).group(1)
    major, minor, patch = map(int, version.split('.'))
    def wide(value):
        return (value + '\0').encode('utf-16le')
    def block(key, value=b'', children=(), text=False):
        body = bytearray(struct.pack('<HHH', 0, len(value)//2 if text else len(value), int(text)) + wide(key))
        for part in [value, *children]:
            body.extend(b'\0' * (-len(body) % 4))
            body.extend(part)
        struct.pack_into('<H', body, 0, len(body))
        return bytes(body)
    values = dict(ProductName='SCOP Agent', FileDescription='SCOP Agent',
                  FileVersion=version, ProductVersion=version, OriginalFilename='SCOPAgent.exe')
    strings = block('040904B0', children=[block(k, wide(v), text=True) for k,v in values.items()], text=True)
    translation = block('Translation', struct.pack('<HH', 1033, 1200))
    ms, ls = major << 16 | minor, patch << 16
    info = struct.pack('<13I', 0xFEEF04BD, 0x10000, ms, ls, ms, ls, 63, 0, 0x40004, 1, 0, 0, 0)
    return block('VS_VERSION_INFO', info, [block('StringFileInfo', children=[strings], text=True),
                                           block('VarFileInfo', children=[translation], text=True)])

def main(exe, ico):
    image = bytearray(Path(exe).read_bytes())
    icon = Path(ico).read_bytes()
    reserved, kind, count = struct.unpack_from('<HHH', icon, 0)
    if reserved or kind != 1 or not count:
        raise ValueError('not an icon file')
    icons = []
    group = bytearray(struct.pack('<HHH', 0, 1, count))
    for index in range(count):
        entry = icon[6 + index * 16: 6 + (index + 1) * 16]
        width, height, color_count, zero, planes, bpp, size, offset = struct.unpack('<BBBBHHII', entry)
        if offset + size > len(icon):
            raise ValueError('truncated icon')
        icons.append(icon[offset:offset + size])
        group.extend(struct.pack('<BBBBHHIH', width, height, color_count, 0, planes, bpp, size, index + 1))

    p = struct.unpack_from('<I', image, 0x3c)[0]
    if image[p:p + 4] != b'PE\0\0':
        raise ValueError('not PE')
    number = struct.unpack_from('<H', image, p + 6)[0]
    optional = struct.unpack_from('<H', image, p + 20)[0]
    opt = p + 24
    if struct.unpack_from('<H', image, opt)[0] != 0x20b:
        raise ValueError('only PE32+ supported')
    section_alignment, file_alignment = struct.unpack_from('<II', image, opt + 32)
    headers = opt + optional
    if headers + (number + 1) * 40 > struct.unpack_from('<I', image, opt + 60)[0]:
        raise ValueError('no space for another section header')
    resource_entry = opt + 112 + 2 * 8
    if struct.unpack_from('<II', image, resource_entry) != (0, 0):
        raise ValueError('PE already has resources')
    prev = headers + (number - 1) * 40
    previous_size, previous_rva, previous_raw_size, previous_raw = struct.unpack_from('<IIII', image, prev + 8)
    new_rva = align(previous_rva + max(previous_size, previous_raw_size), section_alignment)
    new_raw = align(previous_raw + previous_raw_size, file_alignment)

    # Directory tree: types [3,14,16] -> resource IDs -> languages -> data entries.
    n = count
    icon_dir = 40
    group_dir = icon_dir + 16 + n * 8
    version_dir = group_dir + 24
    languages = version_dir + 24
    group_lang = languages + n * 24
    version_lang = group_lang + 24
    data_dir = version_lang + 24
    bodies = align(data_dir + (n + 2) * 16, 4)
    rsrc = bytearray(b'\0' * bodies)

    def directory(offset, ids):
        struct.pack_into('<IIHHHH', rsrc, offset, 0, 0, 0, 0, 0, len(ids))
        for i, (ident, target, is_dir) in enumerate(ids):
            struct.pack_into('<II', rsrc, offset + 16 + i * 8, ident, target | (0x80000000 if is_dir else 0))

    directory(0, [(3, icon_dir, True), (14, group_dir, True), (16, version_dir, True)])
    directory(icon_dir, [(i + 1, languages + i * 24, True) for i in range(n)])
    directory(group_dir, [(1, group_lang, True)])
    for i in range(n):
        directory(languages + i * 24, [(1033, data_dir + i * 16, False)])
    directory(group_lang, [(1033, data_dir + n * 16, False)])

    directory(version_dir, [(1, version_lang, True)])
    directory(version_lang, [(1033, data_dir + (n + 1) * 16, False)])
    for i, resource in enumerate(icons + [bytes(group), version_resource()]):
        offset = len(rsrc)
        struct.pack_into('<IIII', rsrc, data_dir + i * 16, new_rva + offset, len(resource), 0, 0)
        rsrc.extend(resource)
        rsrc.extend(b'\0' * ((-len(rsrc)) % 4))

    raw_size = align(len(rsrc), file_alignment)
    if len(image) < new_raw:
        image.extend(b'\0' * (new_raw - len(image)))
    image.extend(rsrc)
    image.extend(b'\0' * (raw_size - len(rsrc)))
    # New .rsrc image section: initialized, readable.
    struct.pack_into('<8sIIIIIIHHI', image, headers + number * 40,
                     b'.rsrc\0\0\0', len(rsrc), new_rva, raw_size, new_raw, 0, 0, 0, 0, 0x40000040)
    struct.pack_into('<H', image, p + 6, number + 1)
    struct.pack_into('<I', image, opt + 8, struct.unpack_from('<I', image, opt + 8)[0] + raw_size)
    struct.pack_into('<I', image, opt + 56, align(new_rva + len(rsrc), section_alignment))
    struct.pack_into('<II', image, resource_entry, new_rva, len(rsrc))
    Path(exe).write_bytes(image)


if __name__ == '__main__':
    main(sys.argv[1], sys.argv[2])
