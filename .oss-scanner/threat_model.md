# Threat Model

## What this project does and where untrusted input enters

This Go library reads MaxMind DB (`.mmdb`) files, a binary format that maps IP
networks to records. Services use it to look up the addresses of their clients.

There are two untrusted inputs:

- **The database.** Many applications use databases from a vendor that they
  trust, but some let their users upload one. Assume that an attacker controls
  every byte of the file or of the slice passed to `OpenBytes`.
- **The IP address.** Remote clients often choose the address or prefix passed
  to `Lookup` and `NetworksWithin`.

The application is trusted. This includes its destination types, struct tags,
`DecodePath` arguments, options and custom unmarshalers.

## What the library must guarantee

For any database, with or without a call to `Verify`:

- `Open`, `OpenBytes`, `Verify`, `Lookup`, `Decode` and `DecodePath` do not
  panic, exhaust the stack or read outside the database. Each returns an error
  for the bad data that it finds. Only `Verify` checks the whole database, so
  the others can succeed when they skip bad data.
- `Decode` and `DecodePath` stay within the limits in the documentation of
  `Result.Decode`.
- The time and memory for `Open` and `Verify` have a reasonable bound for the
  size of the file.

After `Verify` returns nil, and while the bytes stay unchanged:

- `Networks` and `NetworksWithin` stay within the visit limit in the
  documentation of `Verify`.
- The cursors in `mmdbdata`, and code from `maxminddb-gen`, do not panic or
  read outside the database.

A way around one of the documented limits is a vulnerability.

## Components that matter most and least

Most important:

- `internal/decoder/`: the data section decoder, reflection, cursors and the
  verifier. `reflection.go` uses `unsafe`.
- `reader.go`: metadata, search tree layout and lookups.
- `verifier.go` and `traverse.go`: the checks and limits for untrusted trees.
- Offset and size arithmetic on 32-bit platforms, where `uint` has 32 bits.

Less important, but in scope:

- `mmap_unix.go` and `mmap_windows.go`.
- The code that `maxminddb-gen` generates, because it decodes untrusted
  databases.

Out of scope:

- The `maxminddb-gen` command itself. It reads the developer's own source.
- `testdata/`, which is a submodule from another project, `dev-bin/`, tests
  and benchmarks.
- v1 of the module.

## How to exercise it

The checkout is in `/src`. All dependencies are present, so these commands work
offline:

- `go test ./...` runs the tests. `go test -race ./...` adds the race detector.
- `CGO_ENABLED=0 GOARCH=386 go test ./...` runs them as a 32-bit program.
- `go test -run '^$' -fuzz '^FuzzDatabase$' -fuzztime 60s .` runs a fuzz
  target. The others in the root package are `FuzzLookup`, `FuzzDecodePath`,
  `FuzzNetworks` and `FuzzDecode`. `FuzzCursorPreflight` is in
  `./internal/decoder`.
- `testdata/test-data/` has valid databases. `testdata/bad-data/` has corrupt
  ones.

A good reproducer is a Go test that builds or patches a database and passes it
to `OpenBytes`. Use only the public API.

## How to rate severity

- **Critical:** code execution from a database or an IP address.
- **High:**
  - Memory corruption, or a read outside the database, through the public API.
  - A small database that makes `Open`, `Verify`, `Lookup`, `Decode` or
    `DecodePath` run almost without end, exhaust memory or stop the process.
    Stack exhaustion stops the process, because Go cannot recover from it.
  - An IP address that causes a panic, a hang or the record of another network
    with a valid database. Applications use lookups for access control.
- **Medium:**
  - A panic that `recover` can catch, from a malicious database.
  - A database that passes `Verify` and then breaks a guarantee above, if the
    result is not already high.
- **Low:** a bypass of a limit that costs a small constant factor, or a problem
  that needs an unusual destination type.

Rate a denial of service lower when the file must be large. Work in proportion
to the size of the file is not a vulnerability.

## What not to report

The documentation makes these the responsibility of the caller:

- The file or slice changes while the `Reader` is in use. For a mapped file,
  this includes a crash after another process truncates it.
- `Close` runs at the same time as another use of the `Reader`.
- `Networks` or `NetworksWithin` yields a very large number of networks from a
  database that did not pass `Verify`.
- Iteration over a crafted file of tens of megabytes blocks for a long time
  before the next result, within the visit limit.
- The total time to decode the records of all networks has no limit.
- A custom unmarshaler does not limit its own work or memory.

These are also not vulnerabilities:

- A database contains false data. The library cannot know if a record is true.
- `Verify` rejects a database that lookups can read. It is stricter than the
  format specification.
- An error message contains text from the database.
