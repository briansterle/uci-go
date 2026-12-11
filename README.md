# uci-go

`ucigen` generates Go types for a chosen set of [UCI](https://github.com/open-arsenal/uci) messages (a UCI Message Set) from the UCI XSD schema.

UCI, the Universal Command and Control (C2) Interface, is a government-owned messaging standard for mission-level machine-to-machine C2. The standard and schema are published by [Open Arsenal](https://github.com/open-arsenal/uci); see [Attribution](#attribution).

- Emits only the types the chosen messages need, e.g. 569 of 5,570 types for `Entity,PositionReport,OpZone`
- Handles polymorphic elements (PETs and other abstract types) through `xsi:type`
- Generates `Validate()` for enums, patterns, lengths, numeric ranges, list bounds and choices
- Checks the schema against the USSDS profile and fails with the CERT number on constructs it cannot generate
- Uses only the Go standard library, in both the tool and the generated code

## Install

```sh
go install github.com/briansterle/uci-go/cmd/ucigen@latest
```

Requires Go 1.24+.

## Getting the schema

`ucigen` reads the official UCI schema release zip directly. This repository pins [open-arsenal/uci](https://github.com/open-arsenal/uci) as a submodule:

```sh
git clone --recurse-submodules --shallow-submodules https://github.com/briansterle/uci-go.git
# or, in an existing clone:
git submodule update --init
```

Moving to a newer UCI release means running `git submodule update --remote`. You can also point `-schema` at your own copy of the zip or at its unpacked XSDs.

## Usage

```sh
SCHEMA="third_party/uci/UCI Release Documentation - UCI Schema/03_UCI-STD-002_Rev6_UCI_Schema_v2_6-CDRL.zip"

# Generate a package
ucigen gen -schema "$SCHEMA" -messages Entity,PositionReport,OpZone -out ./internal/uci

# Find message names and the size of their type closure
ucigen list -schema "$SCHEMA" -match OpZone

# Write a schema-valid sample instance
ucigen sample -schema "$SCHEMA" -message PositionReport -variant 1
```

### `gen` flags

| Flag | Meaning |
|---|---|
| `-schema` | XSD file, directory of XSDs, or schema release `.zip`; repeatable |
| `-I` | Directory or `.zip` searched by file name for `xs:include` targets; repeatable |
| `-messages` | Comma-separated message names; repeatable |
| `-messages-file` | File of message names, `#` comments allowed |
| `-all` | Every message in the schema |
| `-pairs` | Add the partner message of Command-2, ActionRequest-2 and DataRequest-2 patterns |
| `-out` | Output directory (required) |
| `-pkg` | Package name; defaults to the base name of `-out` |
| `-docs` | Doc comments from schema annotations: `full` (default), `compact` or `none`; `true` and `false` also work |
| `-validate` | `full` (default) or `none`, which omits `Validate()` and `validate.go` |
| `-max-enum-consts` | Omit the constants of enums with more values than this; default `-1` keeps all |
| `-float-format` | `default` (Go's `%g`) or `plain`, which writes no exponents and writes infinities as `INF` |
| `-exclude-types` | Glob patterns of complex types to prune; repeatable |
| `-prune-file` | File of `-exclude-types` patterns, `#` comments allowed |
| `-index` | Write `TYPES.txt`, a one-line-per-field index of the package |
| `-codec` | Generate `codec.go`, the fast XML encoder and decoder; default `true` |
| `-preset` | `llm` sets `-docs=none -max-enum-consts=40 -index` unless those flags are given |

Keep the message list in a file and regenerate the whole package when it changes. Types are shared across messages, so separate runs into the same package would collide.

```sh
# messages.txt
Entity
PositionReport
OpZone
TaskCommand   # with -pairs this adds TaskCommandStatus
```

```go
//go:generate ucigen gen -schema ../../schema -messages-file messages.txt -pairs -out .
```

### Program extension schemas

Extension message sets and the UCI templates include the base schema by relative path (`../UCI_Schema_v2_6_0/...`). When that path does not exist, `-I` resolves the include by file name. Load one template at a time, because every template declares the same `MsgName*` types.

```sh
ucigen gen -schema my_extensions.xsd -I "$SCHEMA" -messages MyNewCommand -pairs -out ./uci
```

Derived types in extension files join polymorphic slots automatically.

### Smaller output

A few messages can pull in hundreds of types. For `OpZone,Entity` on UCI 2.6 the default output is 22,400 lines of Go. These options shrink it, for example to keep the package within an LLM's context:

```sh
# Rank the types whose exclusion removes the most of the closure
ucigen list -schema "$SCHEMA" -messages OpZone,Entity -closure-breakdown

# Lean package: no docs, capped enum constants, TYPES.txt, pruned subtrees
ucigen gen -schema "$SCHEMA" -messages OpZone,Entity -preset=llm -prune-file prune.txt -out ./uci
```

Measured on `OpZone,Entity` (UCI 2.6, 560 types):

| Flags | `messages.go` + `types.go` + `simple.go` | All `.go` |
|---|---|---|
| defaults | 10,615 lines, 514 KB | 22,439 lines, 988 KB |
| `-docs=compact` | 6,203 lines, 342 KB | 15,487 lines, 812 KB |
| `-preset=llm` | 4,392 lines, 162 KB | 11,708 lines, 401 KB |
| `-preset=llm -validate=none` | 4,392 lines, 162 KB | 4,663 lines, 171 KB |
| `-preset=llm -validate=none` + 11 prune patterns (360 types) | 2,213 lines, 82 KB | 2,520 lines, 91 KB |

Validation code, the XML codec and large code lists sit in their own files. A harness can hide them from a model and still show it the types:

```
# .aiignore, or your harness's equivalent
**/uci/codec.go
**/uci/validate.go
**/uci/codelists.go
```

`codec.go` is the largest of the three, about 1.5x the size of the type files. `-codec=false` omits it and falls back to `encoding/xml`, for tools that cannot exclude files.

Pruning replaces a field's generated type with `RawXML`, which keeps the element's attributes and content. A decoded message re-encodes with the same elements, text and `xsi:type`s, so pruning loses no data, but the pruned content is untyped. Only optional fields and choice branches can be pruned. `gen` fails if a pattern hits a required field, or matches no complex type in the closure.

## Generated package

| File | Contents |
|---|---|
| `messages.go` | One root type per message, `Namespace`, `SchemaVersion` |
| `types.go` | Structs for complex types, with `Validate()` |
| `simple.go` | Named simple types, enum constants, facet checks |
| `codelists.go` | Constants of enums with more than 50 values, such as country codes |
| `validate.go` | `Validate()` methods, enum value tables, `ValidationError` and helpers |
| `codec.go` | Generated XML encoder and decoder: `EncodeMessage`, `AppendMessage`, their `Indent` variants, and the decoder behind `DecodeMessage` |
| `poly.go` | Interfaces and the `xsi:type` registry for polymorphic slots |
| `runtime.go` | `DecodeMessage`, `Poly`, `Ptr`, `RawXML` and helpers |
| `TYPES.txt` | With `-index`: every struct and its fields, one line each |

### Mapping

| XSD | Go |
|---|---|
| Message element `Entity` | `type Entity struct { XMLName; EntityMT }` |
| `complexType` + `sequence` | struct, fields in schema order; a tag only when the Go name differs |
| `complexContent/extension` | base struct embedded first |
| `choice` | struct of pointer fields; `Validate()` requires exactly one |
| Abstract type used as element type | `Poly[XValue]`, typed by `xsi:type` |
| Enum `simpleType` | `type XEnum string` + `XEnum_VALUE` constants; enums with equal value sets share one sorted lookup table |
| Other `simpleType` | named type over the base; facets in `Validate()` |
| `minOccurs="0"` | pointer |
| `maxOccurs > 1` | slice |
| `xs:dateTime`, `xs:time`, `xs:duration` | named string types checked by pattern |
| `xs:hexBinary` | `[]byte` with hex text encoding |
| Element `default` | named type `Owner_Field`; an empty element decodes as the default, an absent one stays absent |
| `xs:whiteSpace` | applied on decode and before facet checks |
| Pruned field | `RawXML` |
| `xs:double`, `xs:float` element with `-float-format=plain` | `Double`, `Float` |

Element defaults, `xs:whiteSpace` and direct `xs:string` elements are accepted, although the USSDS does not allow them.

### Example

```go
id := uci.SystemID_Type{ID_Type: uci.ID_Type{UUID: "6ba7b810-9dad-41d1-80b4-00c04fd430c8"}}

msg := &uci.PositionReport{}
msg.SecurityInformation = uci.SecurityInformationType{
	Classification: uci.ClassificationEnum_U,
	OwnerProducer: []uci.OwnerProducerChoiceType{
		{GovernmentIdentifier: uci.Ptr(uci.OwnerProducerEnum_USA)},
	},
}
msg.MessageHeader = uci.HeaderType{
	SystemID: id, Timestamp: "2026-12-01T12:00:00Z",
	SchemaVersion: "002.6.0", Mode: uci.MessageModeEnum_LIVE,
}
msg.MessageData = uci.PositionReportMDT{
	SystemID: id, Source: uci.SystemSourceEnum_ACTUAL,
	CurrentOperatingDomain: uci.EnvironmentEnum_AIR,
	InertialState: uci.InertialStateType{Position: uci.Point4D_Type{
		Latitude: 0.5934119, Longitude: -2.0420352, Altitude: 9144,
		Timestamp: "2026-12-01T12:00:00Z",
	}},
}
if err := msg.Validate(); err != nil {
	return err // e.g. "PositionReport.MessageData.SystemID.UUID: ... does not match ..."
}
data, err := xml.Marshal(msg)
```

`uci.EncodeMessage(msg)` returns the same bytes as `xml.Marshal(msg)`, about 10x faster. `uci.AppendMessage(buf, msg)` appends to a buffer you reuse.

For indented output, such as logs or golden files, pick the format per call:

```go
data, err := uci.EncodeMessageIndent(msg, "", "  ")      // same bytes as xml.MarshalIndent
buf, err = uci.AppendMessageIndent(buf[:0], msg, "", "  ")
```

Receiving:

```go
m, err := uci.DecodeMessage(data)
if err != nil {
	return err
}
if err := m.Validate(); err != nil {
	return err
}
switch m := m.(type) {
case *uci.Entity:
	// ...
case *uci.OpZone:
	// ...
}
```

Polymorphic fields:

```go
area := uci.NewPoly[uci.OpZoneFilterAreaPETValue](&uci.TrackingOpZoneFilterAreaType{ /* ... */ })

if t, ok := filter.FilterArea[0].Value.(*uci.TrackingOpZoneFilterAreaType); ok {
	// ...
}
```

## Serialization speed

`codec.go` holds an encoder and decoder generated for each type, so neither uses reflection. Encoding appends straight to a byte slice. Decoding scans one string copy of the input, and decoded strings share that copy instead of being allocated one by one. Both match `encoding/xml` exactly. The tests decode every sample both ways and compare with `reflect.DeepEqual`, and compare encoded output byte for byte.

Measured on an Apple M-series machine with Go 1.26, against `encoding/xml` on the same generated types:

| Message (sample size) | Decode, `encoding/xml` | Decode, codec | Encode, `encoding/xml` | Encode, codec |
|---|---|---|---|---|
| `Entity` (75 KB) | 1,020 µs | 78 µs (13x) | 188 µs | 21 µs (9x) |
| `OpZone` (9 KB) | 125 µs | 9.1 µs (14x) | 23 µs | 2.3 µs (10x) |
| `PositionReport` (5 KB) | 73 µs | 5.2 µs (14x) | 13 µs | 1.4 µs (10x) |

Indented encoding is 8–9x faster than `xml.MarshalIndent`. Decoding allocates about 15x less and encoding allocates once. A message with pruned `RawXML` content falls back to `xml.MarshalIndent` for indented output, because encoding/xml mixes that content's own whitespace into the layout. Tokenizing takes about half the decode time and float formatting about half the encode time, so further large gains are unlikely without changing the output.

```sh
UCIGEN_BENCH=$PWD/bench.txt UCIGEN_BENCH_COUNT=6 go test ./internal/e2e -run Benchmarks -v
```

## Testing

```sh
go test ./...          # everything, about 20 s
go test -short ./...   # skips the whole-schema run
```

The end-to-end tests use the schema zip from the submodule and skip when it is missing. Set `UCIGEN_SCHEMA` to a schema directory or zip to use another copy. For a message set they:

1. Generate and compile the package
2. Write 2–4 sample variants per message, covering different choice branches, enum values and derived types
3. Check the samples with `xmllint`
4. Decode, `Validate()` and re-encode each sample with the generated code
5. Check the output with `xmllint`
6. Compare input and output element by element

The main runs use `Entity,PositionReport,OpZone` plus API tests from `testdata/api_test.go.txt`, and all 725 messages with 1,450 samples. Further runs cover compact docs, and a lean package with pruned subtrees that decodes samples built from the full closure. Every run also checks the generated codec against `encoding/xml`, and `testdata/codec_test.go.txt` adds inputs the samples lack: CRLF line endings, entities, CDATA, comments, prefixes and malformed documents. `xmllint` ships with macOS; the XSD checks are skipped if it is missing.

## Limitations

- XML only. There are no JSON tags.
- `xsi:type` is honored only on elements whose declared type is abstract. When a derived type is sent in place of a concrete base, the derived-only fields are dropped on decode.
- The decoder accepts elements in any order and ignores unknown elements. Marshaling always writes schema order.
- `dateTime`, `time` and `duration` stay strings. Only their schema patterns are checked.
- Strings decoded by `DecodeMessage` share memory with one copy of the input, so a message keeps that copy alive. The decoder does not reject control characters in text, which `encoding/xml` does.
- By default Go writes infinite floats as `+Inf`, which is not valid `xs:double` (`INF`). `-float-format=plain` writes `INF`.
- `RawXML` writes namespace declarations on each element it holds, so its output is longer than the input, but equivalent.
- A field typed `MessageType` (an embedded message) accepts only the messages in the generated set.

## Repository layout

| Path | Contents |
|---|---|
| `cmd/ucigen` | Command-line tool |
| `internal/xsd` | XSD loader, USSDS profile checks, XSD-to-Go pattern translation |
| `internal/gen` | Type closure, pruning and Go code generation |
| `internal/sample` | Schema-valid sample XML instances |
| `internal/e2e` | End-to-end tests |
| `third_party/uci` | Submodule: [open-arsenal/uci](https://github.com/open-arsenal/uci) |

## Attribution

The UCI standard, schema, templates and documents are government owned. They are maintained by the UCI Consortium, released by the U.S. Air Force, and published by [Open Arsenal](https://github.com/open-arsenal) at [github.com/open-arsenal/uci](https://github.com/open-arsenal/uci). This project references that repository as a submodule and does not modify or redistribute it.

The UCI release is marked *Distribution Statement A. Approved for public release: distribution is unlimited.* It also states that it is not intended for operational use.

uci-go is an independent project. It is not affiliated with or endorsed by the U.S. Government, the Department of Defense, the Department of the Air Force, the UCI Consortium, or Open Arsenal. See [NOTICE](NOTICE).

## License

uci-go is licensed under the [Apache License 2.0](LICENSE). Redistributions must keep the [NOTICE](NOTICE) file, which carries the attribution above.

Code generated by `ucigen` belongs to whoever generates it. The license places no conditions on generated output.

The UCI schema and documents in the `third_party/uci` submodule are not covered by this license. They are government owned and released under Distribution Statement A.
