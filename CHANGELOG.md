# Changes

## Unreleased

- `NetworksWithin` now skips aliases of the IPv4 subtree when the prefix
  starts inside an alias, such as `2002:100::/24` or `::ffff:1.0.0.0/104`.
  Before, it skipped an alias only when the prefix contained the whole alias,
  such as `2002::/16`. To iterate over these networks, use
  `IncludeAliasedNetworks`.
- An embedded struct with a `maxminddb` name tag is now decoded only as a
  named field, as in `encoding/json`. Before, its fields were also promoted to
  the parent, so a key at the parent level could fill a field of the embedded
  struct. For example, with ``struct{ Names `maxminddb:"names"` }``, both
  `{"names": {"en": "X"}}` and `{"en": "X"}` set `Names.En`. Now only the
  first does. A parent-level key can now fill another field with the same
  name that the tagged struct used to shadow, such as a field of the same
  struct type embedded without a tag. To decode parent-level keys into the
  embedded struct instead, remove the name tag.
- Fixed a panic when a named field is an unexported embedded struct whose
  type has a custom unmarshaler, and the decoder does not call that
  unmarshaler through the parent. For example, this happened when two such
  fields have conflicting methods. Decoding now returns an error when the
  record has the key for that field.
- Fixed the decoder not calling a custom unmarshaler that an anonymous struct
  gets from an embedded field, such as `struct{ Label }` where `*Label` has
  `UnmarshalMaxMindDB`. Before, the decoder called the method only when the
  anonymous struct was the value passed to `Decode`. As a struct field, a
  slice element, a map key or value, a `DecodePath` result, or behind a
  further pointer or an interface value, the decoder used default struct
  decoding. Now it calls the method in these places too, as it does for a
  named struct type, except in the cases below. The method
  decodes the whole value, so the decoder no longer fills the other fields of
  such an anonymous struct. If the method comes through a nil embedded
  pointer of the anonymous struct itself, such as in `struct{ *Label }`, the
  decoder sets that pointer to a new value before it calls the method. In
  every other case where a nil embedded pointer or interface may be on the
  way to the method, the decoder uses default struct decoding, as before.
  This includes a nil pointer inside an embedded named type, a nil embedded
  interface or one that holds such a value, a nil pointer that the decoder
  cannot set, and a nil pointer when it cannot tell which embedded field the
  method comes from. A method that comes through more than 32 levels of
  embedded fields also uses default struct decoding, even when nothing on the
  way is nil. An unexported embedded field of such an anonymous struct
  type, as through a type alias, also uses default struct decoding. When the
  value passed to `Decode` has the method itself, `Decode` calls it directly,
  as before, with one change. If the method comes through a nil embedded
  pointer of the anonymous struct itself, `Decode` now sets that pointer
  first. Before, it called the method on a nil receiver. `Decode` cannot set
  an unexported embedded pointer, so the caller must still set that one. The
  same holds when several embedded fields of the anonymous struct have the
  method and the decoder cannot tell which of them Go takes. If
  the method returns an error, `Decode` sets the pointer back to nil, unless
  the method put a value with another address in it. Named struct types are
  unchanged.
- The decoder now follows at most 100 pointers to reach the destination of
  one value, and returns an error after that. Before, a destination whose
  pointers form a cycle made decoding run without end, and some such
  destinations used memory without limit. Examples are `type P *P`, a struct
  field, map value or slice element of that type, and an `any` that holds a
  pointer to itself. A finite chain of more than 100 pointers gets the same
  error.
- The 2 MiB limit on decoded record data now includes a map key that a custom
  unmarshaler decodes into a key type that is not a string type, such as
  `type Key struct{ Label }`. Before, the limit included a key that a custom
  unmarshaler decodes only when the key type was a string type. The limit
  now also includes a map key that a custom unmarshaler decodes into a
  pointer key type, such as `map[*Key]V`. A map with more than 2 MiB of such
  keys returns the "exceeded maximum decoded record size" error.
  The limit does not include a `uintptr` or `*uintptr` key, which stores the
  offset of the database key and copies no key bytes.
- Decoding now returns an error when a record has a key for an embedded
  pointer to an unexported struct, or for one of its fields, and that pointer
  is nil. Reflection cannot set such a pointer. Before, the decoder dropped
  the value and returned no error. As in `encoding/json`, the decoder now
  fills the struct when the caller set the pointer before decoding. Before, it
  ignored these fields. An exception is a pointer with a name tag whose type
  has a custom unmarshaler. As for the value form, decoding returns an error
  when the record has its key. These fields now also follow the field
  precedence rules, so one of them can shadow a field with the same name in a
  later embedded struct. To avoid the error, embed the struct by value, or
  export its type so that the decoder can allocate it. Decoding also returns
  an error for a uint128 value whose field is an unexported embedded alias of
  `big.Int` with a name tag. Before, the value form of that field panicked.
  A pointer that the caller set and a value embed do not avoid this error. Use
  an exported field of type `big.Int` or `*big.Int`.
- Fixed `Cursor.Map`, `MapReader.Size` and `SliceCursor.Size` in `mmdbdata`
  rejecting a valid map or array of 1,024 or more values, counting each map
  key and each map value, when the containers nested in it hold more than
  32,768 values. The error was "exceeded maximum decoded record size". The
  check that runs before allocation now counts only the containers that it
  reaches through a pointer. It still rejects a record whose pointers make it
  visit more than 32,768 container values. It also rejects a record with more
  than 32 maps or arrays of 1,024 or more values nested in each other, with
  no pointer between them, inside the checked map or array. A smaller map or
  array between two of them does not reset the count. A container that the
  check reaches through a pointer, and each container inside it, do not
  count toward this limit. They count toward the 32,768-value allowance
  instead. The pointer that leads to the checked map or array is not part of
  the check.
- `Open` and `OpenBytes` now return an `InvalidDatabaseError` for a database
  whose metadata has a `binary_format_major_version` other than 2, an
  `ip_version` other than 4 or 6, or a `record_size` other than 24, 28 or 32.
  Before, such a database opened, and lookups returned wrong results or
  failed. A `node_count` too large for the file is now always rejected on
  open, including values where the search tree offset arithmetic wrapped.
  The error for a `node_count` that overflows the search tree size is now
  "the MaxMind DB contains invalid metadata" instead of "database tree size
  would overflow".
- `Open` and `OpenBytes` now return an `InvalidDatabaseError` for a database
  whose metadata map or metadata `description` map repeats a key. Before, such
  a database opened. For a repeated field such as `node_count` or
  `record_size`, the reader used the last value. Other readers can use the
  first value, so two readers could read the same file differently.
- `Reader.Verify()` now rejects a database whose metadata does not have a key
  that the MaxMind DB specification requires: `binary_format_major_version`,
  `binary_format_minor_version`, `build_epoch`, `database_type`, `ip_version`,
  `node_count` or `record_size`. It also rejects a value for one of these keys
  that is not encoded as the type that the specification requires, such as a
  `record_size` stored as a 32-bit unsigned integer. Before, `Verify` checked
  only the decoded values, so it could not tell a key that is not present
  from a zero value. `Open` and `OpenBytes` do not make these checks. They do
  reject a database with no `binary_format_major_version`, `ip_version` or
  `record_size`, because a key that is not present reads as zero.
- `maxminddb-gen` now rejects an `-output` path that the package build would
  not compile: a file outside the current package directory, a file without a
  `.go` extension, a `_test.go` file, a file whose name starts with `.` or
  `_`, or a file whose `GOOS` or `GOARCH` name suffix excludes it from the
  current build. Before, generation wrote the file and reported success, and
  the package silently used reflection instead of the generated decoders.
  Input files whose names start with `.` or `_` are also rejected, because
  the Go build ignores them. This breaks a command that writes the output to
  another directory, for example to compare it with the committed file. Write
  the output in the package directory and compare it with `git diff`.
- Fixed `maxminddb-gen` failing on packages that declare a name used by a
  generated local variable or parameter, such as `key`, `next`, `err` or
  `cursor`, when a field type needs that name. Generated locals now avoid
  every package-level name.
- `maxminddb-gen` now rejects a package-level declaration that shadows a Go
  builtin the generated code uses, such as a function named `clear` or `len`,
  and names the declaration in its error. Before, generation failed with an
  unclear type error, or wrote a decoder that called the package's function
  instead of the builtin.
- Reflection decoding now reads the raw struct tag with the same scanner as
  `maxminddb-gen`. Decoding into a struct now returns an error when a field
  has a malformed `maxminddb` tag, such as `maxminddb:"name` with no closing
  quote or `maxminddb"name"` with no colon. Before, reflection ignored the tag
  and used the Go field name. A `maxminddb` tag value with invalid UTF-8
  after an escaped quote is now an error. Before, reflection replaced the
  invalid bytes with U+FFFD. Invalid UTF-8 in a tag with another key that
  ends in `maxminddb`, such as `xmaxminddb`, is no longer an error.
  `maxminddb-gen` now returns an error for a `maxminddb` tag that follows a
  tag with another key that has no `:"` after the key or no closing quote,
  such as `json:name maxminddb:"name"`. This includes a `maxminddb` tag that
  is itself malformed, such as `json:name maxminddb:name`. Reflection ignores
  such a `maxminddb` tag and uses the Go field name, so a generated decoder
  would read another key than the tag names. `go vet` reports these malformed tags.
- A single-quoted name, option, or option value in a `maxminddb` tag is now an
  error when an escape in it produces invalid UTF-8, such as `'\xff'`. Before,
  reflection and `maxminddb-gen` accepted a field name that no database key
  can match.
- A single-quoted option that does not start with a letter or `_`, such as
  `'123'` or `''`, is no longer reported as "unnecessarily quoted". It is an
  unknown option, and the decoder ignores it.
- `LookupOffset` now returns a `Result` with an error for an offset outside
  the data section. Before, `Err` returned `nil` and `Found` returned `true`
  for such an offset. `Decode` and `DecodePath` now return the error from
  `Err` before decoding starts. This error is not an `InvalidDatabaseError`.
  Before, they returned an `InvalidDatabaseError` when the decoder read past
  the end of the data, and no error when a custom unmarshaler read nothing.
  `LookupOffset` still accepts the offset of a `Result` that was not found.
- `Verify` no longer decodes a large value again for each data record that
  points to it. Before, a small database with many pointers to one large
  value took seconds to verify. `Verify` still charges the value to the
  decode limits of each record that points to it. `Verify` is also faster on
  valid databases.
- `maxminddb-gen` now adds a `cgo` build constraint to its output when an
  input file imports `"C"`. Before, a build with `CGO_ENABLED=0` dropped the
  input file but kept the generated file, and failed on the undefined types.
- Reflection decoding no longer checks the size of a scalar that it skips,
  at any depth. Before, a scalar with an invalid size, such as a `uint16`
  with a size of 3 bytes, gave no error when it was the value of an unknown
  struct field, but gave an `InvalidDatabaseError` when it was inside a
  skipped map or array. Now neither case gives an error, as in generated
  decoders. The same rule now applies to the values that `DecodePath` passes
  on the way to the path, and to a value whose offset is stored in a
  `uintptr` field. Before, these two cases returned the error at every
  depth. `Reader.Verify` still rejects these values. The check before the
  allocation of a map with 512 or more entries, or of a slice with 1,024 or
  more elements, also still rejects them.
- A failed decode into a `uintptr` no longer changes the destination. Before,
  the decoder stored the offset and then returned the error.
- A failed decode of a field in an embedded pointer struct no longer leaves
  the embedded pointer that the decoder allocated for that field. The decoder
  resets the pointer to nil. This includes the error for a nil embedded
  pointer to an unexported struct. If a custom unmarshaler put another value
  in that pointer before it returned the error, that value stays. The decoder
  still resets the pointer when the unmarshaler changed only a pointer inside
  the allocated struct. It compares addresses, so it also resets a
  replacement that has the address of the allocated struct. Two values of a
  type with no size can share an address.
- Decoding into a map now returns an error when the custom unmarshaler of
  the key type leaves a key that cannot be hashed, such as a struct key with
  a byte slice in an interface field. Before, decoding panicked.
- The `Reader.Verify()` error for data that the search tree does not point
  to now shortens the text of the value when that text is more than 1,024
  bytes. The error holds the start of the text and its length. Before, the
  error held the whole text.
- Reflection decoding now rejects a database pointer at depth 512 for a
  `string` field with a `maxsize` tag, as it does for a `string` field
  without the tag.
- Fixed a panic when `Close` is called on a zero-value `Reader`.
- `Networks`, `NetworksWithin` and `Verify` now report a "cannot call ... on a
  closed database" error for a closed or zero-value `Reader`, as `Lookup`
  does. `Verify` returns the error. The `Networks` and `NetworksWithin`
  iterators yield one `Result` with the error when iteration starts, and
  `Networks` reports the error as a call to `NetworksWithin`. Before, these
  methods gave errors that looked like database corruption, such as "bounds
  check failed during tree traversal".
- Fixed the position of `mmdbdata.Decoder` after `ReadMap` or `ReadSlice`
  reads a map or slice through a pointer. When the iteration ended or the
  caller stopped it, the decoder was at the end of the pointed-to data, so the
  next read on the same `Decoder` started at the wrong offset. That read
  returned wrong data with no error, or it failed. The decoder is now after
  the pointer, as with `SkipValue`. Each range of the same iterator starts at
  the first entry and leaves the decoder at this position, unless the range
  stops at an error from malformed data. After such an error, the position of
  the decoder is not defined. It is also not defined when the caller stops a
  range early and the rest of a map or slice that no pointer led to is
  malformed.
- `mmdbdata.NormalizeUnmarshalError` messages now name the kind of the
  database value, for example "cannot unmarshal String into type uint16".
  Before, the message also named an internal type: "cannot unmarshal String
  (decoder.Kind) into type uint16". The `Value` field of the
  `UnmarshalTypeError` changes in the same way. This also changes the errors
  of `maxminddb-gen` decoders.
- In reflection decoding into a Go map, an error for a map key or for a value
  in the map now shortens a database key of more than 1,024 bytes in its
  path. The path holds the start of the key and its length. The start is at
  most 64 bytes. For a key of valid UTF-8, it ends at a character boundary.
  Before, the path held the whole key, which could be more than 2 MiB for a
  key that the payload allowance does not cover. A `maxminddb-gen` decoder
  adds no path. It still puts the whole key in its error message.
- An `UnmarshalTypeError` for a string or a byte slice of more than 1,024
  bytes now holds the start of the value and its length, in its message and
  in its `Value` field. Before, it held the whole value. This includes a
  value of a named string or byte slice type, and an error from
  `mmdbdata.NewUnmarshalTypeError`. A value that implements
  `fmt.Formatter`, `error` or `fmt.Stringer` stays whole.
- A map past the depth limit of 512 no longer calls the custom unmarshaler of
  a key with a string kind. A key that is valid and within the payload
  allowance now gets the depth error. Before, the decoder called the
  unmarshaler first, so the unmarshaler ran and its error could replace the
  depth error. A key of any other kind already got the depth error first.

## 2.9.1 - 2026-11-15

- Fixed `Networks` and `NetworksWithin` omitting IPv6 networks that share a
  data record with the record reached by IPv4 lookups.
- Fixed a panic when decoding record offsets into named `uintptr` types.
  Offset decoding also avoids temporary boxing allocations.
- Fixed decoding of a `uint64` value above `math.MaxInt64` into a signed
  integer type. The decoder stored a negative number and returned no error.
  It now returns an `UnmarshalTypeError`.
- Fixed generated decoders accepting finite values just outside the `float32`
  range. Generated decoding now matches reflection's overflow checks.
- Reflection decoding now keeps an error wrapper that a nested
  `UnmarshalMaxMindDB` or `UnmarshalMaxMindDBCursor` method returns. This
  includes the field context that `maxminddb-gen` decoders add. Before, the
  decoder dropped the wrapper, and `errors.Is` did not find an error in it.
  The error text for these cases now starts with the offset of the record and
  includes the wrapper text.
- Error paths now keep empty map keys and empty parts of a key that contains
  a slash. For example, the key `a//b` now shows as `/a//b`. Before, it
  showed as `/a/b`.
- `DecodePath` errors now have one offset and one path. Before, an error
  from a nested value had two offsets, and the second offset was always 0.
  An error from the path lookup now includes an offset.
- `Verify` errors for a value nested in a data record, or in a value after
  the metadata map, no longer show "at offset 0" before the path. The message
  already states the offset of the top-level value.
- The error path for a value in a map now shows the database key for every
  key type. Before, a key type that is not a string showed a placeholder, for
  example `<interface {} Value>` for `map[any]T`. A key type with a custom
  unmarshaler showed the text that the unmarshaler stored.

## 2.9.0 - 2026-10-31

- Improved lookup and decoding performance:
  - Reduced IPv6 search-tree traversal overhead.
  - Reduced integer, database pointer, and map key decoding overhead.
  - Reduced reflection overhead when decoding records into structs.
  - Reduced reflection overhead for scalar values read through database
    pointers or decoded into Go pointer fields.
  - Reduced slice decoding overhead and temporary allocations when growing or
    shrinking slices.
  - Reduced struct field matching and access overhead, including scalar fields
    in embedded structs.
- Reflection decoding now enforces the 512-level depth limit for scalar values,
  including in `DecodePath`. Some scalar values at depth 513 were previously
  accepted.

## 2.8.0 - 2026-10-11

- String caching now uses buckets to improve concurrent decoding. On 64-bit
  systems, the table grows from 64 KiB to 72 KiB and is allocated only when an
  eligible string is decoded. Entry capacity grows from 4,096 to 7,168, which
  can also increase retained string memory. Pull request by James Ranson.
  GitHub #252.
- Standalone `mmdbdata.NewDecoder` calls now default to no string cache.
  This reduces setup cost for short-lived decoders. Use the new
  `mmdbdata.WithStringCache()` option for repeated reads through a retained
  decoder or its cursors. Without the option, repeated string reads can
  allocate more and run slower. Cursors supplied by a `Reader` continue to
  share its caching policy.
- Added `mmdbdata.Decoder.CursorAt(offset)` to read independent records from
  one buffer without changing the decoder's position. The cursors share its
  string cache and can be read concurrently while the buffer remains valid
  and unchanged.
- Reduced `maxminddb-gen` generation and test time by reusing loaded dependencies
  during output validation, avoiding duplicate syntax work, and omitting unused
  parser metadata. Full type checking and generated-output validation remain
  enabled. Validation normalizes paths from package loaders to avoid false
  duplicate declarations. GitHub #256.
- Reduced reflection decoding overhead for string struct fields, including
  fields read through database pointers, while retaining existing validation
  and custom unmarshaling behavior.
- Shared string-cache handling between map keys and decoded string values.
- Fixed `Reader.Verify()` accepting invalid UTF-8 values overwritten by
  duplicate map keys. Verification now checks every encoded string in the data
  and metadata sections, including overwritten values.
- Fixed `maxminddb-gen` rejecting fields that use type aliases of supported
  types, including aliases in nested containers.
- Fixed `maxminddb-gen` panicking when a byte slice or its elements use an
  imported type alias.
- Fixed `maxminddb-gen` emitting inaccessible type names for imported container
  aliases with private element or map key types. Generated helpers infer those
  types while retaining allocation, overflow, and size checks.
- Fixed `maxminddb-gen` emitting private byte aliases in constraints for nested
  byte slice aliases.
- Fixed `maxminddb-gen` emitting inaccessible types for imported aliases whose
  generic arguments contain private types, fields, or methods.

## 2.7.0 - 2026-09-29

- Go 1.26 or later is now required. CI now tests Go 1.26 and 1.27.
- Fixed `Reader.Verify()` rejecting a search-tree record that points to a value
  nested in another data record. The MaxMind DB spec permits this, and
  mmdbwriter can write such databases. GitHub #250.
- Decoding now rejects extended type bytes 0 and 250 through 255, which the
  MaxMind DB spec does not define. Before, they decoded as other types. For
  example, `0x00 0xfb` decoded as a string.
- `Reader.Verify()` now rejects a data pointer that points into the middle of a
  field.
- `Reader.Verify()` now also checks the metadata section. Its pointers must
  point to the start of a field, and all data after the metadata map must be
  valid values.

## 2.6.0 - 2026-09-07

- Fixed a denial-of-service issue where a crafted database could use repeated
  pointers to cause excessive CPU and memory use during reflection decoding.
  The decoder now limits decoding work and decoded payload size.
- Made search-tree verification visit shared subtrees only once, bounding work
  while still rejecting cycles and overlong paths.
- Added the `maxsize:N` struct-tag option to limit maps, arrays, strings, and
  bytes in reflection and generated decoders, plus bounded cursor reads.
  Field names containing commas must now be single-quoted.
- Made generated decoders reject duplicate recognized map keys.
- Added `mmdbdata.Cursor.Offset()` to retrieve a value's resolved control-byte
  offset for caching within a database. It returns an error when resolution
  fails; the legacy `Decoder.Offset()` retains its original-offset fallback.
- Improved performance:
  - Reduced 28-bit search-tree lookup overhead with single-word node reads.
  - Extended bounded cursor string fast paths to wider data pointers.
  - Avoided repeated reflection dispatch for pointer-backed strings.
  - Inlined compact header reads when skipping values during budgeted decoding.
  - Avoided repeated type dispatch for unsigned integers decoded into `any`.
  - Cached validated struct-field matches to speed up repeated decoding.

## 2.5.0 - 2026-08-08

- Deprecated the legacy `mmdbdata.Unmarshaler` callback,
  `UnmarshalMaxMindDB(*mmdbdata.Decoder) error`. It remains supported throughout
  v2, but new handwritten decoders should implement
  `mmdbdata.CursorUnmarshaler` so nested decoding can return a proven successor
  without rescanning the value. When a type implements both interfaces, the
  cursor callback takes precedence. Removal is planned for v3. GitHub #224.
  Legacy callbacks must not retain the supplied decoder or its iterators after
  returning; decoder instances may now be pooled and reused.
- Added the optional `maxminddb-gen` command for reproducible generation of
  reflection-free decoders for application-owned types, together with cursor
  primitives that avoid rescanning completely consumed containers and a
  pool-free cursor unmarshaling interface whose opaque successor supports
  single-pass nested custom decoding. The command discovers exported structs in
  its input source file and writes a matching
  `<source>_maxminddb.go` file by default while preserving build constraints and
  recognized filename build suffixes. Generated struct decoders use lightweight
  counted map traversal and compact pointer-string fast paths. Output-path
  migrations ignore superseded generated methods while analyzing replacements,
  MaxMind tag validation remains isolated from unrelated tags, and output
  replacement requires an exact generated ownership marker.
- Fixed valid four-byte data pointers whose ignored high address bits produce
  control values 29 through 31 so they are not misread as extended value sizes.
- Fixed the string cache so overlapping string encodings that share a payload
  offset remain distinct and cannot return the wrong cached string or map key.
- Fixed nested struct fields containing a non-map value so decoding reports the
  correct type error at the field offset instead of retrying from the record
  root.
- Reduced IPv4 and IPv6 lookup time for databases with 28-bit search-tree
  records.
- Reduced allocations when recurring decoded strings share a primary cache
  slot.
- Reduced struct decoding time by using compact field-name fingerprints before
  falling back to full string hashing.
- Rejected impossible or malformed large container sizes before allocating
  destination maps and slices, while reducing preflight overhead for common
  strings and booleans and avoiding preflight when caller-provided slice
  capacity already prevents an allocation.
- Kept readers reachable through memory-mapped lookup, decode, and iteration
  operations so runtime cleanup cannot unmap active data.
- Reduced opening memory by decoding metadata without a string cache and added
  `DisableStringCache` for readers that favor lower memory over repeated-decode
  allocation savings.
- Released decoder-owned data and cache references when a reader is closed.
- Rejected invalid `netip.Addr` lookup values.
- Made verification reject invalid UTF-8 strings and made empty-value filtering
  reject pointer-to-pointer records consistently with other decoder paths.
- Corrected cold-cache and concurrent-lookup benchmarks so they measure steady
  cache misses and lookup work rather than warm caches and goroutine setup.

## 2.4.1 - 2026-06-28

- Fixed `Result.Decode` and `Result.DecodePath` after `Reader.Close` so stale
  results return closed-database errors instead of reading invalidated data.
- Fixed `Networks` and `NetworksWithin` with `SkipEmptyValues` so malformed
  pointer cycles return an error instead of looping indefinitely.
- Fixed top-level `Decode` validation so nil and non-pointer values are rejected
  consistently before custom `Unmarshaler` dispatch.
- Fixed `ReadMap` and `ReadSlice` iterator cleanup so callers that stop
  iteration early can continue decoding from the correct next value.
- Fixed an oversized data-pointer bounds check so malformed databases return an
  offset error instead of risking a panic on 32-bit builds.
- Fixed migration and README examples to reference the public `mmdbdata.Decoder`
  type for custom unmarshaling.

## 2.4.0 - 2026-06-06

- Reduced reflection decoding time and memory allocations. A city-lookup benchmark
  decoding a geoip2-style result allocates 20% fewer bytes (saving 48 B/op) and
  2 fewer heap allocations per lookup when utilizing pointer-heavy destination
  structures.
- Optimized map key decoding by adding a fast path for pointer keys, improving
  general lookup throughput by 2.7% to 6.4%.
- Optimized tree traversal for IPv6 lookups, resulting in an ~8.8% speedup.
- Fixed pointer-to-pointer chains in malformed database data so decoder entry
  points reject them consistently instead of following invalid chains.
- Reduced memory mapping overhead and system allocations when invoking `OpenBytes`
  and `NetworksWithin`.
- Cleaned up, simplified, and deduplicated internal decoder and reader structures,
  removing deprecated type assertion workarounds and unused helper functions.

## 2.3.0 - 2026-05-17

- This module now targets Go 1.25+.
- Reduced reflection decoding time and heap allocations on the hot path. A
  city-lookup benchmark decoding a geoip2-style result runs about 15% faster
  and allocates about 39% fewer bytes per lookup compared to 2.2.0.
- Specialized the IPv4 search-tree walk for 24-, 28-, and 32-bit record
  sizes to skip the IPv6 prefix when looking up IPv4 addresses.
- Decoding into a non-nil slice with sufficient capacity now reuses the
  caller's backing array instead of allocating a fresh slice, matching
  `encoding/json` semantics. Callers that share slice headers across
  `Decode` calls should be aware that the backing memory is now mutated.
- Reduced contention under concurrent lookups by switching the internal string
  cache to a lock-free design.

## 2.2.0 - 2026-04-26

- Improved reflection decoding performance by skipping `Unmarshaler` checks for
  destination types that cannot implement the interface.
- Fixed verifier search-tree size arithmetic to match the reader's safe
  multiplication order instead of using an overflow-prone equivalent formula.
- Fixed unsigned bounds checks in search-tree node reads and traversal so very
  short malformed buffers return errors instead of underflowing the bounds
  calculation.
- Fixed the reflection decoder so pointer fields are not allocated when
  decoding fails with a type mismatch.
- Fixed `Result.Prefix()` to use the reader's measured IPv4 subtree depth
  instead of assuming IPv4 records always start at bit 96 in IPv6 databases.
- Fixed reflection decoding of negative `int32` values into unsigned Go fields
  so it now returns a type error instead of wrapping them to large integers.
- Fixed lookups that followed malformed search-tree pointers past the data
  section so they now fail during `Lookup` instead of surfacing a deferred
  decode error.
- An error is returned when a `maxminddb` struct tag is clearly invalid (non
  UTF-8) instead of silently ignoring validation failures.
- Increased internal string cache size to 4096 entries to reduce cache thrashing
  and improve concurrent performance.

## 2.1.1 - 2025-11-26

- Fixed `runtime.AddCleanup` misuse that prevented the memory-mapped file from
  being unmapped when the `Reader` was garbage collected.

## 2.1.0 - 2025-11-04

- Updated `Offset` method on `Decoder` to return the resolved data offset
  when positioned at a pointer. This makes more useful for caching values,
  which is its stated purpose.

## 2.0.0 - 2025-10-18

- BREAKING CHANGE: Removed deprecated `FromBytes`. Use `OpenBytes` instead.
- Fixed verifier metadata error message to require a non-empty map for the
  database description. GitHub #187.
- Introduces the v2 API with `Reader.Lookup(ip).Decode(...)`, `netip.Addr`
  support, custom decoder interfaces, and richer error reporting.
- See MIGRATION.md for guidance on upgrading projects from v1 to v2.

## 2.0.0-beta.10 - 2025-08-23

- Replaced `runtime.SetFinalizer` with `runtime.AddCleanup` for resource
  cleanup in Go 1.24+. This provides more reliable finalization behavior and
  better garbage collection performance.

## 2.0.0-beta.9 - 2025-08-23

- **SECURITY**: Fixed integer overflow vulnerability in search tree size
  calculation that could potentially allow malformed databases to trigger
  security issues.
- **SECURITY**: Enhanced bounds checking in tree traversal functions to return
  proper errors instead of silent failures when encountering malformed
  databases.
- Added validation for invalid prefixes in `NetworksWithin` to prevent
  unexpected behavior with malformed input.
- Added `SkipEmptyValues()` option for `Networks` and `NetworksWithin` to skip
  networks whose data is an empty map or empty array. This is useful for
  databases that store empty maps or arrays for records without meaningful
  data. GitHub #172.
- Optimized custom unmarshaler type assertion to use Go 1.25's
  `reflect.TypeAssert` when available, reducing allocations in reflection code
  paths.
- Improved memory mapping implementation by using `SyscallConn()` instead of
  `Fd()` to avoid side effects and prepare for Go 1.25+ Windows I/O
  enhancements. Pull request by database64128. GitHub #179.
- Added `OpenBytes` function for better API discoverability and consistency
  with `Open()`. `FromBytes` is now deprecated and will be removed in a future
  version.

## 2.0.0-beta.8 - 2025-07-15

- Fixed "no next offset available" error that occurred when using custom
  unmarshalers that decode container types (maps, slices) in struct fields.
  The reflection decoder now correctly calculates field positions when
  advancing to the next field after custom unmarshaling.

## 2.0.0-beta.7 - 2025-07-07

- Update capitalization of "uint" in `ReadUInt*` to match `KindUint*` as well
  as the Go standard library.

## 2.0.0-beta.6 - 2025-07-07

- Invalid release with no code changes.

## 2.0.0-beta.5 - 2025-07-06

- Added `Offset()` method to `Decoder` to get the current database offset. This
  enables custom unmarshalers to implement caching for improved performance when
  loading databases with duplicate data structures.
- Fixed infinite recursion in pointer-to-pointer data structures, which are
  invalid per the MaxMind DB specification.

## 2.0.0-beta.4 - 2025-07-05

- **BREAKING CHANGE**: Removed experimental `deserializer` interface and
  supporting code. Applications using this interface should migrate to the
  `Unmarshaler` interface by implementing `UnmarshalMaxMindDB(d *Decoder) error`
  instead.
- `Open` and `FromBytes` now accept options.
- **BREAKING CHANGE**: `IncludeNetworksWithoutData` and `IncludeAliasedNetworks`
  now return a `NetworksOption` rather than being one themselves. These must now
  be called as functions: `Networks(IncludeAliasedNetworks())` instead of
  `Networks(IncludeAliasedNetworks)`. This was done to improve the documentation
  organization.
- Added `Unmarshaler` interface to allow custom decoding implementations for
  performance-critical applications. Types implementing
  `UnmarshalMaxMindDB(d *Decoder) error` will automatically use custom decoding
  logic instead of reflection, following the same pattern as
  `json.Unmarshaler`.
- Added public `Decoder` type and `Kind` constants in `mmdbdata` package for
  manual decoding. `Decoder` provides methods like `ReadMap()`, `ReadSlice()`,
  `ReadString()`, `ReadUInt32()`, `PeekKind()`, etc. `Kind` type includes
  helper methods `String()`, `IsContainer()`, and `IsScalar()` for type
  introspection. The main `maxminddb` package re-exports these types for
  backward compatibility. `NewDecoder()` supports an options pattern for
  future extensibility.
- Enhanced `UnmarshalMaxMindDB` to work with nested struct fields, slice
  elements, and map values. The custom unmarshaler is now called recursively
  for any type that implements the `Unmarshaler` interface, similar to
  `encoding/json`.
- Improved error messages to include byte offset information and, for the
  reflection-based API, path information for nested structures using JSON
  Pointer format. For example, errors may now show "at offset 1234, path
  /city/names/en" or "at offset 1234, path /list/0/name" instead of just the
  underlying error message.
- **PERFORMANCE**: Added string interning optimization that reduces allocations
  while maintaining thread safety. Reduces allocation count from 33 to 10 per
  operation in downstream libraries. Uses a fixed 512-entry cache with per-entry
  mutexes for bounded memory usage (~8KB) while minimizing lock contention.

## 2.0.0-beta.3 - 2025-02-16

- `Open` will now fall back to loading the database in memory if the
  file-system does not support `mmap`. Pull request by database64128. GitHub
  #163.
- Made significant improvements to the Windows memory-map handling. GitHub
  #162.
- Fix an integer overflow on large databases when using a 32-bit architecture.
  See ipinfo/mmdbctl#33.

## 2.0.0-beta.2 - 2024-11-14

- Allow negative indexes for arrays when using `DecodePath`. #152
- Add `IncludeNetworksWithoutData` option for `Networks` and `NetworksWithin`.
  #155 and #156

## 2.0.0-beta.1 - 2024-08-18

This is the first beta of the v2 releases. Go 1.23 is required. I don't expect
to do a final release until Go 1.24 is available. See #141 for the v2 roadmap.

Notable changes:

- `(*Reader).Lookup` now takes only the IP address and returns a `Result`.
  `Lookup(ip, &rec)` would now become `Lookup(ip).Decode(&rec)`.
- `(*Reader).LookupNetwork` has been removed. To get the network for a result,
  use `(Result).Prefix()`.
- `(*Reader).LookupOffset` now _takes_ an offset and returns a `Result`.
  `Result` has an `Offset()` method that returns the offset value.
  `(*Reader).Decode` has been removed.
- Use of `net.IP` and `*net.IPNet` have been replaced with `netip.Addr` and
  `netip.Prefix`.
- You may now decode a particular path within a database record using
  `(Result).DecodePath`. For instance, to decode just the country code in
  GeoLite2 Country to a string called `code`, you might do something like
  `Lookup(ip).DecodePath(&code, "country", "iso_code")`. Strings should be used
  for map keys and ints for array indexes.
- `(*Reader).Networks` and `(*Reader).NetworksWithin` now return a Go 1.23
  iterator of `Result` values. Aliased networks are now skipped by default. If
  you wish to include them, use the `IncludeAliasedNetworks` option.

## 1.13.1 - 2024-06-28

- Return the `*net.IPNet` in canonical form when using `NetworksWithin` to look
  up a network more specific than the one in the database. Previously, the `IP`
  field on the `*net.IPNet` would be set to the IP from the lookup network
  rather than the first IP of the network.
- `NetworksWithin` will now correctly handle an `*net.IPNet` parameter that is
  not in canonical form. This issue would only occur if the `*net.IPNet` was
  manually constructed, as `net.ParseCIDR` returns the value in canonical form
  even if the input string is not.

## 1.13.0 - 2024-06-03

- Go 1.21 or greater is now required.
- The error messages when decoding have been improved. #119

## 1.12.0 - 2023-08-01

- The `wasi` target is now built without memory-mapping support. Pull request
  by Alex Kashintsev. GitHub #114.
- When decoding to a map of non-scalar, non-interface types such as a
  `map[string]map[string]any`, the decoder failed to zero out the value for the
  map elements, which could result in incorrect decoding. Reported by JT Olio.
  GitHub #115.

## 1.11.0 - 2023-06-18

- `wasm` and `wasip1` targets are now built without memory-mapping support.
  Pull request by Randy Reddig. GitHub #110.

**Full Changelog**:
https://github.com/oschwald/maxminddb-golang/compare/v1.10.0...v1.11.0

## 1.10.0 - 2022-08-07

- Set Go version in go.mod file to 1.18.

## 1.9.0 - 2022-03-26

- Set the minimum Go version in the go.mod file to 1.17.
- Updated dependencies.
- Minor performance improvements to the custom deserializer feature added in
  1.8.0.

## 1.8.0 - 2020-11-23

- Added `maxminddb.SkipAliasedNetworks` option to `Networks` and
  `NetworksWithin` methods. When set, this option will cause the iterator to
  skip networks that are aliases of the IPv4 tree.
- Added experimental custom deserializer support. This allows much more control
  over the deserialization. The API is subject to change and you should use at
  your own risk.

## 1.7.0 - 2020-06-13

- Add `NetworksWithin` method. This returns an iterator that traverses all
  networks in the database that are contained in the given network. Pull
  request by Olaf Alders. GitHub #65.

## 1.6.0 - 2019-12-25

- This module now uses Go modules. Requested by Matthew Rothenberg. GitHub #49.
- Plan 9 is now supported. Pull request by Jacob Moody. GitHub #61.
- Documentation fixes. Pull request by Olaf Alders. GitHub #62.
- Thread-safety is now mentioned in the documentation. Requested by Ken
  Sedgwick. GitHub #39.
- Fix off-by-one error in file offset safety check. Reported by Will Storey.
  GitHub #63.

## 1.5.0 - 2019-09-11

- Drop support for Go 1.7 and 1.8.
- Minor performance improvements.

## 1.4.0 - 2019-08-28

- Add the method `LookupNetwork`. This returns the network that the record
  belongs to as well as a boolean indicating whether there was a record for the
  IP address in the database. GitHub #59.
- Improve performance.

## 1.3.1 - 2019-08-28

- Fix issue with the finalizer running too early on Go 1.12 when using the
  Verify method. Reported by Robert-André Mauchin. GitHub #55.
- Remove unnecessary call to reflect.ValueOf. PR by SenseyeDeveloper. GitHub
  #53.

## 1.3.0 - 2018-02-25

- The methods on the `maxminddb.Reader` struct now return an error if called on
  a closed database reader. Previously, this could cause a segmentation
  violation when using a memory-mapped file.
- The `Close` method on the `maxminddb.Reader` struct now sets the underlying
  buffer to nil, even when using `FromBytes` or `Open` on Google App Engine.
- No longer uses constants from `syscall`

## 1.2.1 - 2018-01-03

- Fix incorrect index being used when decoding into anonymous struct fields. PR
  #42 by Andy Bursavich.

## 1.2.0 - 2017-05-05

- The database decoder now does bound checking when decoding data from the
  database. This is to help ensure that the reader does not panic when given a
  corrupt database to decode. Closes #37.
- The reader will now return an error on a data structure with a depth greater
  than 512. This is done to prevent the possibility of a stack overflow on a
  cyclic data structure in a corrupt database. This matches the maximum depth
  allowed by `libmaxminddb`. All MaxMind databases currently have a depth of
  less than five.

## 1.1.0 - 2016-12-31

- Added appengine build tag for Windows. When enabled, memory-mapping will be
  disabled in the Windows build as it is for the non-Windows build. Pull
  request #35 by Ingo Oeser.
- SetFinalizer is now used to unmap files if the user fails to close the
  reader. Using `r.Close()` is still recommended for most use cases.
- Previously, an unsafe conversion between `[]byte` and string was used to
  avoid unnecessary allocations when decoding struct keys. The decoder now
  relies on a compiler optimization on `string([]byte)` map lookups to achieve
  this rather than using `unsafe`.

## 1.0.0 - 2016-11-09

New release for those using tagged releases.
