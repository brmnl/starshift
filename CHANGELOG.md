# Changelog

User-visible changes of `starshift`, newest first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## Unreleased

### Added

- The `version` command, with `--short` and `--output json`.
- The command overview with `starshift --help`, and the help of a command with `--help` after it.
- The list of error codes, each with its exit class, its meaning and its typical next action, in [docs/reference/error-codes.md](docs/reference/error-codes.md).
- The recognised environment variables are checked when a command starts: an invalid value is a usage error with the code `usage.invalid_environment_variable`, and every invalid variable is reported. With `--verbose`, a setting that an environment variable supplied is stated with the name of the variable.
- A JSON Schema file for each kind and major version of the JSON documents, `error/v1` and `version/v1`, in [docs/reference/schemas/](docs/reference/schemas/).
- The command `config validate`: it runs the static validation of the configuration file and reports every error and warning with file, line, column and key path. Without `--environment` it checks every declared environment. `--strict` treats warnings as errors, and `--allow-unset` reports references to variables that are not set as warnings. With `--output json` it writes a document of the kind `config-validate/v1`, also for a file that is not valid; its schema file is in [docs/reference/schemas/](docs/reference/schemas/).
- The command `config show`: it prints the effective configuration of the selected environment as YAML, after comment lines that state the project, the environment and the configuration file, or one part of it with a key path such as `services.web`. A secret is shown as a reference. A value under a sensitive name, a value that holds a variable with a sensitive name and the password of a URL are printed as `[redacted]`. The output holds every key that has a value, with its built-in default where the file does not set it: the default timeouts and the restart policy of a service, for example. The settings of the shared ingress are shown with their defaults only when the file has the key `ingress`. A value that is written in a short form, such as a server that is only its address, stays as it is written. With `--output json` it writes a document of the kind `config-show/v1`. `--servers` and `--provenance` are not part of it yet.
- The global options `--config` and `--environment`, for the commands that read the configuration. `STARSHIFT_CONFIG` is the default of `--config`.
- The error codes `config.unsupported_version`, `usage.environment_required` and `usage.unknown_environment`. The code `config.invalid` also reports a configuration file that cannot be found, is ambiguous or cannot be read.
- The help of a command with subcommands, `starshift config --help`, lists its subcommands.
- Colour on a terminal: the word `Error` that starts an error is shown in colour when standard error is a terminal. `--no-color`, a value of `NO_COLOR` that is not empty and `TERM=dumb` turn colour off.
- The command `server trust`: it records the host keys of servers in the file `.starshift/known_hosts` of the project, after they were confirmed. It reads the keys that a server offers without authenticating, and shows the type and the SHA-256 fingerprint of each. On a terminal the keys are recorded only on the typed answer `yes`. `--fingerprint` records exactly the offered keys with a given fingerprint and asks nothing, `--accept-new` records the keys of a server that no trust source knows, with a warning, and `--replace` permits a recorded key to be replaced. Without a terminal and without these options nothing is recorded. With `--output json` it writes a document of the kind `server-trust/v1`. Servers behind jump servers, host certificates and the engine identity are not part of it yet.
- The global options `--servers`, `--ssh-profile`, `--connect-timeout`, `--connect-parallel` and `--timeout`, for the commands that contact servers. `STARSHIFT_SSH_PROFILE` is the default of `--ssh-profile`, and the content of `STARSHIFT_KNOWN_HOSTS` is a trust source for host keys.
- The error codes `confirmation.declined`, `confirmation.required`, `ssh.jump_unsupported` and `trust.fingerprint_mismatch`.
