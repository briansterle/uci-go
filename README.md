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
| `-docs` | Copy schema annotations into doc comments; default `true` |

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

## Generated package

| File | Contents |
|---|---|
| `messages.go` | One root type per message, `Namespace`, `SchemaVersion` |
| `types.go` | Structs for complex types, with `Validate()` |
| `simple.go` | Named simple types, enum constants, facet checks |
| `poly.go` | Interfaces and the `xsi:type` registry for polymorphic slots |
| `runtime.go` | `DecodeMessage`, `Poly`, `ValidationError`, `Ptr` and helpers |

### Mapping

| XSD | Go |
|---|---|
| Message element `Entity` | `type Entity struct { XMLName; EntityMT }` |
| `complexType` + `sequence` | struct, fields in schema order |
| `complexContent/extension` | base struct embedded first |
| `choice` | struct of pointer fields; `Validate()` requires exactly one |
| Abstract type used as element type | `Poly[XValue]`, typed by `xsi:type` |
| Enum `simpleType` | `type XEnum string` + `XEnum_VALUE` constants |
| Other `simpleType` | named type over the base; facets in `Validate()` |
| `minOccurs="0"` | pointer |
| `maxOccurs > 1` | slice |
| `xs:dateTime`, `xs:time`, `xs:duration` | named string types checked by pattern |
| `xs:hexBinary` | `[]byte` with hex text encoding |
| Element `default` | named type `Owner_Field`; an empty element decodes as the default, an absent one stays absent |
| `xs:whiteSpace` | applied on decode and before facet checks |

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

The tests run on two message sets. One run uses `Entity,PositionReport,OpZone` plus API tests from `testdata/api_test.go.txt`. The other uses all 725 messages and 1,450 samples. `xmllint` ships with macOS; the XSD checks are skipped if it is missing.

## Limitations

- XML only. There are no JSON tags.
- `xsi:type` is honored only on elements whose declared type is abstract. When a derived type is sent in place of a concrete base, the derived-only fields are dropped on decode.
- The decoder accepts elements in any order and ignores unknown elements. Marshaling always writes schema order.
- `dateTime`, `time` and `duration` stay strings. Only their schema patterns are checked.
- Go writes infinite floats as `+Inf`, which is not valid `xs:double` (`INF`).
- A field typed `MessageType` (an embedded message) accepts only the messages in the generated set.

## Repository layout

| Path | Contents |
|---|---|
| `cmd/ucigen` | Command-line tool |
| `internal/xsd` | XSD loader, USSDS profile checks, XSD-to-Go pattern translation |
| `internal/gen` | Type closure and Go code generation |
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
