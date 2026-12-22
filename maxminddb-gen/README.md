# maxminddb-gen

`maxminddb-gen` generates decoding methods for the structs of your package, so
that `maxminddb-golang` decodes them without reflection. It is part of the
`maxminddb-golang` module and has the same version. Generation is optional. A
type with no generated or handwritten method uses reflection decoding.

## Getting started

Add the generator to your module as a tool:

```sh
go get -tool github.com/oschwald/maxminddb-golang/v2/maxminddb-gen
```

`go.mod` then pins the module and declares the tool:

```go
require github.com/oschwald/maxminddb-golang/v2 v2.10.1

tool github.com/oschwald/maxminddb-golang/v2/maxminddb-gen
```

Add a directive to the file that declares the types, for example `models.go`:

```go
package models

//go:generate go tool maxminddb-gen $GOFILE

type Subdivision struct {
	ISOCode string `maxminddb:"iso_code"`
}

type City struct {
	Subdivisions []Subdivision `maxminddb:"subdivisions,maxsize:32"`
}
```

Then generate and test:

```sh
go generate ./...
go mod tidy
go test ./...
```

This writes `models_maxminddb.go`. Commit it with `go.mod` and `go.sum`.

To check in CI that the committed file is current, run `go generate ./...`
and fail if `git status --porcelain --untracked-files=all` prints a change.

## Choosing types

The command generates methods for every exported, named struct that an input
file declares. It skips unexported structs, aliases and types that are not
structs. Generation fails when no struct is left.

Each struct gets `UnmarshalMaxMindDBCursor` and, in all of v2, the deprecated
`UnmarshalMaxMindDB`. A struct that already has a handwritten version of
either method is skipped with a message. The command does not add methods to
types of another package.

To exclude an exported struct that is not a record type, name it in a
directive:

```go
//maxminddb:ignore ServerConfig InternalRecord
```

An unknown name is an error.

## Output files and build constraints

The output name comes from the input name. `models.go` gives
`models_maxminddb.go`. A build suffix stays at the end, so `models_linux.go`
gives `models_maxminddb_linux.go`.

The generated file gets the build constraints of the input file. An input
that imports `"C"` adds a `cgo` constraint, because the Go build compiles such
a file only when cgo is enabled. Generation loads the package with the current
`GOOS`, `GOARCH` and build tags, so that environment must select every input
file. The name of an input file cannot start with `.` or `_`.

Use `-output` to set another name. The output must be a `.go` file in the
current package directory that the current build compiles. It cannot end in
`_test.go`, start with `.` or `_`, or have a `GOOS` or `GOARCH` suffix that
the current environment does not select. With `-output`, you can pass more
than one input file. The output then gets the constraints of all of them,
joined with `&&`.

The generator ignores existing `maxminddb-gen` files when it reads the
package, so the order of the directives does not change the result. When you
change an output path, delete the old generated file. Two files would declare
the same methods.

The command replaces the whole output file and writes no timestamp or local
path. It does not overwrite a file that lacks its generated-file header.
`go tool maxminddb-gen -version` prints the module version, or `devel` for a
local build with no version.

## Supported fields

The generator supports:

- structs with exported, non-embedded fields and `maxminddb` tags
- `bool`, `string`, `[]byte`, `float32`, and `float64`
- signed and unsigned integers up to 64 bits, except `uintptr`, with overflow
  checks
- named types whose underlying type is a supported scalar
- pointers to any supported type
- slices of supported values
- maps with string or named-string keys and supported values
- named structs declared in the same package. A struct type written inline
  in a field is not supported.
- types that implement `mmdbdata.CursorUnmarshaler` or the deprecated
  `mmdbdata.Unmarshaler`. The cursor method is used when a type has both.

Fields can use type aliases of the supported types. A named-string map key can
implement either interface. Its method gets the key from the database.

A field uses its Go name as the key unless a `maxminddb` tag gives another
one. `maxminddb:"-"` makes the generator ignore a non-embedded field. Options
follow the name, separated by commas. Quote a name that contains a comma, as
in `maxminddb:"'city,name'"`.

The `maxsize:N` option returns an error for a map or array with more than `N`
entries, or a string or bytes value with more than `N` bytes. The check comes
before the field is allocated or changed. A `[]byte` field accepts bytes and
an array, and the limit applies to both. For a field with a custom
unmarshaler, the check covers maps, arrays, strings and bytes, and it comes
before the method call. Reflection decoding applies the option in the same
way.

Unknown options are ignored, so that later versions can add options. A
spelling that differs from `maxsize` only in case or `_`, such as `max_size`
or `MAXSIZE`, is an error. An unknown option that does not start with a
letter or `_` must be in single quotes, such as `'123'`.

The generator rejects embedded fields, also with `maxminddb:"-"`. It also
rejects generic structs, recursive types, interfaces, unsupported map keys,
arrays, complex numbers, channels, functions, unsafe pointers and struct
types of another package that have no custom unmarshaler. Each error has the
source position and the field name.

## Reusing destinations

A field or a map key that the record does not have keeps its value. To start
empty, decode into a new value.

Generated code reuses slices, maps and pointers where it can, as reflection
decoding does. One case differs: for a `[]byte` field that reads MMDB bytes,
generated code can write into the backing array that the field already has,
and reflection allocates a new slice. If another slice shares that array and
must keep its contents, set the field to nil before decoding. Clearing or
reslicing the field does not detach it from the array.

## Untrusted databases

Generated decoders apply each `maxsize` option and reject a record that
repeats the key of a struct field. In a Go map, the last value for a repeated
key wins. They skip unknown keys without following pointers.

Generated decoders do not have the per-record limits of reflection decoding.
Put `maxsize` on the fields that could otherwise grow without limit, and call
`Reader.Verify` on a database that you do not trust before you decode from
it. The documentation of
[`mmdbdata.Cursor`](https://pkg.go.dev/github.com/oschwald/maxminddb-golang/v2/mmdbdata#Cursor)
has the limits that cursors apply to large maps and arrays.
