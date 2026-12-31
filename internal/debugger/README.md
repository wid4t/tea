# Tea DAP backend

`Load(root)` reads `.tea/debug.json` in the folder opened in Tea. JSONC line
and block comments and trailing commas are allowed. The root folder supplied by
the UI is not necessarily a Git root. `${workspaceFolder}` in string values
expands to its absolute path; `${root}` is a legacy alias. Unknown variables are
left unchanged. Paths are not otherwise made absolute.

`CreateConfig(root)` creates an editable starter file without overwriting an
existing file. `InitialConfig` exposes the same template for an editor UI. Its
example is commented out, so loading the unedited template returns an empty list.

A file can contain an array such as:

```jsonc
[
  {
    "label": "Service on development machine",
    "adapter": "service-debugger",
    "request": "launch",
    "tcp_connection": { "host": "localhost", "port": 9021 },
    "program": "${workspaceFolder}/out/service",
    "args": ["--verbose"],
  },
]
```

For TCP, start the adapter separately and substitute its real identifier,
address, port, and launch arguments. For local stdio, omit `tcp_connection`
and specify an executable and arguments instead:

```jsonc
[
  {
    "label": "Local application",
    "adapter": "service-debugger",
    "request": "launch",
    "adapter_command": ["service-debugger", "--stdio"],
    "program": "${workspaceFolder}/out/service",
  },
]
```

`adapter_command` runs in the workspace folder. Its executable must be on
`PATH` or an absolute path, and must speak DAP over stdin/stdout. The adapter
command is not passed to the DAP `launch`/`attach` request. The program to
debug still belongs in the adapter-specific launch arguments. TCP connection
and local adapter command cannot both be set.

`adapter` supplies the default DAP `initialize.adapterID`;
if omitted, the default is `tea`. A custom `initialize` map passed to `Start`
is sent as supplied. `label` becomes `Config.Name`, and `tcp_connection` becomes
`Config.Address`. `request` is `launch` or `attach`. TCP host must be nonempty;
port must be an integer from 1 through 65535. Other top-level fields become DAP
request arguments. Fields `label`, `name`, `adapter`, `request`,
`tcp_connection`, `adapter_command`, `address`, and `arguments` are reserved
as configuration metadata; use `arguments` for a DAP argument with one of those
names.

The legacy object format `{ "configurations": [...] }`, with `name`, `address`
(`host:port`) and an `arguments` object, remains supported. Direct properties
and `arguments` may be combined, but duplicate argument names are rejected.
`label` cannot coexist with `name`, nor `tcp_connection` with `address`.

## UI API

- `Load(root)`, `CreateConfig(root)`, `InitialConfig`, and `Config.Validate()`
  manage configuration. `Config` exposes `Name`, `Adapter`, `Address`, `Command`,
  `Request`, and `Arguments`.
- `Dial(ctx, config)` connects to an already-running TCP adapter.
  `StartLocal(ctx, config, root)` launches a stdio adapter in the workspace;
  its context must live for the session. `Start(ctx, config, initialize,
configure)` performs initialization, starts launch/attach,
  waits for `initialized`, invokes `configure`, and sends `configurationDone`
  when supported. It handles a launch response arriving before or after that
  event. `configure` must respect its context. Failures close the connection.
- `Events()` returns a single-consumer event stream; `Done()` and `Err()` expose
  connection shutdown. Send `disconnect` before `Close()` for a clean session.
- `Request(ctx, command, arguments, out)` supports arbitrary DAP requests.
  `SetBreakpoints`, `Control`, `Threads`, `StackTrace`, `Scopes`, and `Variables`
  are convenience methods. `RawBody` preserves a JSON response body.
  `Capabilities.Raw` preserves all adapter capabilities. `ResponseError` carries
  the failed command, adapter message, and response body.

TCP and local stdio adapters are supported. TLS and reverse requests such as
`runInTerminal` are not. Event delivery queues in memory; queued events can be
discarded on shutdown. Context cancellation does not send DAP `cancel` and
cannot necessarily interrupt a blocked TCP write.
