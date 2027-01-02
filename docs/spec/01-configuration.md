# 01. Configuration

This document specifies the configuration file: where it is found, its format, variable substitution, the optional template, environments and merging, validation, and the commands `init`, `config validate`, `config render`, `config show` and `config schema`. Section 11 is the index of all keys. Type, default and effect of a key are stated by its owning document; global options and output formats by [15-cli-and-output.md](15-cli-and-output.md).

## 1. File and location

### CFG-001 Configuration file
**Tier:** Core
The configuration of a project shall be one file in the project root, named as one of the candidates of the table. Without an explicit path (CFG-002), `starshift` shall look for a candidate in the current working directory only: it searches no parent directory, reads no user-level or system-level file, and knows no include and no file per environment. When no candidate exists, a command that needs the configuration shall end with exit class 3 and the code `config.not_found`, naming the directory, the candidate names and, as a hint only, a candidate found in a parent directory: the one in the nearest parent directory that holds one, at any distance. An entry with a candidate name counts as a candidate whatever it is, also a directory or a symbolic link without a target; reading it then fails as CFG-002 states. `version`, `completion`, `init`, `config schema`, `ingress hash-password` and the help of every command need no configuration file.

| Candidate | Kind |
|---|---|
| `starshift.yaml`, `starshift.yml` | Plain file |
| `starshift.yaml.tmpl`, `starshift.yml.tmpl` | Template file (section 5) |

### CFG-002 Explicit path
**Tier:** Core
The global option `--config <path>`, or without it a non-empty environment variable `STARSHIFT_CONFIG`, shall select the configuration file; no candidate is then considered. A relative path is resolved against the current working directory. A name that ends in `.tmpl` makes a template file, any other name a plain file. A path that does not exist, and an empty path given with `--config`, shall end the command with exit class 3 and the code `config.not_found`, naming the path. The configuration file shall be a regular file in the directory that its path names: a directory, a named pipe, a device, a symbolic link that leads out of that directory and a file that the account may not read are not read, and the command ends with exit class 3 and the code `config.unreadable`, naming the path.

### CFG-003 More than one candidate
**Tier:** Core
When no path is given and more than one candidate exists in the current working directory, in any combination, the configuration file is ambiguous: `starshift` shall load no file and end with exit class 3 and the code `config.ambiguous`, naming every candidate present.

### CFG-004 Project root and the folder of `starshift`
**Tier:** Core
The project root shall be the directory that contains the configuration file. In its folder `.starshift/`, the conventional place for files such as hook scripts, `starshift` shall read without a reference in the configuration only `known_hosts`, with its lock file `trust.lock` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-023), and `engines` (HST-034). Any other file there is read only when the configuration names it by path, and none is loaded as configuration. A command that contacts no server does not need the folder.

## 2. Format

### CFG-005 Accepted YAML subset
**Tier:** Core
A plain file, and the rendered output of a template file, shall be a YAML document within the subset of the table; anything outside it is an error with exit class 3. A duplicate key, an explicit tag and an invalid merge key leave the document usable and are reported together with the other diagnostics; a problem of the encoding or the syntax, a directive, a second document and an exceeded limit are reported alone (CFG-034). A key with the same meaning as a key of Docker Compose shall have the same name, except for the keys that [08-services.md](08-services.md) (SVC-003) and [11-networking.md](11-networking.md) (NET-025) reject with the key to use; a Docker Compose file is not a valid configuration.

| Aspect | Rule |
|---|---|
| Encoding | UTF-8; an invalid byte sequence is rejected |
| Documents | Exactly one; a second document and an empty file are rejected |
| Top level | A map |
| Keys | Scalars, taken as strings exactly as written; a map or list as key is rejected |
| Duplicate keys | Rejected; the message names both lines |
| Explicit tags | Rejected, including `!!str`, `!!binary` and application tags |
| Directives | `%YAML` and `%TAG` are rejected |
| Styles | Block and flow styles, quoted scalars, literal and folded block scalars and comments are accepted |
| Anchors, aliases, merge keys | Accepted within the limits of CFG-006 and under the rules of CFG-009 |

### CFG-006 Limits on size and structure
**Tier:** Core
`starshift` shall enforce the limits of the table; they are not configurable. When one is exceeded, loading stops, no part of the file is used, and the command ends with exit class 3, naming the limit, its value and, where one exists, the line. Parsing a text within the size limits and expanding its aliases and merge keys shall need at most `1s` of processor time on a platform of the operator machine ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-020), whether the text is accepted or rejected; the tests measure it on each of them. The limits alone bound this work: the text is read once by one YAML reader, no second reader scans it before, and no deadline ends the loading, so the same text is accepted or rejected on every machine. The bound covers parsing and expansion, not the computation of the effective configuration with its defaults (CFG-029).

| Limit | Value |
|---|---|
| Size of a plain file, of a template file, and of the rendered output of a template file | 1 MiB each |
| Nesting depth of maps and lists, after expansion of aliases | 32 levels; the top-level map is level 1 |
| Anchors in a document | 100 |
| Alias references in a document, including those of merge keys | 1,000 |
| Values (scalars, maps and lists) in a document, after expansion of aliases and merge keys | 100,000; a key is no value |

### CFG-007 Typing of values
**Tier:** Core
The type of a value shall be determined by the definition of its key, never by the implicit typing of YAML or by quoting, except as the table states for strings: for every other type quoting changes nothing, so `"true"` and `"5"` are accepted where `true` and `5` are. A null value (`null`, `~` or a key without a value) shall be rejected in the base configuration, with the suggestion to remove the key or to write `{}` or `[]`; inside an environment entry it means removal (CFG-027). A file mode is a string and is written in quotes, for example `"0640"`.

| Type | Accepted text | Rejected, with the reason in the message |
|---|---|---|
| String | A quoted scalar, a block scalar or a plain scalar. A plain scalar that looks like a number is taken as written: `1.10` stays `1.10`, `0777` stays `0777` | A plain scalar equal to `true`, `false`, `yes`, `no`, `on`, `off`, `y` or `n` in any letter case: "quote this value". A plain `null` in any letter case and a plain `~` are null values, with the suggestion of this requirement |
| Boolean | `true` or `false`, in lower case | Every other text, including `yes`, `no`, `on`, `off`, `True` and `1`: "use true or false" |
| Integer | Decimal digits with an optional leading `-`, without leading zeros | Octal, hexadecimal and binary forms (`0777`, `0o17`, `0x1F`), digit separators, exponents, fractions |
| Decimal number | An integer, optionally followed by `.` and decimal digits | Exponents, `.inf`, `.nan` |
| Duration, size | CFG-008 | |
| Map, list | A YAML map or list | A scalar where a map or list is required, and the reverse, unless the key defines a short form |

### CFG-008 Durations and sizes
**Tier:** Core
A duration shall be one or more pairs of a non-negative decimal integer and a unit, without spaces, with the units in descending order and each at most once, for example `1m30s`; a number without a unit is rejected, and the message suggests a unit. Where a duration key states no range, the range is `1s` to `24h`; `0s` is accepted only where the definition of the key gives it a meaning. A size shall be a non-negative decimal integer followed by a unit, without spaces, for example `512MiB`; the units are exactly those of the table, and output shows a size in the largest upper-case unit that gives a whole number. The integer of a duration and of a size is written in decimal digits without a sign; leading zeros are accepted and change nothing, so `1m05s` is `1m5s`.

| Kind | Unit | Meaning |
|---|---|---|
| Duration | `h`, `m`, `s`, `ms` | Hours, minutes, seconds, milliseconds |
| Size | `B` | 1 byte |
| Size | `KiB`, `MiB`, `GiB`, `TiB` | 1,024 bytes, and its second, third and fourth power |
| Size, accepted on input | `b`; `k`, `kb`; `m`, `mb`; `g`, `gb` | As `B`; `KiB`; `MiB`; `GiB` |

### CFG-009 Anchors, aliases and merge keys
**Tier:** Core
Anchors, aliases and the merge key `<<` shall be accepted within the limits of CFG-006 and under the rules of the table. They are expanded before environments are merged and variables substituted, and the expanded document is validated like one written out in full. A diagnostic about a value that came from an anchor shall stand at the position of the alias and give the line of the anchor and the line of the value.

| Subject | Rule |
|---|---|
| Alias | Refers to an anchor defined earlier in the same document; an undefined anchor is an error. Where a name is defined more than once, the alias refers to the latest definition before it. It may stand for a scalar, a map or a list; as a key it is rejected |
| Value of a merge key | An alias to a map, or a list of aliases to maps; every other value is rejected |
| Effect of a merge key | Copies the keys of the referenced map into the containing map, not recursively. A key written in the containing map takes precedence over a merged key; in a list of aliases, an earlier entry over a later one. The merged keys stand after the written ones. A quoted `"<<"` is an ordinary key and no merge key |
| Number | At most one merge key in a map |

```yaml
x-worker: &worker
  command: ["bin/worker"]
  environment: {QUEUE: default}
services:
  mailer:
    <<: *worker
    environment: {QUEUE: mail}    # replaces the merged map as a whole
```

### CFG-010 Extension keys
**Tier:** Core
A top-level key whose name starts with `x-` shall be accepted and ignored: its content follows CFG-005 and CFG-006 and is not validated further, it is not part of the effective configuration, and `config show` does not show it. At any other level such a key is an unknown key, except in a map whose keys are names that the user chooses, such as `services` or an `environment` map: there it is a name like any other.
Why: extension keys hold fragments that anchors refer to.

## 3. Version, project and minimal content

### CFG-011 Format version
**Tier:** Core
The required top-level key `version` shall state the version of the configuration format, with the results of the second table. `starshift` shall never load a file by ignoring the parts it does not understand.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `version` | Integer | None; required | `1` |

| Situation | Result |
|---|---|
| Missing, not an integer, or lower than `1` | An error; validation continues as for the newest supported format version, so that one run reports every problem |
| Higher than the newest supported format version | Exit class 3 and the code `config.unsupported_version`, with a single message that names the version found, the newest supported version and the version of the running `starshift`, and says that a newer `starshift` is needed |
| A format version that is no longer supported ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-025) | Exit class 3; the message names the last release of `starshift` that supported it and the migration notes of that release |
| Higher than the newest supported format version, in a file whose `minimum_tool_version` the running `starshift` does not meet | The single message of CFG-012, which is checked first |

### CFG-012 Minimum tool version
**Tier:** Core
The optional top-level key `minimum_tool_version` shall state the lowest version of `starshift` that may use the file. Versions are compared by semantic version precedence: `MAJOR.MINOR` means `MAJOR.MINOR.0`, and a pre-release is lower than its version. The key is checked after parsing and before any other validation; when the running `starshift` is older, the command shall end with exit class 3 and a single message that names the required and the running version. A development build without a release version cannot compare versions: it warns and continues, and it still reports a value that has not the form of the table as an error.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `minimum_tool_version` | String | None: no minimum | `MAJOR.MINOR` or `MAJOR.MINOR.PATCH`, each part a decimal integer without a leading zero, so `1.04` is not accepted; any other form is an error (exit class 3) |

### CFG-013 Changes within a format version
**Tier:** Release 1
Within one format version the format shall change only by addition: new optional keys and new allowed values. A change that would alter the meaning of a file that is valid today, or make it invalid, requires a new format version. The use of a deprecated key is a warning that names the key and its replacement; how long it keeps its meaning, and how long the previous format version is accepted, is stated in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-025). A release that introduces a new format version shall come with written migration guidance. The message for an unknown key shall say that the key may belong to a newer release and name `minimum_tool_version`.

### CFG-014 Project name
**Tier:** Core
The required top-level key `project` shall name the project; no command-line option and no environment variable overrides it. Changing it creates another namespace: objects deployed under the previous name are not renamed and no longer addressed. Project and environment names are joined with a hyphen and may both contain hyphens, so two pairs can give the same object names: project `a-b` with environment `c`, and `a` with `b-c`, both name their default network `a-b-c-default`. Such pairs cannot share a server: the second is refused with the finding `name.collision` ([14-operations.md](14-operations.md), OPR-023). Static validation detects neither this nor a project name used twice on a server.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `project` | String | None; required | 1 to 32 characters: lower-case letters `a` to `z`, digits and hyphens; starts with a letter, ends with a letter or digit. The name `starshift` is reserved |

### CFG-015 Minimal configuration and visible defaults
**Tier:** Core
A configuration shall be valid when it contains `version`, `project`, at least one server under `servers` and at least one service under `services`; every other key has a default or is optional, unless its owning document states a condition that requires it. `starshift` shall not infer a route or other public exposure of a service, a published port, the path of an HTTP readiness check or the address of a server. Every default that applies shall be visible in the output of `config show`, as a value or, where the default is no value of the key, in words (CFG-043).

## 4. Variable substitution

### CFG-016 Substitution syntax
**Tier:** Core
`starshift` shall replace references to environment variables of its own process in scalar values, in the forms of the tables, where `VAR` matches `[A-Za-z_][A-Za-z0-9_]*`. `text` and `message` are literal: they end at the first `}` and are not scanned for references. A scalar may hold several references with literal text around them; inside a flow map or flow list such a scalar is written in quotes. `starshift` reads no `.env` file.

| Form | Variable set and not empty | Set and empty | Not set |
|---|---|---|---|
| `${VAR}` | Its value | Empty string | Error |
| `${VAR:-text}` | Its value | `text` | `text` |
| `${VAR-text}` | Its value | Empty string | `text` |
| `${VAR:?message}` | Its value | Error showing `message` | Error showing `message` |
| `${VAR?message}` | Its value | Empty string | Error showing `message` |

| Sequence | Result |
|---|---|
| `$$` | One literal `$` |
| `$VAR` without braces, and any `$` followed by neither `{` nor `$` | Left unchanged |
| A malformed reference, such as `${}`, `${1X}` or `${VAR` without a closing brace | Error, in a value to which substitution applies (CFG-017) |

### CFG-017 Where substitution applies
**Tier:** Core
Substitution shall apply once, after step 5 of CFG-029, to every scalar value of the effective configuration of the selected environment, with the exceptions of the table. A value that the selected environment replaces or removes, and a value under another environment, is not substituted: an unset variable referenced only there is no error. The result is not scanned again and is always one scalar: it adds no key, map or list entry, whatever the variable contains, and it is never a null value or a removal, so an empty result is an empty string. It is interpreted by the type of its key (CFG-007); if it does not fit, the error names the variable and the key path and not the value. A value of a variable that is not valid UTF-8 is an error in the same form, because Docker Engine and every record hold text in UTF-8 and would replace its bytes.

| Never substituted | A `${` or `$$` in it |
|---|---|
| Keys | Stays as written |
| The values of `version`, `minimum_tool_version` and `project` | `${` is an error, also after a `$` |
| The value of `environments.<name>.confirm` | Stays as written, and is then no boolean |
| `secrets.<name>.command` ([12-secrets.md](12-secrets.md), SCT-004), and `run` of a hook entry, also of an entry written as a string and of a `pre_update` entry ([13-hooks.md](13-hooks.md), HKS-002) | Passed to the shell exactly as written |
| The values under `aliases` | Stays as written (CFG-030) |

### CFG-018 Unset variables and sensitive names
**Tier:** Core
A reference to an unset variable without a default shall be an error of static validation (exit class 3), collected with all other diagnostics (CFG-034); a variable set to the empty string counts as set. When the name of a referenced variable is sensitive (CFG-045), validation shall report a warning that recommends a secret ([12-secrets.md](12-secrets.md), SCT-001), once for each scalar and variable.
Why: a substituted value becomes part of the effective configuration and of every record made from it.

## 5. Template file

### CFG-019 Optional template file
**Tier:** Release 1
When the configuration file is a template file, `starshift` shall render it with the Go `text/template` language and the delimiters `{{` and `}}`, in memory, at the start of every command that needs the configuration, and then treat the output exactly as the content of a plain file; the output is never written to a file. The template receives no data value and not the selected environment: its only input are the functions of CFG-020. All actions of the template language are available (conditions, `range`, `with`, variables, `define`, `template`, `block`, comments, whitespace trimming); a literal `{{` is written `{{ "{{" }}`.

### CFG-020 Permitted template functions
**Tier:** Release 1
The functions available to a template shall be exactly the built-in functions `and`, `or`, `not`, `eq`, `ne`, `lt`, `le`, `gt`, `ge`, `len`, `index` and `printf` and those of the table; a template that calls any other function, including the removed built-in functions `call`, `html`, `js`, `urlquery`, `print`, `println` and `slice`, is rejected when it is parsed. Every function depends only on its arguments and on the environment variables it names: none runs a command, reads or writes a file, opens a network connection, or returns the time, a random value, the machine name or the user name. The verb `%p` of `printf`, which would give an address in memory, is an error. `env` and `envOr` fail for a variable whose value is not valid UTF-8 and name it. A value inserted without `quote` or `toJson` becomes YAML text as it is.

| Function | Result |
|---|---|
| `env NAME` | Value of the environment variable `NAME`; rendering fails when it is not set |
| `envOr NAME FALLBACK` | Value of the variable when it is set, also when empty; otherwise `FALLBACK` |
| `hasEnv NAME` | `true` when the variable is set, also when empty |
| `default FALLBACK VALUE` | `VALUE`, or `FALLBACK` when `VALUE` is an empty string or an empty list |
| `required MESSAGE VALUE` | `VALUE`; rendering fails with `MESSAGE` when `VALUE` is an empty string or an empty list |
| `lower S`, `upper S`, `trim S` | `S` in lower case, in upper case, or without leading and trailing white space |
| `trimPrefix PREFIX S`, `trimSuffix SUFFIX S` | `S` without the prefix or suffix, when present |
| `hasPrefix PREFIX S`, `hasSuffix SUFFIX S`, `contains PART S` | `true` or `false` |
| `replace OLD NEW S` | `S` with every occurrence of `OLD` replaced by `NEW` |
| `split SEPARATOR S` | List of the parts of `S`; an empty `S` gives an empty list |
| `join SEPARATOR LIST` | The entries of `LIST`, which are strings, numbers or booleans, joined into one string |
| `quote S` | `S` as a double-quoted YAML scalar with all necessary escapes |
| `toJson VALUE` | `VALUE` (a string, boolean, number or list) encoded as JSON, which is valid YAML in flow style |
| `list VALUE...` | List of the arguments |
| `first LIST`, `last LIST` | First or last entry; rendering fails on an empty list |
| `has VALUE LIST` | `true` when `LIST` contains `VALUE` |
| `uniq LIST`, `sort LIST` | `LIST` without duplicates, keeping the first occurrence; `LIST` of strings in ascending order |

### CFG-021 Isolation and limits of rendering
**Tier:** Release 1
Rendering a template shall run no command, read no file other than the template file, write no file and open no network connection. It shall be deterministic: the same template file and the same values of the variables it looks up give the same output, byte for byte. It shall stop with exit class 3 and name the limit when the output exceeds the size limit of CFG-006, when blocks and calls of templates are nested deeper than 10,000 levels, or after `5s`, at which `starshift` ends its own process whatever the template is doing. The memory that rendering uses is not limited.
Why: a template is code of the project with the trust of a hook; the limits keep a static command from hanging and do not make the template of an untrusted project safe to render.

### CFG-022 Template error reporting
**Tier:** Release 1
Problems of a template file shall be reported as the table states. Before a template error is reported, every value that the template read through `env` or `envOr` shall be removed from it as CFG-045 defines.
Why: the message of a template error can be built from an environment variable, for example through `required`.

| Problem | Reported with |
|---|---|
| An error in the template itself, found when it is parsed or rendered | Template file name, line in the template, the column where the template language provides one, and the message. Rendering stops at the first such error; exit class 3 |
| A diagnostic about the rendered output | Template file name marked as rendered, line and column in the rendered output (those of `config render --line-numbers`) and the key path, in the form `starshift.yaml.tmpl (rendered):30:17`. No value is quoted |

## 6. Environments

### CFG-023 Declaring environments
**Tier:** Core
The optional top-level key `environments` shall declare the environments of a project: the part of the file outside it is the base configuration, and each environment is the base with its own entry merged over it (CFG-026). An entry cannot refer to or inherit from another. Without the key, or with an empty map, the project has the one environment `default`, equal to the base; `default` may also be declared. Objects deployed under an environment name that is no longer declared stay on the servers and are not addressed by the configuration.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `environments` | Map | Empty | Keys are environment names: 1 to 32 characters, lower-case letters `a` to `z`, digits and hyphens; starting with a letter, ending with a letter or digit |
| `environments.<name>` | Map | None | `confirm` (CFG-025) and override keys (CFG-026). An entry without a value is an error: an environment that equals the base is written `{}` |

### CFG-024 Selecting the environment
**Tier:** Core
The global option `--environment <name>` shall select the environment that a command acts on, by the table; no environment variable selects it. A command that these rules end has exit class 2, lists the declared names, and has contacted no server, resolved no secret and run no hook. The rules apply to every command that needs the configuration except `config validate` (CFG-041) and `config render` (CFG-042). Every command that acts on an environment shall report the project and the selected environment in its output.

| Declared environments | Without the option | With the option |
|---|---|---|
| None | `default` is used | Only `default` is accepted |
| Exactly one, not named `production` | That environment is used | Only its name is accepted |
| More than one | The command ends | Only a declared name is accepted |
| `production`, alone or among others | The command ends: `production` is never used without a selection | `production` is used only when `--environment production` is given on the command line |

### CFG-025 Confirmation setting of an environment
**Tier:** Release 1
When `confirm` of the selected environment is `true`, every command that changes state on servers for that environment shall ask for confirmation before it changes anything, as [15-cli-and-output.md](15-cli-and-output.md) (CLI-014) defines. `confirm` is not available for the implicit `default` environment: a project that needs it declares `default`.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `environments.<name>.confirm` | Boolean | `false` | `true`, `false` |

### CFG-026 Merge rules
**Tier:** Core
Besides `confirm`, an environment entry may contain every top-level key except `version`, `minimum_tool_version`, `project`, `environments`, `aliases` and extension keys, with the same structure as in the base configuration; any other key is an error. The effective configuration of an environment shall be the base configuration with the entry of that one environment merged over it by the rules of the table, at every level; environments are never chained. A definition `secrets.<name>` in the entry is the one exception: it replaces the base definition of that name as a whole ([12-secrets.md](12-secrets.md), SCT-001). Required keys and all other rules are checked on the effective configuration.

| Base value | Override value | Result |
|---|---|---|
| Map | Map | Merged by key: keys in both are merged by these rules, keys in one only are kept. The order is that of the base, followed by added keys in the order of the override; order matters only where a document says so |
| List | List | The override list replaces the base list as a whole. Lists are never appended to or merged by position: an override that extends a list repeats the base entries |
| Scalar | Scalar | The override value replaces the base value |
| Any | A value of a different kind, where the key permits both kinds | The override value replaces the base value |
| Any | Null | The key is removed (CFG-027) |
| Absent | Any value except null | The override value is added |

### CFG-027 Explicit removal
**Tier:** Core
Inside an environment entry a null value (`null`, `~` or a key without a value) shall remove the key from the effective configuration; the built-in default of the key then applies, if it has one.

| Case | Result |
|---|---|
| The key holds a map | Everything below it is removed |
| The key is an entry of a named collection, such as one service or one server | That entry is removed for the environment |
| The base configuration does not contain the key | Error: there is nothing to remove. It is found where the effective configuration of the environment is validated (CFG-032): by `config validate` for every declared environment, and by every other command for the selected environment only, so a mistyped removal in another environment does not stop it |
| The removal leaves a required key without a value | Validation reports the missing key and names the line of the removal |
| One entry of a list | Cannot be removed; the list is replaced (CFG-026) |
| A null inside a value that the entry sets as a whole: a list, or a map that the base configuration does not hold | Error: there is nothing to remove at that place |

### CFG-028 Disabling a service in an environment
**Tier:** Core
Every service shall accept the key `enabled`, in the base configuration and in an environment entry. A service with `enabled: false` in the effective configuration is disabled for that environment, with the effects of the second table; an enabled service must resolve to a server ([08-services.md](08-services.md), SVC-010). A container of a service that has since been disabled keeps running until it is removed: a deployment and a rollback leave it as it is and say so ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-022), and the commands that accept a service which is no longer declared accept the disabled service in the same way, so that `status` shows the container and `remove` removes it ([15-cli-and-output.md](15-cli-and-output.md), CLI-007).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `services.<name>.enabled` | Boolean | `true` | `true`, `false` |

| Subject | A disabled service |
|---|---|
| Validation | Its definition is validated like that of an enabled service |
| Deployment | It is not part of one: no container is created or started for it and none of its routes is configured |
| A reference to it from an enabled service, a task or any other part of the effective configuration | Error that names both |
| A command that names it as its target | Refused with exit class 4; the message names the service and the environment. The exception is a command that accepts a service which is no longer declared, when a record on a targeted server names the service (CLI-007) |
| `config show` | Lists it with `enabled: false` |

## 7. Order and precedence

### CFG-029 Order of evaluation and precedence
**Tier:** Core
`starshift` shall compute the effective configuration in the order of the first table, which gives the precedence of the second. Where a project-level key gives a default for services, a value on the service takes precedence; this is evaluated on the merged configuration. A command-line option or environment variable exists only for specific settings, each stated by the document that owns it ([15-cli-and-output.md](15-cli-and-output.md), CLI-006, CLI-010): none sets an arbitrary configuration key. A substituted value has the rank of the place where its reference is written.

| Step | Action |
|---|---|
| 1 | Read the file; render it if it is a template file |
| 2 | Parse the YAML and enforce subset and limits; expand aliases and merge keys; drop extension keys |
| 3 | Check `version` and `minimum_tool_version` |
| 4 | Validate the structure of the whole file (CFG-031) |
| 5 | Select the environment and merge its entry over the base configuration |
| 6 | Substitute variables and interpret each substituted value by the type of its key |
| 7 | Apply the `server_environment` entries of each service where the environment of a container on one server is needed ([08-services.md](08-services.md), SVC-006) |
| 8 | Fill in the built-in default of every key that has no value |
| 9 | Apply recognised environment variables, then command-line options, for the settings that have them |
| 10 | Check the required keys and validate the relationships of the effective configuration (CFG-032) |

| Rank, lowest first | Source |
|---|---|
| 1 | Built-in default |
| 2 | Base configuration |
| 3 | Entry of the selected environment |
| 4 | `server_environment` entry of a service (environment variables only) |
| 5 | Recognised environment variable |
| 6 | Command-line option |

### CFG-030 Bootstrap reading of command aliases
**Tier:** Release 1
When the first word of the command line that is neither a global option nor the value of one is not a command of `starshift`, `starshift` shall read the top-level key `aliases` in a bootstrap stage, before an environment is selected: it finds the file (CFG-001 to CFG-003), renders a template file, parses the YAML (CFG-005, CFG-006) and reads `aliases` literally, under CFG-036. No other key is validated; its problems are reported when the expanded command loads the configuration. The file is the one that `--config` before the word, otherwise `STARSHIFT_CONFIG` or the candidate selects. When that file gives no alias for the word whose value holds `--`, a `--config` after the word is an option of `starshift` and selects the file instead; when the alias of the file that it selects holds `--`, the command line is a usage error (`usage.conflicting_options`), because the option would be passed on. The alias is checked and expanded as [13-hooks.md](13-hooks.md) (HKS-025 to HKS-027) defines, and an `--environment` option that it supplies counts for CFG-024 as given on the command line. The general help ([15-cli-and-output.md](15-cli-and-output.md), CLI-002) reads the aliases in the same way; when they cannot be read, it shall still be printed with exit class 0, without them and with one line on standard error that names the reason.

| Situation | Result |
|---|---|
| No configuration file is found | Usage error, exit class 2: the word is an unknown command. No alias is looked up |
| A configuration file is found and the word is not the name of an alias | Usage error, exit class 2; the message lists the aliases |
| More than one candidate exists; the file cannot be read, rendered or parsed; or the `aliases` key or the alias that is used is not valid | Exit class 3 with that error; the message adds that the word is not a command of `starshift` |

## 8. Validation

### CFG-031 Structural validation
**Tier:** Core
Whenever `starshift` loads the configuration, it shall validate the structure of the whole file, every environment entry included, before environments are merged, and report what the table lists. A structural error anywhere, also in an environment that is not selected, shall end every command that needs the configuration with exit class 3. A scalar with a `${` reference or a `$$` is checked against the type of its key after substitution, in the selected environment only. For a file without `project` that has one of the top-level keys `name`, `networks`, `volumes` or `configs` of Docker Compose, the report adds one hint to the migration guide ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-030).

| Reported | Detail |
|---|---|
| Unknown keys | All of them, at every level, each with a suggestion when a known key at that level has an edit distance of at most 2 |
| Values of the wrong type; null values in the base configuration | CFG-007 |
| Values outside the allowed set, range or pattern of their key | |
| Keys that are not permitted where they appear | For example in an environment entry |
| Absence of `version` or `project` | Reported at the position of the top-level map. The only required keys that no environment entry can supply. Every other required key is checked on the effective configuration of each validated environment (CFG-032), because the base or an entry may supply it, and each may hold only part of a map |

### CFG-032 Semantic validation
**Tier:** Core
`starshift` shall validate the relationships within the effective configuration of the selected environment. Each document defines the rules of its subject, and every rule that needs nothing but the file runs in the static stage (CFG-035); the table lists what is covered at least. A semantic error in an environment that is not selected does not stop a command. Semantic validation shall not resolve a host name, test whether an address is reachable or check that an image exists: those are preflight checks. A file with structural errors is validated further: the semantic rules run on every part that is structurally valid, so that one run reports both kinds (CFG-034). A rule that compares services, such as the rules on host names, on published ports and on writers of a volume, compares enabled services only, and a disabled service is not checked for its placement (CFG-028).

| Covered |
|---|
| Every required key has a value in the effective configuration, from the base or from the environment entry |
| Every reference to a named server, server group, service, task, secret or volume resolves to a definition |
| Names are unique where they share a namespace; no reserved name and no reserved label is used |
| An enabled service resolves to at least one server ([08-services.md](08-services.md), SVC-010) |
| Names and conflicts of `server_environment` entries ([08-services.md](08-services.md), SVC-006) |
| Removals refer to existing keys (CFG-027) |
| Combinations of settings that a document declares invalid |
| Relative paths stay inside the project root (CFG-038) |

| How the static stage applies a rule of another document | Owner |
|---|---|
| The kind of a secret file that exists is checked; one that does not exist gives no warning | CFG-038; [12-secrets.md](12-secrets.md), SCT-003 |
| `build.dockerfile` is relative to the build context, and both stay inside the project root by their form | [03-build-and-images.md](03-build-and-images.md), IMG-013 |
| A hook entry with `in: release` and without `service` is an error unless the configuration has exactly one enabled application service | [13-hooks.md](13-hooks.md), HKS-002 |
| Of the values of `health.disable`, only `true` conflicts with `health.command` | [08-services.md](08-services.md), SVC-018 |
| The warning for a stop timeout above `5m` concerns `stop_timeout` of a service, not a value that follows `deploy.stop_timeout` | [08-services.md](08-services.md), SVC-026 |
| `tls: false`, `tls: "off"` and `tls: {mode: "off"}` are equal | [07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-001 |
| The ports of the ingress are compared with published ports only in a configuration with the key `ingress`, because one without it expresses no settings of the ingress | [06-ingress.md](06-ingress.md), ING-011 |
| A task never mounts the Docker socket, whatever its base service declares | [10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-003 |
| A hop of `jump` without a port has port 22 where hops are compared | [02-servers-and-ssh.md](02-servers-and-ssh.md), HST-015 |

### CFG-033 Severity of diagnostics
**Tier:** Core
A diagnostic shall be an error, which makes the configuration invalid, or a warning, which does not change the exit class except with `config validate --strict` (CFG-041). Warnings are used for a deprecated key, of which format version 1 has none, a reference to a variable with a sensitive name, a `server_environment` entry without effect ([08-services.md](08-services.md), SVC-006), a referenced project file that does not exist (CFG-038) and a development build that cannot evaluate `minimum_tool_version`; other documents define further warnings. Every command that loads the configuration shall print its warnings once, on standard error.

### CFG-034 Complete and located diagnostics
**Tier:** Core
Static validation shall collect all diagnostics in one pass and report them together, ordered by file position, each with the fields of the table; semantic rules are evaluated for every part that is structurally valid, so one run reports the structural and the semantic problems of a file. Only the first problem is reported for a YAML syntax error, an exceeded limit (CFG-006), a template error (CFG-022), an unsupported format version (CFG-011) and an unmet `minimum_tool_version` (CFG-012). A diagnostic shall quote a value, or a part of one, only when it is written literally in a plain file (CFG-045). The human-readable format prints one line per diagnostic, in the form `starshift.yaml:14:5: error: services.web.helth: unknown key (did you mean "health"?)`, at most 100 of them, then the number of further ones and a summary line such as `1 error, 0 warnings`; the JSON format contains all.

| Field | Content |
|---|---|
| Severity | `error` or `warning` |
| Code | A stable identifier of the rule, for use in scripts |
| File | Path of the configuration file, relative to the current working directory, also where that needs `..` components; marked as rendered for a template file |
| Line, column | Position of the key or value, counted from 1; for a key that is missing, the position of the map that lacks it |
| Key path | As the file writes it, for example `services.web.health.interval`, `services.web.command[0]` for the first item of a list, and `environments.staging.services.web.port` for a value of an environment entry |
| Environment | The environment in whose effective configuration the problem occurs, when it is not in the base. A problem of a value that is written in an environment entry names that environment through its key path. A problem of a value of the base that occurs in some of the validated environments and not in all is reported once for each of them, and its message ends with the name of the environment; one that occurs in every validated environment is reported once, as a problem of the base. The error of the command names the validated environments once (CFG-041) |
| Message | What is wrong and what is accepted |
| Hint | A suggestion, when one exists |

### CFG-035 Validation stages
**Tier:** Core
Every check shall belong to one of the three stages of the first table, and the stages shall run as the second table states. A message about a failed check shall state its stage. A static error shall end every command of the last four rows with exit class 3 before a build starts, a server is contacted, a secret is resolved or a hook runs; `doctor` reports static diagnostics as findings ([14-operations.md](14-operations.md), OPR-024).
Why: a result of the static stage must never be read as proof about a server.

| Stage | Uses | Examples |
|---|---|---|
| Static | The configuration file, the names and values of the environment variables it refers to, and the existence and kind of referenced project files | Sections 2 to 9 of this document and the static rules of other documents |
| Preflight | Read access to servers and registries, and resolution of the secrets the operation needs; runs before any change | Server reachable, Docker Engine version, platform, image can be pulled by digest, secrets resolvable |
| Runtime | Observation during an operation | Readiness of a new container, result of a task, state after a traffic switch |

| Commands | Static | Preflight | Runtime |
|---|---|---|---|
| `version`, `completion`, `init`, `config schema`, `ingress hash-password`, help | No | No | No |
| `config render` | Template rendering only | No | No |
| `config validate`, `config show` | Yes | Never | Never |
| `build` | Yes | The prerequisites of the operator machine only ([03-build-and-images.md](03-build-and-images.md), IMG-022) | No |
| Commands that read from servers, such as `status`, `logs` and `releases` | Yes | Connection only | No |
| `server check`, `secrets check`, `doctor` | Yes | The checks in their scope, reported without changing anything | No |
| Commands that change state on servers, such as `deploy`, `rollback`, `run` and `remove` | Yes | Before any change | Yes |

### CFG-036 Loading has no side effects
**Tier:** Core
In every command, loading, rendering and statically validating a configuration shall contact no server, open no network connection, resolve no host name and no secret, run no hook and no alias, and start no process. `init` and the four `config` commands do nothing else and need neither Docker, nor an SSH client, nor Git. During loading `starshift` shall read only the configuration file, the environment variables that the file or template refers to, the recognised variables, and the existence, kind, real path and size, not the content, of project files named by path. Command text in the configuration is data during loading. A static rule that needs knowledge from outside the file is therefore no part of loading: the command that has the knowledge makes the check after loading, in its validate phase and with the same form of diagnostic. These rules are the existence of an identity file below the home directory and the account that a profile requires ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-020, HST-005), which a command that connects checks; the build context outside the work tree ([03-build-and-images.md](03-build-and-images.md), IMG-013), which a command that builds checks; and an alias that has the name of a command or holds an option that counts only when typed ([13-hooks.md](13-hooks.md), HKS-025, HKS-027), which every command that loads the configuration checks against its list of commands. `config validate` makes each of these checks that needs neither a program nor a server.

## 9. Timing and paths

### CFG-037 Timing settings
**Tier:** Core
Every wait of `starshift` shall be bounded by a timeout that is a configuration key with a stated default or a fixed value of the specification. The exceptions are the explicit ways to ask for no limit: a task with `timeout: 0s`, an interactive run ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-011, TSK-014), and `server exec` and `server shell` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-050, HST-051). A negative timeout and one outside the range of its key are errors. When a timeout expires, the message shall name the phase, the server and service where they apply, the key, its effective value and the origin of that value; `config show` shows every timeout with its effective value.

### CFG-038 Paths on the operator machine
**Tier:** Core
Every relative path in the configuration that names a file or directory on the operator machine shall be resolved against the project root (CFG-004), whatever the current working directory, and shall follow the rules of the table. The build paths are the one exception: `build.dockerfile` is relative to the build context, both stay inside the project root, and both are looked up in the source that is built ([03-build-and-images.md](03-build-and-images.md), IMG-013). Only the configuration file (CFG-002) and the value of a key whose definition types it as a path are checked as paths.

| Subject | Rule |
|---|---|
| Form | `/` is the separator. No shell expansion and no wildcard matching. A NUL character or a line break is an error |
| `~` | No special meaning, except that a leading `~/` stands for the home directory of the user running `starshift` in `servers.<name>.identity.file` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-020) and `secrets.<name>.file` ([12-secrets.md](12-secrets.md), SCT-003). |
| Leaving the project root | A relative path that leaves the project root, by `..` components or through a symbolic link, is an error; a path such as `deploy/../conf/app.conf` stays inside by its form and is accepted; for a link the message gives the named and the resolved path. `..` is checked in the static stage; symbolic links in the static stage when the path exists, and again by the command that uses the path |
| Absolute path | Accepted only for a key whose definition permits one, which are `servers.<name>.identity.file` and `secrets.<name>.file`; otherwise an error |
| A path that exists | Its kind is checked in the static stage: a named file shall be a regular file and a named directory a directory. A device, a socket and a named pipe are errors |
| A path that does not exist | A warning in the static stage. The command that consumes the file ends in its validate phase with exit class 3 and names the key and the path. A command that does not consume the file is not affected |
| Keys with their own rule for a missing file | The file of a secret source: a failed resolution ([12-secrets.md](12-secrets.md), SCT-003). The identity file of a server: read only when a connection is made ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-020). The build file and the build context: their absence in the source that is built ends the command with exit class 4 (IMG-013). For each of these keys the static stage gives no warning for a missing file and still checks the kind of a file that exists |
| Command text | The `run` of a hook entry and the `command` of a secret are shell text. No part of them is checked as a path; a script or program that is missing is reported when the command runs |

### CFG-039 Paths on servers and the state directory
**Tier:** Core
A path in the configuration that names a location on a server or inside a container shall be absolute and contain no `..` component, no NUL character and no line break; a violation is an error of the static stage. Where a definition asks for a normalised path, the path has in addition no empty component, no `.` component and no `/` at its end. The one exception is a key whose definition gives a bare file name a fixed directory: `target` of a secret file ([12-secrets.md](12-secrets.md), SCT-018). The state directory `/var/lib/starshift` shall not be configurable: no key, option or environment variable changes it.

## 10. Commands

### CFG-040 `init`
**Tier:** Release 1
`starshift init` shall create a starter configuration file, by default in the current working directory, and write nothing else: no `.starshift/` folder and no change to another file. It contacts no server and runs nothing from the project (CFG-036). It shall infer only the project name and the image as the second table states, and its output states each inference with its source. With JSON output the result document contains `project`, `file`, `project_source`, `image`, `image_source`, `servers`, `to_fill_in` and `not_read`.

| Option | Meaning | Default |
|---|---|---|
| `--project <name>` | Project name | Derived from the name of the current working directory |
| `--address <address>` | Address of a server; may be repeated | None |
| `--image <repository>` | Image repository | None |
| `--config <path>` | File to create; the name must not end in `.tmpl` | `starshift.yaml` |

| Subject | Behaviour |
|---|---|
| An existing file | Never overwritten: if the target file or any candidate (CFG-001) exists in the directory of the target file, `init` names it, writes nothing and ends with exit class 4. No option changes this, and the creation fails if the file appeared in the meantime |
| Content of the file | A first line that is a comment associating the file with the published schema (CFG-046); `version`; `project`; a `servers` map with one entry per `--address`, named `server-1`, `server-2` and so on in the order given; one application service `web`, whose key `servers` names every entry when there are several ([08-services.md](08-services.md), SVC-009). Further sections are comments that point to the configuration reference |
| Project name | The name of the current working directory, in lower case, with characters outside the allowed set replaced by hyphens. If no valid name results, `init` ends with exit class 2 and asks for `--project` |
| Image | Built from the project when a file `Dockerfile` exists in the directory of the target file, which is the project root (CFG-004); only its existence is checked. Otherwise the output says that none was found and that `--image` or a build setting is needed |
| Never added | A route, a published port, a readiness check path, or a server address that was not given. The output says that no public exposure is configured |
| No `--address` | `servers` is written as an empty map with a comment, and the output lists it as a value to fill in; `config validate` then reports the missing server |
| A Docker Compose file in the directory of the target file (`compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`) | Not read. The output names it and refers to the migration guide ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-030) |

| Outcome | Exit class |
|---|---|
| File created | 0 |
| The file cannot be written, or the file was created and the result cannot be written ([15-cli-and-output.md](15-cli-and-output.md), CLI-028) | 1 |
| An option value is invalid, or the project name cannot be derived | 2 |
| A configuration file already exists | 4 |

### CFG-041 `config validate`
**Tier:** Core
`starshift config validate` shall run the static stage and report its diagnostics; for a template file it checks the template and the rendered output. Without `--environment` it validates the structure of the whole file and the effective configuration of every declared environment, or of `default` when none is declared; `production` needs no selection. Diagnostics go to standard error (CFG-034), also with JSON output, and the summary line follows whenever a diagnostic is printed; on success one line goes to standard output, in the form `Configuration valid: starshift.yaml (project myapp; environments: staging, production)`, which reads `environments: default` for a file that declares none. For a file that is not valid the command reports one error, `config.invalid` or `config.unsupported_version`, whose cause names the validated environments once. With JSON output ([15-cli-and-output.md](15-cli-and-output.md), CLI-023) standard output holds the document of the second table.

| Option | Meaning |
|---|---|
| `--environment <name>` | Validate the effective configuration of this environment only |
| `--strict` | Treat warnings as errors |
| `--allow-unset` | Report references to unset variables in the forms `${VAR}`, `${VAR:?message}` and `${VAR?message}` as warnings; the fields that contain them are checked for structure and not for value, so an error of a rule at or below such a field is left out. A variable that is set to the empty string and referred to with `:?` stays an error. The template functions `env` and `required` are not affected |

| Situation | JSON document |
|---|---|
| The validation ran, whether the file is valid or not, including the cases in which only the first problem is reported (CFG-034) | Kind `config-validate`, with `valid` (boolean), `file`, `template` (boolean), `project`, `environments` (the validated names) and `diagnostics`, a list of objects with `severity`, `code`, `file`, `line`, `column`, `path`, `environment`, `message` and `hint`. A member that could not be determined is `null`. Where only the first problem is reported, `project` is `null` and `environments` is an empty list; for a file with other errors the validation goes on, and both are set. The common member `environment` is set when exactly one environment was validated. The warnings of the configuration are in `diagnostics` and not in the common member `warnings` |
| The validation could not start: a usage error, or a configuration file that cannot be found, cannot be read or is ambiguous (CFG-001 to CFG-003) | Kind `error` (CLI-030) |

| Outcome | Exit class |
|---|---|
| No errors | 0 |
| An environment name that is not declared (`usage.unknown_environment`), or an unknown option | 2 |
| At least one error, or at least one warning with `--strict`. This includes a file that is not valid together with an environment name that is not declared: the name is not checked on such a file | 3 |

### CFG-042 `config render`
**Tier:** Release 1
`starshift config render` shall print to standard output, unchanged and without redaction, the YAML text that `starshift` parses: the rendered output of a template file, or the content of a plain file. The text is a payload, so there is no JSON form of it ([15-cli-and-output.md](15-cli-and-output.md), CLI-008). The command selects no environment, substitutes no `${VAR}` reference and validates nothing: an invalid output is still printed. A template error is reported as in CFG-022, and nothing is written to standard output.

| Option | Meaning |
|---|---|
| `--line-numbers` | Prefix each line with its line number in the rendered output: the number, right-aligned, and two spaces. Lines are counted as the diagnostics count them |

| Outcome | Exit class |
|---|---|
| Text printed | 0 |
| The file cannot be found or read, a limit is exceeded, or the template has an error | 3 |

### CFG-043 `config show`
**Tier:** Core
`starshift config show [<key-path>]` shall print the effective configuration of the selected environment (CFG-029) as YAML on standard output, after comment lines that state the project, the environment, the configuration file and the key path where one is given. The YAML is written in block style, and a string is quoted wherever a reader could take it for a value of another type. Defaults are shown as the second table states. The output holds every key that has an effective value, defaults included, no `environments` key and no extension key, and each secret as a reference by name and kind of source. On a static error of the selected environment the diagnostics are printed and standard output stays empty. The output is not guaranteed to be accepted as a configuration file, and it is not the content of a release record, which [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-004) and [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-038) state. A provisioned file declared with `source` is shown as its path and is not read (CFG-036, DAT-031). With JSON output the result document contains `project`, `environment`, `file`, `template` (boolean), `server` (the server that the option of the table selects, otherwise null) and `config`, the effective configuration as a JSON object, or the part of it at the key path, and `provenance`, the origin of each value (CFG-044), null without the option. The warnings of the configuration are in the common member `warnings`, and a default in words is no part of the document.

| Argument or option | Meaning |
|---|---|
| `<key-path>` | Print only this part, for example `services.web`. The path is written as a diagnostic writes it (CFG-034), with `[0]` for the first item of a list |
| `--environment <name>` | Selects the environment by the rules of CFG-024 |
| `--servers <selection>` | Show the configuration as it applies to one server: the `environment` of each service that runs on it, with the matching `server_environment` entries merged in ([08-services.md](08-services.md), SVC-006), first those of the groups of the server, then that of the server. The selection shall resolve to exactly one server, which a comment line names; a selection of several servers and an inventory of several servers without the option value are usage errors. With and without the option, the key `server_environment` is shown as written. No server is contacted. The option has the tier of this requirement; in a configuration without `server_environment`, whose key has the tier Release 1, the output equals that without the option |
| `--provenance` | Show the origin of every value (CFG-044) |

| Subject | Shown as |
|---|---|
| A default that is a value of its key | The key with the value. A default that the owning requirement states as empty is `[]` or `{}`; each of the nine hook points has its list |
| A default that is no value of its key, in a map that the output holds: the port of a server (22, or the port of the SSH configuration of the operator, by the profile), `stop_signal` (that of the image, otherwise `SIGTERM`), `mem_limit` and `cpus` (`unlimited`, [08-services.md](08-services.md), SVC-036), `build.platforms` (those of the servers that run the image, [03-build-and-images.md](03-build-and-images.md), IMG-017), and the interval, timeout, retries and start period of a health check that the image declares | A comment line below the keys of that map, in the form `# mem_limit: unlimited`. The JSON document holds values only |
| An entry in its short form, such as a server written as a string, a hook entry written as a string or a volume written as `SOURCE:TARGET` | As it is written: a short form is not expanded, so the keys that it does not hold are not shown |
| A key without the map that holds it, where the map itself has no default | Not shown: without the key `ingress` the output holds no `ingress` |
| `tls`, `redirect_to_https` and `access_log` of a route | The default, unless a route of an enabled service sets the key for one of the host names of the route ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-002) |
| The ingress with `publish: false` | The address and the ports keep their defaults, and `http3` is `false` ([06-ingress.md](06-ingress.md), ING-011) |
| A key of a task whose default is that of the base service | What the base service writes for the key; nothing where it writes none |
| A setting that an option or a recognised variable supplies (step 9 of CFG-029) | The value replaces its one key. A default that follows that key keeps the value that it had |
| `environments` and `environments.<name>.confirm` | Not shown: neither is part of the effective configuration |

| Outcome | Exit class |
|---|---|
| Configuration printed | 0 |
| No environment selected where CFG-024 requires one (`usage.environment_required`), an undeclared environment (`usage.unknown_environment`), a `--servers` selection that does not resolve to exactly one server, or a key path that does not exist (`usage.invalid_value`) | 2 |
| Invalid configuration | 3 |

### CFG-044 Provenance of effective values
**Tier:** Release 1
With `--provenance`, `config show` shall state for every scalar and every list of the effective configuration, and for a map without an entry, where its value came from. In YAML output the origin is a comment at the end of the line, for example `# environment staging, starshift.yaml:19`; for a template file, lines are those of the rendered output and are marked as such. The origin of a list is at the line of its key; where a key path selects a list that holds an item, a comment line before the output states it. In JSON output an additional object `provenance` maps each key path to an object with the fields `kind`, `file`, `line`, `anchor_line`, `environment`, `selector`, `variables` and `option`, where they apply; `kind` is `default`, `base`, `environment`, `server_environment`, `variable` or `option`, in the order of the table without its rows about an alias and a substituted variable, whose values keep the kind of the place that holds them. `line` is that of the alias for a value reached through one, and `anchor_line` that of the anchor. `selector` is the server or group name of a `server_environment` entry. A field that does not apply is `null`, and `variables` is then an empty list. A key path is written as a diagnostic writes it (CFG-034), and is the one in the whole effective configuration also when the command line names a part. An origin names variables and never states a value of one.

| Origin | Shown as |
|---|---|
| Built-in default | `default` |
| Base configuration | File and line |
| Environment entry | `environment <name>`, file and line |
| `server_environment` entry | `server_environment <name>`, file and line |
| Value reached through an alias | Line of the alias and line of the anchor |
| Value that contains a substituted variable | File and line of the reference, and the names of the variables |
| Recognised environment variable | Name of the variable |
| Command-line option | Name of the option |

### CFG-045 Redaction in configuration output
**Tier:** Core
`config show` and every diagnostic of static validation shall follow the rules of the table; no option turns them off. A name is sensitive when, without regard to letter case, it contains `password`, `passwd`, `secret`, `token`, `api_key`, `apikey`, `access_key`, `private_key` or `credential`; a key that this specification defines is never sensitive, so the value of a key such as `secret` is printed. The rules concern display only: a value written literally or substituted is ordinary configuration whatever its name, and a value that is to be kept out of records shall be declared as a secret ([12-secrets.md](12-secrets.md), SCT-001).

| Applies to | Subject | Printed as |
|---|---|---|
| `config show`, diagnostics | A secret | A reference; it is never resolved |
| `config show`, diagnostics | A scalar whose key path ends in a name chosen by the user that is sensitive, such as a variable name in an `environment` map; this is every scalar directly under such a name | `[redacted]` |
| `config show`, diagnostics | A scalar that contains a substituted variable with a sensitive name | `[redacted]` |
| `config show` | A scalar that contains a value of at least 4 characters which a template read through `env` or `envOr` from a variable with a sensitive name | `[redacted]` |
| The aliases in the help (CLI-002), and the expanded command line of an alias on standard error and in the operation log (HKS-026) | A value of an alias, or a word of the command line, that contains such a value of a template | `[redacted]` |
| `config show`, diagnostics | A URL with a password in its user information part | The password is replaced by `[redacted]`. A password that holds `/`, `?` or `#` as it stands is hidden as well: where the text between `://` and the first of these characters holds a `:` and does not begin with `[`, and an `@` follows later in the same word, everything from that `:` to the last `@` of the word is replaced. This can hide a harmless part of a URL that has a port and an `@` in its path or query |
| Diagnostics, including the message of a template error (CFG-022) | Every value of at least 4 characters that the invocation read from an environment variable, through `env`, `envOr` or a `${VAR}` reference, whatever the name of the variable | Each occurrence in the message and in the hint is replaced by `[redacted]`, also in a text that the file writes literally and that happens to equal such a value: the redaction takes precedence over the permission of CFG-034 to quote. The file and the key path are written in the file and are not changed. A shorter value is not removed, because replacing it would damage unrelated text |
| Diagnostics | The `message` of a reference `${VAR:?message}` or `${VAR?message}` (CFG-016) | Shown as written, also under a sensitive name: it is text of the file and no value |

### CFG-046 Published schema and `config schema`
**Tier:** Release 1
A JSON Schema (draft 2020-12) of each supported format version shall be published with every release ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-036), under a stable URL that contains the format version and is its identifier: `https://github.com/brmnl/starshift/releases/latest/download/config-v1.schema.json` for the format version 1, and the same address with its number for another version. Every release carries the schema of each format version that was ever published, also of one that it no longer reads, so the address in an existing file stays valid. `starshift config schema` shall print the schema of the newest supported format version to standard output with exit class 0; `--format-version <n>` selects another, and an unsupported one ends the command with exit class 2 and the code `usage.invalid_value`. The command reads no configuration, and the schema is a payload (CLI-006), so `--output json` is not accepted. Every key in the schema has a description, its type, its default and its allowed values; the descriptions are the built-in configuration reference. The schema applies to plain files and to rendered output, not to a template file, and agrees with the validator by the rules of the table.

| Subject | Rule |
|---|---|
| Authority | The validator of `starshift` is authoritative. The schema covers structure and types, not the semantic rules of CFG-032. A file that the validator accepts is accepted by the schema |
| Tolerance | The schema accepts a string that contains a `${` reference wherever a scalar of another type is expected, and a number wherever a string is expected, so that editors do not flag valid files. It accepts a value of another type in quotes as well (CFG-007), and a null value in the entry of an environment (CFG-027) |
| Required keys | Only `version` and `project` are listed as required. Every other required key can come from the entry of an environment or is required under a condition; its description says so |
| Rules that are not structure | A pattern of names, a range of a duration or a size, and a condition on another key stand in the description of the key and not as a rule of the schema |
| Examples | Every configuration example of this specification and of the public documentation is checked against the schema and the validator in the release tests (DST-036). An example that shows only part of a file is completed with the smallest set of the required keys of CFG-015 that it lacks and with the definitions it refers to by name |

## 11. Index of configuration keys

### CFG-047 Closed set of keys
**Tier:** Core
The configuration shall accept exactly the keys of this index and the extension keys of CFG-010; every other key is an unknown key (CFG-031). The index names for each key the requirement that states its type, default, allowed values, short forms and effect. `<name>`, `<address>` and `<hook point>` stand for names, and `[]` for each entry of a list; a map or list is implied by its keys and is listed itself only where it has a form of its own, such as a short form. A key has the tier of the requirement that the index names first for it; where the rule of a key belongs to a requirement of a later tier, the index says `Release 1` after a semicolon and names that requirement, and the structure of such a key is validated in every version. Under `environments.<name>`, an override key (CFG-026) has the owner of the same key at the top level. The secret reference `{ secret: <name> }` and the places that accept it are defined in [12-secrets.md](12-secrets.md) (SCT-009).

| Key path | Owner |
|---|---|
| `version` | CFG-011 |
| `minimum_tool_version` | CFG-012 |
| `project` | CFG-014 |
| `environments`, `environments.<name>` | CFG-023, CFG-026 |
| `environments.<name>.confirm` | CFG-025 |
| `x-<name>` | CFG-010 |
| `image` | [03](03-build-and-images.md), IMG-001 |
| `registry.server`, `registry.username`, `registry.password` | [03](03-build-and-images.md), IMG-002 |
| `registry.pull.username`, `registry.pull.password`, `registry.additional.<address>.username`, `registry.additional.<address>.password`, `registry.additional.<address>.pull.username`, `registry.additional.<address>.pull.password` | [03](03-build-and-images.md), IMG-003 |
| `registry.transfer.port`, `registry.transfer.image` | [03](03-build-and-images.md), IMG-032 |
| `registry.verify.key`, `registry.verify.certificate_identity`, `registry.verify.certificate_identity_regexp`, `registry.verify.certificate_oidc_issuer`, `registry.verify.certificate_oidc_issuer_regexp`, `registry.verify.trusted_root`, `registry.verify.timeout` | [03](03-build-and-images.md), IMG-040 |
| `build.source`, `build.allow_dirty` | [03](03-build-and-images.md), IMG-012 |
| `build`, `build.context`, `build.dockerfile`, `build.target`, `build.args`, `build.labels` | [03](03-build-and-images.md), IMG-013 |
| `build.secrets` | [03](03-build-and-images.md), IMG-014 |
| `build.ssh` | [03](03-build-and-images.md), IMG-015 |
| `build.builder` | [03](03-build-and-images.md), IMG-016 |
| `build.platforms` | [03](03-build-and-images.md), IMG-017 |
| `build.cache_from`, `build.cache_to` | [03](03-build-and-images.md), IMG-020 |
| `build.provenance`, `build.sbom` | [03](03-build-and-images.md), IMG-021 |
| `servers.<name>` | [02](02-servers-and-ssh.md), HST-001; a string is the short form of an entry that holds only `host` |
| `servers.<name>.host`, `servers.<name>.user`, `servers.<name>.port`, `servers.<name>.groups` | [02](02-servers-and-ssh.md), HST-002 |
| `servers.<name>.jump` | [02](02-servers-and-ssh.md), HST-002; Release 1, by its rule HST-015 |
| `servers.<name>.platform` | [02](02-servers-and-ssh.md), HST-002; its use: [03](03-build-and-images.md), IMG-018 |
| `servers.<name>.allow_unmanaged_firewall` | [02](02-servers-and-ssh.md), HST-002; its effect: [11](11-networking.md), NET-032 |
| `servers.<name>.identity.file`, `servers.<name>.identity.secret`, `servers.<name>.identity.certificate_secret`, `servers.<name>.identity.passphrase_secret` | [02](02-servers-and-ssh.md), HST-020; the use of the passphrase: HST-054 |
| `secrets.<name>.command`, `secrets.<name>.environment`, `secrets.<name>.file`, `secrets.<name>.format`, `secrets.<name>.decode`, `secrets.<name>.timeout`, `secrets.<name>.pass_environment` | [12](12-secrets.md), SCT-001 |
| `secrets.<name>.field` | [12](12-secrets.md), SCT-001; Release 1, by its rule SCT-007 |
| `services.<name>.enabled` | CFG-028 |
| `services.<name>.image` | [03](03-build-and-images.md), IMG-005, IMG-006 |
| `services.<name>.build`, with the keys of `build` that are permitted on a service | [03](03-build-and-images.md), IMG-006, IMG-013 |
| `services.<name>.command`, `services.<name>.entrypoint`, `services.<name>.working_dir` | [08](08-services.md), SVC-004 |
| `services.<name>.environment` | [08](08-services.md), SVC-005 |
| `services.<name>.server_environment` | [08](08-services.md), SVC-006 |
| `services.<name>.secrets`, `services.<name>.secrets[]`, `services.<name>.secrets[].source`, `services.<name>.secrets[].target`, `services.<name>.secrets[].mode` | [12](12-secrets.md), SCT-017; an entry written as a string is the short form that holds only `source` |
| `services.<name>.port` | [08](08-services.md), SVC-008 |
| `services.<name>.servers` | [08](08-services.md), SVC-009 |
| `services.<name>.hostname` | [08](08-services.md), SVC-013 |
| `services.<name>.labels` | [08](08-services.md), SVC-014 |
| `services.<name>.routes`, `services.<name>.routes[].hosts`, `services.<name>.routes[].paths`, `services.<name>.routes[].strip_prefix`, `services.<name>.routes[].port` | [06](06-ingress.md), ING-020 |
| `services.<name>.routes[].snippets` | [06](06-ingress.md), ING-020; Release 1, by its rule ING-013 |
| `services.<name>.routes[].tls`, `services.<name>.routes[].tls.mode`, `services.<name>.routes[].tls.certificate`, `services.<name>.routes[].tls.key` | [07](07-tls-and-request-handling.md), TLS-001 |
| `services.<name>.routes[].redirect_to_https` | [07](07-tls-and-request-handling.md), TLS-014 |
| `services.<name>.routes[].basic_auth[].user`, `services.<name>.routes[].basic_auth[].password_hash` | [07](07-tls-and-request-handling.md), TLS-019 |
| `services.<name>.routes[].allow_ips` | [07](07-tls-and-request-handling.md), TLS-021 |
| `services.<name>.routes[].client_certificates.ca` | [07](07-tls-and-request-handling.md), TLS-022 |
| `services.<name>.routes[].timeouts.connect`, `services.<name>.routes[].timeouts.response_header` | [07](07-tls-and-request-handling.md), TLS-025 |
| `services.<name>.routes[].max_body_size` | [07](07-tls-and-request-handling.md), TLS-026 |
| `services.<name>.routes[].buffering.request`, `services.<name>.routes[].buffering.response` | [07](07-tls-and-request-handling.md), TLS-027 |
| `services.<name>.routes[].access_log` | [07](07-tls-and-request-handling.md), TLS-028 |
| `services.<name>.routes[].access_log.enabled`, `services.<name>.routes[].access_log.request_headers`, `services.<name>.routes[].access_log.response_headers`, `services.<name>.routes[].access_log.mask_client_address`, `services.<name>.routes[].access_log.redact_query` | [07](07-tls-and-request-handling.md), TLS-029 |
| `services.<name>.health.path`, `services.<name>.health.port`, `services.<name>.health.method`, `services.<name>.health.headers`, `services.<name>.health.status`, `services.<name>.health.passes` | [08](08-services.md), SVC-016 |
| `services.<name>.health.interval`, `services.<name>.health.timeout` | [08](08-services.md), SVC-016, SVC-017; the structure accepts the union of the ranges of the two owners, `100ms` to `10m` for the interval and `100ms` to `1m` for the timeout, and the rule of the check that applies narrows it |
| `services.<name>.health.command`, `services.<name>.health.retries`, `services.<name>.health.start_period`, `services.<name>.health.start_interval` | [08](08-services.md), SVC-017 |
| `services.<name>.health.disable` | [08](08-services.md), SVC-018 |
| `services.<name>.health.stable_period` | [08](08-services.md), SVC-019 |
| `services.<name>.health.readiness_timeout` | [08](08-services.md), SVC-020 |
| `services.<name>.replacement` | [08](08-services.md), SVC-023 |
| `services.<name>.stop_signal`, `services.<name>.stop_timeout` | [08](08-services.md), SVC-026 |
| `services.<name>.drain_timeout` | [06](06-ingress.md), ING-032 |
| `services.<name>.init` | [08](08-services.md), SVC-027 |
| `services.<name>.restart` | [08](08-services.md), SVC-028 |
| `services.<name>.needs` | [08](08-services.md), SVC-030 |
| `services.<name>.logging.driver`, `services.<name>.logging.options` | [08](08-services.md), SVC-035 |
| `services.<name>.mem_limit`, `services.<name>.cpus` | [08](08-services.md), SVC-036 |
| `services.<name>.no_new_privileges`, `services.<name>.pids_limit` | [08](08-services.md), SVC-038 |
| `services.<name>.cap_drop`, `services.<name>.cap_add` | [08](08-services.md), SVC-039 |
| `services.<name>.read_only`, `services.<name>.tmpfs`, `services.<name>.tmpfs[]`, `services.<name>.tmpfs[].path`, `services.<name>.tmpfs[].size` | [08](08-services.md), SVC-040; an entry written as a string is the short form that holds only `path` |
| `services.<name>.user` | [08](08-services.md), SVC-041 |
| `services.<name>.exceptions`, `services.<name>.privileged`, `services.<name>.pid` | [08](08-services.md), SVC-042 |
| `services.<name>.assets`, `services.<name>.assets.path`, `services.<name>.assets.keep_releases` | [08](08-services.md), SVC-045 |
| `services.<name>.stateful` | [09](09-stateful-services-and-storage.md), DAT-001 |
| `services.<name>.pre_update`, whose entries have the keys of a hook entry (HKS-002) | [09](09-stateful-services-and-storage.md), DAT-015 |
| `services.<name>.volumes`, `services.<name>.volumes[]`, `services.<name>.volumes[].type`, `services.<name>.volumes[].source`, `services.<name>.volumes[].target`, `services.<name>.volumes[].read_only`, `services.<name>.volumes[].external`, `services.<name>.volumes[].shared` | [09](09-stateful-services-and-storage.md), DAT-021; an entry written as a string `SOURCE:TARGET` or `SOURCE:TARGET:ACCESS` is the short form |
| `services.<name>.files`, `services.<name>.files[].source`, `services.<name>.files[].content`, `services.<name>.files[].target`, `services.<name>.files[].mode` | [09](09-stateful-services-and-storage.md), DAT-031 |
| `services.<name>.publish`, `services.<name>.publish[].published`, `services.<name>.publish[].target`, `services.<name>.publish[].protocol`, `services.<name>.publish[].exposure` | [11](11-networking.md), NET-017 |
| `services.<name>.network.aliases` | [11](11-networking.md), NET-023 |
| `services.<name>.network.external` | [11](11-networking.md), NET-024 |
| `tasks.<name>.service`, `tasks.<name>.command`, `tasks.<name>.entrypoint`, `tasks.<name>.environment`, `tasks.<name>.secrets`, `tasks.<name>.volumes`, `tasks.<name>.server`, `tasks.<name>.timeout` | [10](10-tasks-and-commands.md), TSK-001 |
| `tasks.<name>.files` | [10](10-tasks-and-commands.md), TSK-001; Release 1, by its rule DAT-031 |
| `hooks.<hook point>` | [13](13-hooks.md), HKS-001 |
| `hooks.<hook point>[]` | [13](13-hooks.md), HKS-002; an entry written as a string is the short form that holds only `run` |
| `hooks.<hook point>[].run`, `hooks.<hook point>[].name`, `hooks.<hook point>[].in`, `hooks.<hook point>[].service`, `hooks.<hook point>[].timeout`, `hooks.<hook point>[].secrets`, `hooks.<hook point>[].pass_environment`, `hooks.<hook point>[].required` | [13](13-hooks.md), HKS-002 |
| `aliases` | [13](13-hooks.md), HKS-025 |
| `ingress.image`, `ingress.publish`, `ingress.bind`, `ingress.http_port`, `ingress.https_port`, `ingress.http3`, `ingress.stop_timeout`, `ingress.mem_limit`, `ingress.stream_close_delay`, `ingress.log_level` | [06](06-ingress.md), ING-010 |
| `ingress.health_host` | [06](06-ingress.md), ING-010; Release 1, by its rule ING-028 |
| `ingress.global_options`, `ingress.snippets` | [06](06-ingress.md), ING-013 |
| `ingress.acme.email`, `ingress.acme.ca`, `ingress.acme.ca_root` | [07](07-tls-and-request-handling.md), TLS-004 |
| `ingress.acme.dns.provider`, `ingress.acme.dns.arguments`, `ingress.acme.dns.options` | [07](07-tls-and-request-handling.md), TLS-008 |
| `ingress.trusted_proxies` | [07](07-tls-and-request-handling.md), TLS-018 |
| `ingress.timeouts.read_header`, `ingress.timeouts.read_body_idle`, `ingress.timeouts.write_idle`, `ingress.timeouts.idle`, `ingress.max_header_size` | [07](07-tls-and-request-handling.md), TLS-024 |
| `ingress.access_log` | [07](07-tls-and-request-handling.md), TLS-028 |
| `ingress.log_max_size`, `ingress.log_max_files` | [07](07-tls-and-request-handling.md), TLS-030 |
| `ingress.metrics.enabled`, `ingress.metrics.port`, `ingress.metrics.bind`, `ingress.metrics.allow` | [07](07-tls-and-request-handling.md), TLS-031 |
| `deploy.readiness_timeout`, `deploy.drain_timeout`, `deploy.stop_timeout`, `deploy.keep_releases` | [04](04-deployment-and-releases.md), REL-009 |
| `deploy.batch_size`, `deploy.batch_pause`, `deploy.parallel_services` | [04](04-deployment-and-releases.md), REL-010 |

| Key whose owner states less than the validator checks | Accepted by the structure |
|---|---|
| `services.<name>.servers` | A list of names in the form of a server name ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-003); whether each names a server or a group is a rule of CFG-032 |
| `services.<name>.routes[].snippets` | A list of names of snippets, each `[a-z][a-z0-9_]{0,31}` ([06-ingress.md](06-ingress.md), ING-013) |
| `services.<name>.stop_signal` | `SIG` followed by one or more upper-case letters, digits, `+` or `-`, such as `SIGTERM` or `SIGRTMIN+3`; `SIGKILL` and `SIGSTOP` are refused |
| `registry.verify.certificate_identity`, `registry.verify.certificate_oidc_issuer` and the two keys that end in `_regexp` | A string that is not empty. An expression is not compiled in the static stage: the verification reports one that is not valid ([03-build-and-images.md](03-build-and-images.md), IMG-040) |
| `build.target`, `build.builder` | A string that is not empty |
| `ingress.acme.email` | A local part without white space, `@` and a DNS name |
| `services.<name>.tmpfs[].size` | A size (CFG-008) of any value |
