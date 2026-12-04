# configtest

`configtest` checks that a component's configuration means the same in Alloy
syntax and in the OTel Engine's YAML, and, for OpenTelemetry Collector
components, the same as upstream. It also pins the exact result of each case,
so that a migration from `alloy` to `mapstructure` tags can be shown not to
change behaviour.

## Test files

Each case is a txtar file in the component's `testdata` directory:

```
An empty grpc block turns gRPC on with its defaults.
-- alloy --
grpc {}
output {}
-- otel --
protocols:
  grpc:
    endpoint: 0.0.0.0:4317
```

| Section              | Meaning                                                              |
| -------------------- | -------------------------------------------------------------------- |
| `alloy`              | The configuration in Alloy syntax.                                   |
| `otel`               | The same configuration in the OTel Engine's YAML.                    |
| `output/error/alloy` | Alloy syntax must fail, with an error containing this text.          |
| `output/error/otel`  | The OTel Engine must fail, with an error containing this text.       |

- **Success:** a side without an error section must succeed. When both sides succeed, they must give the same result.
- **Errors:** the two engines word errors differently, so each side has its own expected text. A file can say that only one side fails, for example when Alloy accepts a config that upstream rejects. Say why in the file's comment.
- **Deliberate differences:** when Alloy differs from upstream on purpose, such as a different default, write upstream's equivalent in the `otel` section and explain it in the comment.

## Running the tests

```go
// An OpenTelemetry Collector component: compared with what upstream's factory
// decodes, through the arguments' Convert method.
configtest.Run(t, "testdata", configtest.Upstream[otlphttp.Arguments](otlphttpexporter.NewFactory()),
	configtest.Expect("defaults", &otlphttpexporter.Config{ /* every field, written out */ }),
	configtest.Expect("every_setting", &otlphttpexporter.Config{ /* ... */ }),
)

// A native component in the OTel Engine: compared with what the OTel Engine
// decodes, without wiring fields such as forward_to.
configtest.Run(t, "testdata", configtest.Native[write.Arguments]("loki.write"),
	configtest.Expect("defaults", write.Arguments{ /* ... */ }),
	configtest.Expect("every_setting", write.Arguments{ /* ... */ }),
)
```

- **`Expect(file, value)`** gives a file's exact result. That's the upstream config for an OpenTelemetry Collector component, and the config for a native one.
  - Both sections must give it.
  - `defaults` and `every_setting` must have one.
  - The coverage check counts only files that have one, so every setting is pinned to an exact value.
  - Write Alloy's deliberate differences from upstream into the `defaults` value, with a comment.
- **Required settings** are listed in `RequiredFields` methods on the structs that hold them (see `syntax.RequiredFielder`).
  - Removing a setting from a valid `alloy` section must make decoding fail exactly when the setting is listed.
  - `alloy` tags without `,optional` don't count, so the lists must be written before a struct moves to `mapstructure` tags.
  - For native components, removing a setting from an `otel` section must fail the same way.
- **`NotInAlloy(path, reason)`:** for OpenTelemetry Collector components, every setting of upstream's config must be set in some `otel` section. It counts a setting as set when upstream marshals it from a file with an `Expect`. Settings that Alloy doesn't support are listed with `NotInAlloy`. A setting that a new upstream version adds fails the test until a file sets it.
- **`Ignore(path, reason)` and `IgnoreIn(file, path, reason)`** leave a Go field out of the comparison where Alloy can't be matched in YAML.

`TestConfigFiles` in `internal/converter/internal/otelcolconvert` also runs `alloy convert` on each `otel` section, and checks that the result means the same as the `alloy` section. Settings a converter drops are listed in `converterGaps` there.

## Migrating a component to `mapstructure` tags

Do it in one commit, with the tests written first:

1. Write the txtar files, the `Expect` values and the `RequiredFields` methods, and run the tests on the old `alloy` tags.
2. Swap the tags, so that each `alloy:"endpoint,attr"` becomes `mapstructure:"endpoint"`, and run the tests again.

The tests don't change in step 2, so they show that the migration didn't change behaviour.

## What gets checked

```
Config property                        How
-------------------------------------  ----------------------------------------------
Setting names; attribute or block      alloy sections decode, with coverage
Each setting lands in the right field  Expect, with coverage over files that have one
Default values                         Expect on defaults
Required settings                      RequiredFields, enforced by both decoders;
                                       removal probe on both sides
Rules spanning several settings        an output/error file for each rule
Alloy and OTel YAML agree              alloy side = otel side
Rejected configs                       output/error/alloy, output/error/otel
alloy convert agrees                   otelcolconvert TestConfigFiles
OTel bump: changed upstream defaults   Expect on defaults
OTel bump: new upstream settings       marshalled otel keys are set, or NotInAlloy
```

Not checked:
- Alloy-only settings that `Convert()` drops, such as `debug_metrics`.
- Whether every rule spanning several settings has an error file.
- New upstream settings that marshal to nothing.
