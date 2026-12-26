# Test archives

- `backpack.7z`: a 7 Days to Die mod with `ModInfo.xml` at the archive root,
  created with py7zr for these tests.
- `rar3-solid.rar`, `rar5-solid.rar`: solid RAR archives with two text files
  (`stest1.txt`, `stest2.txt`), taken from the test files of the
  [rarfile](https://github.com/markokr/rarfile) project (ISC license), because
  RAR archives cannot be created with free tools.
- `rar5-dups.rar` (identical files stored as references), `rar5-hlink.rar`
  (hard links), `rar5-symlink-win.rar` (links that lead out of the archive),
  `rar5-psw.rar` (password) and `rar3-hpsw.rar` (password, file list
  encrypted too) are from the same project.
- `vol.part1.rar`, `vol.part2.rar`: a split RAR5 archive, put together byte
  by byte for these tests.
- `enc.7z`, `enc-list.7z`: with a password, the second one with an encrypted
  file list; created with py7zr.
- `broken-panic.7z`, `broken-memory.7z`: damaged on purpose. The library
  crashes on the first one (before v1.6.5) and asks for 28 GB of memory on
  the second one.
- `deflate64.zip`: compressed with Deflate64, created with the Python module
  inflate64.
